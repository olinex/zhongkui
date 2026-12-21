// Package report 是周期性报告的领域层：报告计划与运行记录的持久化、计划资格校验、下次触发
// 时间计算与历史清理；不承载 Agent 生成逻辑（报告生成由调用方经 asynq 任务驱动）。
//
// 边界与不变量：计划读写在 SQL 层以 tenant_name 限定，跨租户一律按不存在处理；运行记录以
// (plan_id, trigger_at) 唯一约束保证同一计划同一触发点只落一条记录，重复投递由
// CreateRunIfAbsent 幂等吸收；分发器对到期计划最多补投一次、不补历史积压，避免停机后一次性
// 补生成大量历史报告。
//
// 本文件是周期报告存储 Store 及其全部方法：计划的准入校验、持久化读写与关注关系，运行记录的幂等
// 创建与状态流转，过期运行记录及对象文件的清理，以及技能名与计划名的批量回填。
package report

import (
	"context"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Store 提供报告计划、运行记录与关注关系的持久化读写，全部操作基于 GORM（database.DB）。
// 所有计划与运行记录读写都以租户为隔离维度，跨租户一律按不存在处理。
type Store struct {
	// db core 库连接（periodic_report_plans / periodic_report_runs / periodic_report_plan_watches 读写）。
	db *database.DB
}

// NewStore 构造 Store；db 为空时返回英文错误。
func NewStore(db *database.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("periodic-report store: nil database")
	}
	return &Store{db: db}, nil
}

// Cleanup 执行到期计划停用与超期报告清理：先把到期计划停用（分发器只挑选启用的计划，
// 无需清理调度配置），再对全部计划按保留天数清理已结束的运行记录（先删对象、再删本次运行的
// 独立会话、最后软删记录；对象或会话删除失败时保留记录待下轮）。单项失败不中断整体流程，
// 最终返回首个错误；perPlanLimit 非正时取默认上限。
func (s *Store) Cleanup(ctx context.Context, now time.Time, objects ObjectRemover, sessions SessionRemover, perPlanLimit int) (CleanupResult, error) {
	var result CleanupResult
	var firstErr error
	recordErr := func(err error) {
		if firstErr == nil && err != nil {
			firstErr = errors.WithStack(err)
		}
	}
	expiredPlans, err := s.ListExpiredPlans(ctx, now)
	if err != nil {
		return result, err
	}
	for _, plan := range expiredPlans {
		if _, err := s.SetPlanEnabled(ctx, plan.TenantName, plan.ID, false); err != nil {
			recordErr(err)
			continue
		}
		result.ExpiredPlans++
	}
	plans, err := s.ListAllPlans(ctx)
	if err != nil {
		return result, err
	}
	if perPlanLimit <= 0 {
		perPlanLimit = defaultCleanupPerPlanLimit
	}
	// 报告对象的加密密钥由 object_key 字段的 s3crypto 标签派生，删除须与写入使用同一密钥
	reportKey, err := (&modelsai.PeriodicReportRun{}).ObjectCryptoKey()
	if err != nil {
		return result, errors.WithStack(err)
	}
	for _, plan := range plans {
		if plan.RetentionDays <= 0 {
			continue
		}
		threshold := now.AddDate(0, 0, -plan.RetentionDays)
		runs, err := s.ListExpiredRuns(ctx, plan.ID, threshold, perPlanLimit)
		if err != nil {
			recordErr(err)
			continue
		}
		for _, run := range runs {
			if strings.TrimSpace(run.ObjectKey.Key()) != "" {
				if objects == nil {
					recordErr(errors.New("periodic-report cleanup: nil object remover"))
					continue
				}
				if err := objects.Remove(ctx, run.ObjectKey.Key(), reportKey); err != nil {
					// 对象删除失败时保留记录待下轮重试，不因此中断清理流程。
					continue
				}
				result.RemovedObjects++
			}
			if run.SessionID != nil && *run.SessionID != 0 {
				if sessions == nil {
					recordErr(errors.New("periodic-report cleanup: nil session remover"))
					continue
				}
				if err := sessions.DeleteSession(ctx, *run.SessionID, run.TenantName, plan.UserUnionID); err != nil {
					// 会话删除失败时保留记录待下轮重试，避免留下无主会话。
					recordErr(err)
					continue
				}
			}
			if err := s.DeleteRun(ctx, run.ID); err != nil {
				recordErr(err)
				continue
			}
			result.RemovedRuns++
		}
	}
	return result, firstErr
}

