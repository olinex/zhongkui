package demo

import (
	"context"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

const (
	// rollbackTimeout 是失败补偿的时间上限；补偿使用脱离取消的上下文，
	// 使上层 ctx 被取消时仍能完成清理。
	rollbackTimeout = 30 * time.Second

	// skipNoRBACEngine 未提供策略引擎时的跳过说明键。
	skipNoRBACEngine = "demo.skip.no-rbac-engine"
	// skipNoEtcd 未提供 etcd 时的跳过说明键。
	skipNoEtcd = "demo.skip.no-etcd"
	// skipNoAI AI 运行时未启用时的跳过说明键。
	skipNoAI = "demo.skip.no-ai"
	// skipNoAPIRecognizer 未提供 API 识别器时的跳过说明键。
	skipNoAPIRecognizer = "demo.skip.no-api-recognizer"
	// skipAPIAnnotationNoLearning 本次未能重建 API 树时的跳过说明键。
	skipAPIAnnotationNoLearning = "demo.skip.api-annotation-no-learning"
	// warnNoRBACBroadcast 未提供配置变更总线时的 RBAC 广播降级说明键。
	warnNoRBACBroadcast = "demo.warning.change-bus-missing"
)

// Seed 把一个演示租户及其全部演示数据写入 core 与 raw 库，并写入 etcd 采集器配置、
// RBAC 成员关系；AI 运行时可用时追加写入知识库文档、会话与长期记忆。
//
// 写入顺序：core（单事务）→ RBAC → etcd → raw → API 树学习 → AI。
// RBAC / etcd / raw 任一步失败即视为注入失败，尽力回滚（rollbackSeed）后返回错误；
// AI 与 API 树学习属可选增强，失败只追加 Warnings 并继续（上下文取消时返回错误）。
// 可选依赖缺失只记录 Skipped，不 panic。
//
// 参数:
//   - ctx: 上下文
//   - deps: 外部依赖，Core 与 Raw 必填
//   - p: 前一阶段规划出的演示数据，写入前会再次执行 Validate
//
// 返回值:
//   - *Result: 注入结果（租户、管理员凭据、实际写入计数、跳过与告警）
//   - error: 校验失败、core 写入失败或已回滚的失败
func Seed(ctx context.Context, deps Deps, p *Plan) (*Result, error) {
	if err := validateSeedInput(deps, p); err != nil {
		return nil, err
	}
	ctx = ensureContext(ctx)
	now := resolveNow(deps.Now)
	if err := ensureTenantAbsent(ctx, deps.Core, p.Tenant); err != nil {
		return nil, err
	}

	result := &Result{
		Tenant:        p.Tenant,
		AdminUsername: p.Users[0].Username,
		AdminPassword: p.Users[0].Password,
		Counts:        copyCounts(p.Counts),
	}

	seed, err := writeCore(ctx, deps.Core, p, now)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to write core data for demo tenant %q", p.Tenant)
	}
	mergeCounts(result.Counts, seed.written)
	for _, warning := range seed.warnings {
		result.Warnings = appendUnique(result.Warnings, warning)
	}

	if err := writeRBAC(ctx, deps, p, seed, result); err != nil {
		return abortSeed(ctx, deps, p.Tenant, err, "failed to write RBAC memberships")
	}
	if err := writeCapturerEtcd(ctx, deps, p, result); err != nil {
		return abortSeed(ctx, deps, p.Tenant, err, "failed to write capturer etcd config and state")
	}
	// 演示流量不经标签识别流水线，写入前按标签规则的产出声明回填「标签 → 规则」归属，
	// 否则传输详情与反馈入口会把演示标签当作缺少归属的历史数据处理
	if err := annotateTagProvenance(p, seed); err != nil {
		return abortSeed(ctx, deps, p.Tenant, err, "failed to annotate tag rule provenance of demo traffic")
	}
	if err := writeRaw(ctx, deps.Raw, p); err != nil {
		return abortSeed(ctx, deps, p.Tenant, err, "failed to write raw traffic samples")
	}
	learned := rebuildAPITree(ctx, deps, p, result, now)
	if err := annotateAPI(ctx, deps, p, result, learned); err != nil {
		if ctx.Err() != nil {
			return abortSeed(ctx, deps, p.Tenant, err, "context canceled while backfilling API attribution of demo traffic")
		}
		return abortSeed(ctx, deps, p.Tenant, err, "failed to backfill API attribution of demo traffic")
	}
	if err := writeAI(ctx, deps, p, seed, result, now); err != nil {
		if ctx.Err() != nil {
			return abortSeed(ctx, deps, p.Tenant, err, "context canceled while writing AI demo data")
		}
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.ai-write-failed", map[string]any{"Err": err}))
	}
	return result, nil
}

// validateSeedInput 校验注入入口的必填依赖与计划合法性。
// 计划自身的约束由 Plan.Validate 复核，避免调用方绕过规划阶段直接构造计划。
func validateSeedInput(deps Deps, p *Plan) error {
	if p == nil {
		return errors.New("demo plan is empty")
	}
	if deps.Core == nil {
		return errors.New("demo seeding requires a core database connection")
	}
	if deps.Raw == nil {
		return errors.New("demo seeding requires a raw database connection")
	}
	return p.Validate()
}

// ensureTenantAbsent 校验目标租户尚不存在：已存在时不覆盖，提示调用方先清理。
func ensureTenantAbsent(ctx context.Context, db *database.DB, tenant string) error {
	var count int64
	if err := db.WithContext(ctx).Model(&core.Tenant{}).Where("name = ?", tenant).Count(&count).Error; err != nil {
		return errors.Wrapf(err, "failed to query whether tenant %q exists", tenant)
	}
	if count > 0 {
		return errors.Newf("demo tenant %q already exists, clean it before seeding", tenant)
	}
	return nil
}

// abortSeed 尽力回滚已写入的数据，并把回滚失败与原始错误一并返回。
func abortSeed(ctx context.Context, deps Deps, tenant string, cause error, message string) (*Result, error) {
	wrapped := errors.Wrapf(cause, "%s", message)
	if rbErr := rollbackSeed(ctx, deps, tenant); rbErr != nil {
		return nil, errors.Join(wrapped, errors.Wrapf(rbErr, "failed to roll back demo tenant %q", tenant))
	}
	return nil, wrapped
}

// rollbackSeed 尽力回滚一次注入留下的数据：core 元数据、RBAC 策略、etcd 采集器键与
// raw 库流量。所有依赖均为 nil 时直接返回 nil；单个步骤失败不中断其余步骤，
// 最终把各步骤错误汇总返回。
//
// 注意：core 侧的用户必须先以硬删除清空——users.owner_tenant 的外键是 ON DELETE RESTRICT，
// 软删除不会释放约束，租户行将无法删除。users 的从属数据（访问密钥、会话、报告计划等）
// 由其外键 ON DELETE CASCADE 一并清理。
//
// 参数:
//   - ctx: 上下文（内部转换为脱离取消的超时上下文）
//   - deps: 外部依赖
//   - tenant: 待回滚的演示租户名称
//
// 返回值:
//   - error: 各步骤失败的汇总错误，全部成功时为 nil
func rollbackSeed(ctx context.Context, deps Deps, tenant string) error {
	if deps.Core == nil && deps.Raw == nil && deps.Etcd == nil && deps.Enforcer == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ensureContext(ctx)), rollbackTimeout)
	defer cancel()

	var errs []error
	// 自建用户组名称须在删除元数据之前取出，否则无法定位需要撤销的 p 行。
	var groupNames []string
	if deps.Core != nil {
		names, err := selfBuiltGroupNames(rctx, deps.Core, tenant)
		if err != nil {
			errs = append(errs, err)
		} else {
			groupNames = names
		}
	}

	if err := rollbackRBAC(deps, tenant, groupNames); err != nil {
		errs = append(errs, err)
	}
	if err := rollbackEtcd(rctx, deps, tenant); err != nil {
		errs = append(errs, err)
	}
	if deps.Core != nil {
		errs = append(errs, rollbackCore(rctx, deps.Core, tenant)...)
	}
	if deps.Raw != nil {
		for _, purgeErr := range purgeRawTenant(rctx, deps.Raw, tenant) {
			// ClickHouse 的删除是异步 mutation，失败时只记录告警，不阻断补偿流程。
			if deps.Logger != nil {
				deps.Logger.Ctx(rctx).Warn(translate.T("demo.warning.rollback-raw-failed", map[string]any{"Err": purgeErr}))
			}
		}
	}
	return errors.Join(errs...)
}