// ValidatePlanInput 校验报告计划输入并返回其使用的技能行：先校验 cron 表达式（失败
// ErrScheduleInvalid），再校验技能资格（同 EligibleSkills 条件，不合格 ErrSkillNotEligible），
// 再校验必填输入（跳过运行时注入的 nowTime，缺失 ErrInputMissing），最后做偏置键与类型校验
// （不合法 ErrInputInvalid）。保留天数的默认值与范围由视图层或命令层的结构体标签统一校验后传入。
func (s *Store) ValidatePlanInput(ctx context.Context, tenant string, in PlanInput) (*modelsai.AgentSkill, error) {
	if _, err := cron.ParseStandard(strings.TrimSpace(in.CronSpec)); err != nil {
		return nil, ErrScheduleInvalid
	}
	var skill modelsai.AgentSkill
	err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_name = ? AND source = ? AND enabled = ? AND periodic_capable = ?",
			in.SkillID, strings.TrimSpace(tenant), models.SkillSourceCustom, true, true).
		First(&skill).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSkillNotEligible
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if !skillEligible(&skill) {
		return nil, ErrSkillNotEligible
	}
	fields, err := modelsai.ParseSkillInputFields(skill.InputFields)
	if err != nil {
		return nil, ErrSkillNotEligible
	}
	for _, field := range fields {
		if field.Name == modelsai.SkillInputFieldNameNowTime {
			continue
		}
		if field.Required && !requiredInputPresent(field, in.InputValues) {
			return nil, ErrInputMissing
		}
	}
	if err := ValidatePlanBias(&skill, in.InputValues); err != nil {
		return nil, err
	}
	return &skill, nil
}