// selfBuiltGroupNames 查询归属指定租户的自建用户组名称。
func selfBuiltGroupNames(ctx context.Context, db *database.DB, tenant string) ([]string, error) {
	names := make([]string, 0)
	if err := db.WithContext(ctx).Model(&core.Group{}).Where("owner_tenant = ?", tenant).
		Order("id ASC").Pluck("name", &names).Error; err != nil {
		return nil, errors.Wrapf(err, "failed to query custom groups for tenant %q", tenant)
	}
	return names, nil
}

// rollbackRBAC 撤销租户的成员关系（g 行）与自建用户组的权限行（p 行）。
// 成员关系按租户维度批量移除，因此不依赖用户是否仍存在。
func rollbackRBAC(deps Deps, tenant string, groupNames []string) error {
	if deps.Enforcer == nil {
		return nil
	}
	var errs []error
	if _, err := deps.Enforcer.RemoveFilteredGroupingPolicy(2, tenant); err != nil {
		errs = append(errs, errors.Wrapf(err, "failed to revoke memberships for tenant %q", tenant))
	}
	for _, name := range groupNames {
		rows, err := deps.Enforcer.GetFilteredPolicy(0, core.GroupKey(tenant, name))
		if err != nil {
			errs = append(errs, errors.Wrapf(err, "failed to query permission rows for group %q", name))
			continue
		}
		for _, row := range rows {
			params := make([]interface{}, 0, len(row))
			for _, value := range row {
				params = append(params, value)
			}
			if _, err := deps.Enforcer.RemovePolicy(params...); err != nil {
				errs = append(errs, errors.Wrapf(err, "failed to revoke permission rows for group %q", name))
			}
		}
	}
	return errors.Join(errs...)
}

// rollbackEtcd 删除租户在 etcd 中的采集器配置与状态前缀。
func rollbackEtcd(ctx context.Context, deps Deps, tenant string) error {
	if deps.Etcd == nil {
		return nil
	}
	prefix := core.ReporterEtcdPrefix + tenant + "/"
	if _, err := deps.Etcd.Delete(ctx, prefix, clientv3.WithPrefix()); err != nil {
		return errors.Wrapf(err, "failed to delete etcd prefix %q", prefix)
	}
	return nil
}

// rollbackCore 按「先用户、再自建组与角色、最后租户」的顺序删除 core 侧元数据：
// 其余业务表经 tenants 外键 ON DELETE CASCADE 一并清理。
func rollbackCore(ctx context.Context, db *database.DB, tenant string) []error {
	var errs []error
	if err := db.WithContext(ctx).Exec("DELETE FROM users WHERE owner_tenant = ?", tenant).Error; err != nil {
		errs = append(errs, errors.Wrapf(err, "failed to delete users of tenant %q", tenant))
	}
	if err := db.WithContext(ctx).Where("owner_tenant = ?", tenant).Delete(&core.Group{}).Error; err != nil {
		errs = append(errs, errors.Wrapf(err, "failed to delete groups of tenant %q", tenant))
	}
	if err := db.WithContext(ctx).Where("owner_tenant = ?", tenant).Delete(&core.Role{}).Error; err != nil {
		errs = append(errs, errors.Wrapf(err, "failed to delete roles of tenant %q", tenant))
	}
	if err := db.WithContext(ctx).Where("name = ?", tenant).Delete(&core.Tenant{}).Error; err != nil {
		errs = append(errs, errors.Wrapf(err, "failed to delete tenant %q", tenant))
	}
	return errs
}

// ensureContext 把 nil 上下文替换为空上下文，保证可选依赖缺失与调用方疏漏都不会 panic。
func ensureContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// resolveNow 归一注入基准时间：零值按当前 UTC 时间处理，非零值统一转为 UTC。
func resolveNow(now time.Time) time.Time {
	if now.IsZero() {
		return time.Now().UTC()
	}
	return now.UTC()
}

// appendUnique 在切片中已有同值（去首尾空白的比较）时不再追加，避免重复告警。
func appendUnique(items []string, message string) []string {
	for _, item := range items {
		if item == message {
			return items
		}
	}
	return append(items, message)
}

// copyCounts 复制计划中的计数，避免写入阶段修改到规划结果。
func copyCounts(counts map[string]int) map[string]int {
	out := make(map[string]int, len(counts))
	for key, value := range counts {
		out[key] = value
	}
	return out
}

// mergeCounts 用实际写入条数覆盖统计中的同名键。
func mergeCounts(counts map[string]int, written map[string]int) {
	for key, value := range written {
		counts[key] = value
	}
}