// EligibleSkills 返回给定租户下可作为周期性报告计划来源的技能：仅自定义、已启用、标记
// 可周期执行、固定参数能解析出合法 timeOffset/timeWindow 且输入字段恰好含一个 nowTime 字段
// 的技能，按 created_at 降序。单行数据解析失败时跳过该行，不让一行坏数据拖垮整个选项列表。
func (s *Store) EligibleSkills(ctx context.Context, tenant string) ([]*modelsai.AgentSkill, error) {
	var rows []*modelsai.AgentSkill
	if err := s.db.WithContext(ctx).
		Where("tenant_name = ? AND source = ? AND enabled = ? AND periodic_capable = ?",
			strings.TrimSpace(tenant), models.SkillSourceCustom, true, true).
		Order("created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	eligible := make([]*modelsai.AgentSkill, 0, len(rows))
	for _, row := range rows {
		if skillEligible(row) {
			eligible = append(eligible, row)
		}
	}
	return eligible, nil
}

// CreatePlan 在给定租户下创建一条启用的报告计划：校验通过后落库，输入实参编码为 JSON
// 对象（空实参存空对象）；技能名称不落库，展示时按 skill_id 关联读取。
func (s *Store) CreatePlan(ctx context.Context, tenant string, userUnionID serializer.HexUUID, in PlanInput) (*modelsai.PeriodicReportPlan, error) {
	tenant = strings.TrimSpace(tenant)
	if userUnionID.IsNil() {
		// user_union_id 为 users(union_id) 外键，零值不是合法属主。
		return nil, errors.New("periodic-report: user id is required")
	}
	if _, err := s.ValidatePlanInput(ctx, tenant, in); err != nil {
		return nil, err
	}
	values, err := encodeInputValues(in.InputValues)
	if err != nil {
		return nil, err
	}
	plan := &modelsai.PeriodicReportPlan{
		TenantName:    tenant,
		Name:          in.Name,
		Description:   in.Description,
		SkillID:       in.SkillID,
		CronSpec:      strings.TrimSpace(in.CronSpec),
		InputValues:   values,
		Enabled:       true,
		UserUnionID:   userUnionID,
		RetentionDays: in.RetentionDays,
		ExpiresAt:     in.ExpiresAt,
	}
	if err := s.db.WithContext(ctx).Create(plan).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plan, nil
}

// UpdatePlan 更新给定租户下的一条报告计划并返回更新后的计划：先按租户确认计划存在
// （不存在 ErrPlanNotFound），校验通过后整体覆盖可编辑字段，保留启用状态、会话 ID 与属主。
// 显式刷新 updated_at，保证同微秒内的连续更新也能体现。
func (s *Store) UpdatePlan(ctx context.Context, tenant string, id uint, in PlanInput) (*modelsai.PeriodicReportPlan, error) {
	tenant = strings.TrimSpace(tenant)
	plan, err := s.GetPlan(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.ValidatePlanInput(ctx, tenant, in); err != nil {
		return nil, err
	}
	values, err := encodeInputValues(in.InputValues)
	if err != nil {
		return nil, err
	}
	plan.Name = in.Name
	plan.Description = in.Description
	plan.SkillID = in.SkillID
	plan.CronSpec = strings.TrimSpace(in.CronSpec)
	plan.InputValues = values
	plan.RetentionDays = in.RetentionDays
	plan.ExpiresAt = in.ExpiresAt
	// cron 可能已被修改，清空下次执行时间让分发器按新表达式重新计算
	plan.NextRunAt = nil
	updatedAt := time.Now()
	if !updatedAt.After(plan.UpdatedAt) {
		updatedAt = plan.UpdatedAt.Add(time.Millisecond)
	}
	plan.UpdatedAt = updatedAt
	if err := s.db.WithContext(ctx).Save(plan).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plan, nil
}

// GetPlan 按 ID 查询给定租户下的一条报告计划；不存在或跨租户时返回 ErrPlanNotFound。
func (s *Store) GetPlan(ctx context.Context, tenant string, id uint) (*modelsai.PeriodicReportPlan, error) {
	var plan modelsai.PeriodicReportPlan
	err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_name = ?", id, strings.TrimSpace(tenant)).
		First(&plan).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPlanNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &plan, nil
}

// GetPlanByID 按 ID 查询一条未删除的报告计划，供报告生成器内部使用（调用方已由调度配置
// 携带的 ID 定位计划，无需再传租户）；不存在时返回 ErrPlanNotFound。
func (s *Store) GetPlanByID(ctx context.Context, id uint) (*modelsai.PeriodicReportPlan, error) {
	var plan modelsai.PeriodicReportPlan
	err := s.db.WithContext(ctx).Where("id = ?", id).First(&plan).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPlanNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &plan, nil
}

// SkillNamesByIDs 批量返回技能 ID 到名称的映射，供计划列表展示关联技能名。查询包含已软删除的
// 技能行，保证历史计划在技能下线后仍能显示原名称；ids 为空时返回空映射。
func (s *Store) SkillNamesByIDs(ctx context.Context, ids []uint) (map[uint]string, error) {
	names := make(map[uint]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	var rows []struct {
		// ID 技能 ID
		ID uint
		// Name 技能名称
		Name string
	}
	if err := s.db.WithContext(ctx).Unscoped().Model(&modelsai.AgentSkill{}).
		Select("id", "name").Where("id IN ?", ids).Scan(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	return names, nil
}

// PlanNamesByIDs 批量返回计划 ID 到名称的映射，供信息流第二趟回填计划名称；计划已软删除时
// 映射中缺失该 ID（调用方以空名称展示）。ids 为空时返回空映射。
func (s *Store) PlanNamesByIDs(ctx context.Context, tenant string, ids []uint) (map[uint]string, error) {
	names := make(map[uint]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	var rows []struct {
		// ID 计划 ID
		ID uint
		// Name 计划名称
		Name string
	}
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportPlan{}).
		Select("id", "name").
		Where("tenant_name = ? AND id IN ?", strings.TrimSpace(tenant), ids).
		Scan(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	return names, nil
}

// SetPlanEnabled 设置给定租户下一条计划的启停状态并返回最新行；不存在或跨租户时
// 返回 ErrPlanNotFound。启用时清空 next_run_at，交给分发器按当前 cron 重新计算；停用时保留原值。
func (s *Store) SetPlanEnabled(ctx context.Context, tenant string, id uint, enabled bool) (*modelsai.PeriodicReportPlan, error) {
	tenant = strings.TrimSpace(tenant)
	updates := map[string]any{"enabled": enabled}
	if enabled {
		updates["next_run_at"] = nil
	}
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportPlan{}).
		Where("id = ? AND tenant_name = ?", id, tenant).
		Updates(updates).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return s.GetPlan(ctx, tenant, id)
}

// DeletePlan 软删除给定租户下的一条计划并在删除前返回该计划；
// 不存在或跨租户时返回 ErrPlanNotFound。
func (s *Store) DeletePlan(ctx context.Context, tenant string, id uint) (*modelsai.PeriodicReportPlan, error) {
	tenant = strings.TrimSpace(tenant)
	plan, err := s.GetPlan(ctx, tenant, id)
	if err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_name = ?", id, tenant).
		Delete(&modelsai.PeriodicReportPlan{}).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plan, nil
}

// ListAllPlans 返回全部租户下的报告计划，包含已软删除的计划，供清理流程使用。
func (s *Store) ListAllPlans(ctx context.Context) ([]*modelsai.PeriodicReportPlan, error) {
	plans := make([]*modelsai.PeriodicReportPlan, 0)
	if err := s.db.WithContext(ctx).Unscoped().Order("id ASC").Find(&plans).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plans, nil
}

// ListExpiredPlans 返回失效时间不晚于 now 且仍启用的报告计划，供清理流程自动停用。
func (s *Store) ListExpiredPlans(ctx context.Context, now time.Time) ([]*modelsai.PeriodicReportPlan, error) {
	plans := make([]*modelsai.PeriodicReportPlan, 0)
	if err := s.db.WithContext(ctx).
		Where("expires_at IS NOT NULL AND expires_at <= ? AND enabled = ?", now, true).
		Find(&plans).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plans, nil
}

// ListDispatchablePlans 返回当前应由分发器处理的计划：已启用、未到期，且 next_run_at 为 NULL
// （待计算）或已到 now（到期需投递）。按 next_run_at 升序（NULL 在前）；limit 大于 0 时限制条数。
func (s *Store) ListDispatchablePlans(ctx context.Context, now time.Time, limit int) ([]*modelsai.PeriodicReportPlan, error) {
	tx := s.db.WithContext(ctx).
		Where("enabled = ? AND (expires_at IS NULL OR expires_at > ?) AND (next_run_at IS NULL OR next_run_at <= ?)",
			true, now, now).
		Order("next_run_at ASC NULLS FIRST")
	if limit > 0 {
		tx = tx.Limit(limit)
	}
	plans := make([]*modelsai.PeriodicReportPlan, 0)
	if err := tx.Find(&plans).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plans, nil
}

// SetNextRunAtIfNull 仅在计划 next_run_at 仍为 NULL 时写入下次执行时间，避免覆盖其它实例
// 已计算的触发点。
func (s *Store) SetNextRunAtIfNull(ctx context.Context, planID uint, next time.Time) error {
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportPlan{}).
		Where("id = ? AND next_run_at IS NULL", planID).
		Update("next_run_at", next).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// SetNextRunAtIfUnchanged 仅在计划 next_run_at 仍等于 old 时推进到 next，返回是否命中。
// 未命中说明其它实例已推进该计划的触发点，调用方据此跳过重复投递。
func (s *Store) SetNextRunAtIfUnchanged(ctx context.Context, planID uint, old, next time.Time) (bool, error) {
	result := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportPlan{}).
		Where("id = ? AND next_run_at = ?", planID, old).
		Update("next_run_at", next)
	if result.Error != nil {
		return false, errors.WithStack(result.Error)
	}
	return result.RowsAffected > 0, nil
}

// CreateRunIfAbsent 幂等创建一条报告运行记录：同一计划同一触发点重复投递时命中
// (plan_id, trigger_at) 唯一约束，插入被忽略并返回 false。
func (s *Store) CreateRunIfAbsent(ctx context.Context, run *modelsai.PeriodicReportRun) (bool, error) {
	result := s.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(run)
	if result.Error != nil {
		return false, errors.WithStack(result.Error)
	}
	return result.RowsAffected > 0, nil
}

// MarkRunRunning 把一条运行记录标记为运行中并记录开始时间。
func (s *Store) MarkRunRunning(ctx context.Context, id uint, startedAt time.Time) error {
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportRun{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     models.PeriodicReportRunStatusRunning,
			"started_at": startedAt,
		}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// MarkRunSuccess 把一条运行记录标记为成功并写入产出对象键、标题、大小与结束时间；返回值表示
// 是否命中未删除的记录。生成期间记录被用户删除时返回 false，调用方据此清理已写入的报告对象，
// 避免「先检查存在性、后写入」之间的竞态留下无主对象。
func (s *Store) MarkRunSuccess(ctx context.Context, id uint, objectKey, title string, size int64, finishedAt time.Time) (bool, error) {
	// 结构体 + Select 更新以触发 s3crypto 序列化器（map 更新不会走序列化器）；
	// Select 显式包含零值列（空 error），避免 Updates 跳过零值。
	result := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportRun{}).
		Where("id = ?", id).
		Select("status", "object_key", "title", "size_bytes", "error", "finished_at").
		Updates(&modelsai.PeriodicReportRun{
			Status:     models.PeriodicReportRunStatusSuccess,
			ObjectKey:  serializer.NewS3Crypto(objectKey),
			Title:      title,
			SizeBytes:  size,
			Error:      "",
			FinishedAt: &finishedAt,
		})
	if result.Error != nil {
		return false, errors.WithStack(result.Error)
	}
	return result.RowsAffected > 0, nil
}

// MarkRunFailed 把一条运行记录标记为失败并写入失败原因（截断到 2048 字节）与结束时间。
func (s *Store) MarkRunFailed(ctx context.Context, id uint, reason string, finishedAt time.Time) error {
	if len(reason) > 2048 {
		reason = reason[:2048]
	}
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportRun{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":      models.PeriodicReportRunStatusFailed,
			"error":       reason,
			"finished_at": finishedAt,
		}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// GetRun 按 ID 查询给定租户下的一条运行记录；不存在或跨租户时返回 ErrRunNotFound。
func (s *Store) GetRun(ctx context.Context, tenant string, id uint) (*modelsai.PeriodicReportRun, error) {
	var run modelsai.PeriodicReportRun
	err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_name = ?", id, strings.TrimSpace(tenant)).
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRunNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &run, nil
}

// SetRunSession 仅按运行记录 ID 更新本次运行使用的会话 ID，供报告生成器内部使用；
// sessionID 为 0 时写入 NULL（尚未创建或会话已删除）。
func (s *Store) SetRunSession(ctx context.Context, runID, sessionID uint) error {
	var value any
	if sessionID != 0 {
		value = sessionID
	}
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportRun{}).
		Where("id = ?", runID).
		Update("session_id", value).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// ListExpiredRuns 返回指定计划在 before 之前创建且已结束的运行记录（不含运行中记录），按
// created_at 升序；limit 大于 0 时限制返回条数。
func (s *Store) ListExpiredRuns(ctx context.Context, planID uint, before time.Time, limit int) ([]*modelsai.PeriodicReportRun, error) {
	tx := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportRun{}).
		Where("plan_id = ? AND created_at < ? AND status <> ?", planID, before, models.PeriodicReportRunStatusRunning).
		Order("created_at ASC")
	if limit > 0 {
		tx = tx.Limit(limit)
	}
	runs := make([]*modelsai.PeriodicReportRun, 0)
	if err := tx.Find(&runs).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return runs, nil
}

// DeleteRun 软删除一条运行记录。
func (s *Store) DeleteRun(ctx context.Context, id uint) error {
	if err := s.db.WithContext(ctx).Where("id = ?", id).Delete(&modelsai.PeriodicReportRun{}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// ListWatchedPlanIDs 返回给定用户在该租户下关注的计划 ID 列表。
func (s *Store) ListWatchedPlanIDs(ctx context.Context, tenant string, userUnionID serializer.HexUUID) ([]uint, error) {
	ids := make([]uint, 0)
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportPlanWatch{}).
		Where("tenant_name = ? AND user_union_id = ?", strings.TrimSpace(tenant), userUnionID).
		Order("created_at DESC").
		Pluck("plan_id", &ids).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return ids, nil
}

// ListWatchedPlans 返回给定用户在该租户下关注的计划，按关注记录创建时间降序。
func (s *Store) ListWatchedPlans(ctx context.Context, tenant string, userUnionID serializer.HexUUID) ([]*modelsai.PeriodicReportPlan, error) {
	plans := make([]*modelsai.PeriodicReportPlan, 0)
	if err := s.db.WithContext(ctx).Model(&modelsai.PeriodicReportPlan{}).
		Joins("JOIN periodic_report_plan_watches ON periodic_report_plan_watches.plan_id = periodic_report_plans.id "+
			"AND periodic_report_plan_watches.tenant_name = periodic_report_plans.tenant_name "+
			"AND periodic_report_plan_watches.deleted_at IS NULL").
		Where("periodic_report_plans.tenant_name = ? AND periodic_report_plan_watches.user_union_id = ?",
			strings.TrimSpace(tenant), userUnionID).
		Order("periodic_report_plan_watches.created_at DESC").
		Find(&plans).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return plans, nil
}

// SetWatch 幂等设置用户对计划的关系：watched 为 true 时先确认计划属于该租户（否则
// ErrPlanNotFound）再插入关注记录（已关注时不重复插入）；为 false 时软删除对应关注记录。
func (s *Store) SetWatch(ctx context.Context, tenant string, userUnionID serializer.HexUUID, planID uint, watched bool) error {
	tenant = strings.TrimSpace(tenant)
	watch := &modelsai.PeriodicReportPlanWatch{
		UserUnionID: userUnionID,
		TenantName:  tenant,
		PlanID:      planID,
	}
	if watched {
		if _, err := s.GetPlan(ctx, tenant, planID); err != nil {
			return err
		}
		if err := s.db.WithContext(ctx).
			Clauses(clause.OnConflict{DoNothing: true}).
			Create(watch).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	}
	if err := s.db.WithContext(ctx).
		Where("user_union_id = ? AND tenant_name = ? AND plan_id = ?", userUnionID, tenant, planID).
		Delete(&modelsai.PeriodicReportPlanWatch{}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}
