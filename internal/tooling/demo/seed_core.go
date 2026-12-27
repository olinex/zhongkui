package demo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

const (
	// accessKeyLimit 单个用户允许的最大访问密钥数量，与视图层创建密钥时的上限一致。
	accessKeyLimit = 10
	// expiredKeyGrace 已过期密钥的过期时间相对基准时间的回拨量。
	expiredKeyGrace = 24 * time.Hour
	// placeholderChannelDescription 占位通知渠道描述，与租户创建迁移写入的文案保持一致。
	placeholderChannelDescription = "builtin placeholder channel: marks the notification target type"
	// emptyJSONArray 空 JSON 数组字面量，用于技能输入字段与事件命中记录的记录 ID 列表。
	emptyJSONArray = "[]"
	// emptyJSONObject 空 JSON 对象字面量，用于技能固定参数。
	emptyJSONObject = "{}"
)

// coreSeed 汇总一次 core 写入的结果，供事务提交后的副作用（RBAC / etcd / AI）复用。
type coreSeed struct {
	// users 按计划顺序创建的演示用户，第 1 位是租户管理员。
	users []*core.User
	// groups 创建的自建用户组。
	groups []*core.Group
	// capturers 创建的采集器行（etcd 配置在其后写入）。
	capturers []*core.Capturer
	// eventRecordIDs 按计划顺序创建的事件记录 ID，供通知记录引用。
	eventRecordIDs []uint
	// tagRuleIDs 标签规则名称到规则 ID 的索引，供演示流量回填标签归属。
	tagRuleIDs map[string]uint
	// tagRuleTags 标签规则名称到其产出标签的索引，用于把演示流量上的标签回链到规则。
	tagRuleTags map[string][]string
	// written 实际写入的各类实体数量。
	written map[string]int
	// warnings 写入过程中产生的非致命说明。
	warnings []string
}

// coreWriter 承载单事务内的写入进度：已创建的实体、统计与后续步骤所需的索引。
type coreWriter struct {
	// tx 当前事务句柄。
	tx *database.DB
	// plan 待写入的演示数据计划。
	plan *Plan
	// now 统一基准时间（UTC）。
	now time.Time
	// seed 汇总结果。
	seed *coreSeed
	// channels 渠道名称到渠道行的索引。
	channels map[string]*core.NotificationChannel
	// targets 目标名称到目标行的索引。
	targets map[string]*core.NotificationTarget
	// targetGroups 通知组名称到通知组行的索引。
	targetGroups map[string]*core.NotificationGroup
	// roles 角色名称到角色行的索引。
	roles map[string]*core.Role
	// skills 技能名称到技能行的索引。
	skills map[string]*modelsai.AgentSkill
	// eventRules 按计划顺序创建的事件规则。
	eventRules []*tag.TagEventRule
	// conditionIDs 事件规则下标到其条件下标对应的条件 ID。
	conditionIDs [][]uint
}

// eventTargetKey 是通知记录唯一约束（event_type + event_id + target_id）的去重键。
type eventTargetKey struct {
	// eventID 关联的事件记录 ID，0 表示与事件无关。
	eventID uint
	// targetID 通知目标 ID。
	targetID uint
}

// writeCore 在单个事务内写入演示租户的全部 core 数据，任一步失败整体回滚。
func writeCore(ctx context.Context, db *database.DB, p *Plan, now time.Time) (*coreSeed, error) {
	seed := &coreSeed{
		written:     make(map[string]int, len(p.Counts)),
		tagRuleIDs:  make(map[string]uint, len(p.TagRules)),
		tagRuleTags: make(map[string][]string, len(p.TagRules)),
	}
	w := &coreWriter{
		plan:         p,
		now:          now,
		seed:         seed,
		channels:     make(map[string]*core.NotificationChannel, len(p.Channels)),
		targets:      make(map[string]*core.NotificationTarget, len(p.Targets)),
		targetGroups: make(map[string]*core.NotificationGroup, len(p.TargetGroups)),
		roles:        make(map[string]*core.Role, len(p.Roles)),
		skills:       make(map[string]*modelsai.AgentSkill, len(p.Skills)),
	}
	err := db.WithContext(ctx).Transaction(func(tx *database.DB) error {
		w.tx = tx
		return w.write()
	})
	if err != nil {
		return nil, err
	}
	return seed, nil
}

// write 按依赖顺序依次写入各实体：先租户与权限主体，再业务配置，最后事件与技能。
func (w *coreWriter) write() error {
	steps := []func() error{
		w.writeTenant,
		w.writePlaceholderChannels,
		w.writeUsers,
		w.writeRoles,
		w.writeGroups,
		w.writeAccessKeys,
		w.writeCapturers,
		w.writeNotificationChannels,
		w.writeNotificationTargets,
		w.writeNotificationGroups,
		w.writeDatasources,
		w.writeTagRules,
		w.writeTagSamples,
		w.writeEventRules,
		w.writeEventRecords,
		w.writeNotificationRecords,
		w.writeSkills,
		w.writePeriodicPlans,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// writeTenant 创建演示租户。创建者写全零 UUID，表达「由系统自身开通」。
func (w *coreWriter) writeTenant() error {
	tenant := &core.Tenant{
		Name:        w.plan.Tenant,
		Description: w.plan.Description,
		Status:      models.TenantStatusActive,
		CreatedBy:   serializer.NewNilHexUUIDv4(),
	}
	if err := w.tx.Create(tenant).Error; err != nil {
		return errors.Wrapf(err, "failed to create tenant %q", tenant.Name)
	}
	return nil
}

// writePlaceholderChannels 为每个占位符渠道类型写入一条渠道行，与租户创建视图语义一致。
func (w *coreWriter) writePlaceholderChannels() error {
	for _, typ := range message.PlaceholderTypes() {
		channel := &core.NotificationChannel{
			TenantName:  w.plan.Tenant,
			Name:        string(typ),
			Type:        typ,
			Enabled:     true,
			Description: placeholderChannelDescription,
		}
		if err := w.tx.Create(channel).Error; err != nil {
			return errors.Wrapf(err, "failed to create placeholder notification channel %q", typ)
		}
	}
	return nil
}

// writeUsers 创建演示用户：密码先经 bcrypt 哈希，再由 crypto 序列化器加密落库。
func (w *coreWriter) writeUsers() error {
	for i, plan := range w.plan.Users {
		hashed, err := crypto.HashPassword(plan.Password)
		if err != nil {
			return errors.Wrapf(err, "failed to hash password of demo user %d", i)
		}
		user := &core.User{
			UnionID:     serializer.NewHexUUIDv4(),
			OwnerTenant: w.plan.Tenant,
			Username:    plan.Username,
			NickleName:  plan.NickName,
			Password:    serializer.NewCrypto(hashed),
			Email:       plan.Email,
			Active:      true,
		}
		if err := w.tx.Create(user).Error; err != nil {
			return errors.Wrapf(err, "failed to create user %q", user.Username)
		}
		w.seed.users = append(w.seed.users, user)
	}
	w.seed.written["users"] = len(w.seed.users)
	return nil
}

// writeRoles 克隆内置共享角色的权限模板并创建自定义角色。
func (w *coreWriter) writeRoles() error {
	for _, plan := range w.plan.Roles {
		templateIDs, err := builtinRoleTemplates(w.tx, plan.CloneFrom)
		if err != nil {
			return errors.Wrapf(err, "failed to read permission templates of builtin role %q", plan.CloneFrom)
		}
		role := &core.Role{
			OwnerTenant: w.plan.Tenant,
			Name:        plan.Name,
			Description: plan.Description,
			Builtin:     false,
		}
		if err := w.tx.Create(role).Error; err != nil {
			return errors.Wrapf(err, "failed to create role %q", plan.Name)
		}
		for _, templateID := range templateIDs {
			perm := &core.RolePermission{RoleID: role.ID, TemplateID: templateID}
			if err := w.tx.Create(perm).Error; err != nil {
				return errors.Wrapf(err, "failed to link role %q with permission template %d", plan.Name, templateID)
			}
		}
		w.roles[plan.Name] = role
		w.seed.written["roles"]++
	}
	return nil
}

// builtinRoleTemplates 读取内置共享角色的权限模板 ID 列表（升序）。
func builtinRoleTemplates(tx *database.DB, name string) ([]uint, error) {
	var role core.Role
	if err := tx.First(&role, "owner_tenant = ? AND name = ?", base.WideMatchLabel, name).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.Newf("builtin shared role %q not found", name)
		}
		return nil, errors.WithStack(err)
	}
	ids := make([]uint, 0)
	if err := tx.Model(&core.RolePermission{}).Where("role_id = ?", role.ID).
		Order("template_id ASC").Pluck("template_id", &ids).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return ids, nil
}

// writeGroups 创建自建用户组并关联计划中的自定义角色。
func (w *coreWriter) writeGroups() error {
	for _, plan := range w.plan.Groups {
		group := &core.Group{
			OwnerTenant: w.plan.Tenant,
			Name:        plan.Name,
			Description: plan.Description,
			Builtin:     false,
		}
		if err := w.tx.Create(group).Error; err != nil {
			return errors.Wrapf(err, "failed to create group %q", plan.Name)
		}
		linked := make(map[string]struct{}, len(plan.RoleNames))
		for _, roleName := range plan.RoleNames {
			role, ok := w.roles[roleName]
			if !ok {
				return errors.Newf("group %q references role %q that was not created", plan.Name, roleName)
			}
			if _, dup := linked[roleName]; dup {
				continue
			}
			linked[roleName] = struct{}{}
			link := &core.GroupRole{GroupID: group.ID, RoleID: role.ID}
			if err := w.tx.Create(link).Error; err != nil {
				return errors.Wrapf(err, "failed to link group %q with role %q", plan.Name, roleName)
			}
		}
		w.seed.groups = append(w.seed.groups, group)
		w.seed.written["groups"]++
	}
	return nil
}

// writeAccessKeys 创建访问密钥：过期密钥取过去时间，创建后回填最近使用时间与启停状态。
func (w *coreWriter) writeAccessKeys() error {
	for i, plan := range w.plan.AccessKeys {
		if plan.UserIndex < 0 || plan.UserIndex >= len(w.seed.users) {
			return errors.Newf("access key %d has out-of-range user index %d", i, plan.UserIndex)
		}
		var expiredAt *time.Time
		if plan.Expired {
			at := w.now.Add(-expiredKeyGrace)
			expiredAt = &at
		}
		key, err := core.NewAccessKey(
			w.seed.users[plan.UserIndex], plan.Enabled, plan.Description, expiredAt, plan.Domains, []string{w.plan.Tenant},
		)
		if err != nil {
			return errors.Wrapf(err, "failed to build access key %d", i)
		}
		if err := key.CreateWithLimit(w.tx, accessKeyLimit); err != nil {
			return errors.Wrapf(err, "failed to create access key %d", i)
		}
		updates := map[string]interface{}{
			"enabled":    plan.Enabled,
			"expired_at": expiredAt,
		}
		if plan.LastAccessOffset > 0 {
			updates["last_access_at"] = w.now.Add(-plan.LastAccessOffset)
		}
		if err := w.tx.Model(&core.AccessKey{}).Where("id = ?", key.ID).Updates(updates).Error; err != nil {
			return errors.Wrapf(err, "failed to backfill access key %d state", i)
		}
		w.seed.written["accessKeys"]++
	}
	return nil
}

// writeCapturers 只写采集器元数据行；etcd 配置与状态在事务提交后写入。
func (w *coreWriter) writeCapturers() error {
	for _, plan := range w.plan.Capturers {
		capturer := &core.Capturer{
			TenantName: w.plan.Tenant,
			Name:       plan.Name,
			Version:    plan.Version,
		}
		if err := w.tx.Create(capturer).Error; err != nil {
			return errors.Wrapf(err, "failed to create capturer %q", plan.Name)
		}
		w.seed.capturers = append(w.seed.capturers, capturer)
		w.seed.written["capturers"]++
	}
	return nil
}

// writeNotificationChannels 创建通知渠道，渠道配置经 crypto 序列化器加密落库。
func (w *coreWriter) writeNotificationChannels() error {
	for _, plan := range w.plan.Channels {
		channel := &core.NotificationChannel{
			TenantName:  w.plan.Tenant,
			Name:        plan.Name,
			Type:        message.ChannelType(plan.Type),
			Enabled:     plan.Enabled,
			Config:      serializer.NewCrypto([]byte(plan.ConfigJSON)),
			Description: plan.Description,
		}
		if err := w.tx.Create(channel).Error; err != nil {
			return errors.Wrapf(err, "failed to create notification channel %q", plan.Name)
		}
		w.channels[plan.Name] = channel
		w.seed.written["channels"]++
	}
	return nil
}

// writeNotificationTargets 创建通知目标，目标配置同样加密落库。
func (w *coreWriter) writeNotificationTargets() error {
	for _, plan := range w.plan.Targets {
		channel, ok := w.channels[plan.ChannelName]
		if !ok {
			return errors.Newf("notification target %q references channel %q that was not created", plan.Name, plan.ChannelName)
		}
		target := &core.NotificationTarget{
			TenantName:  w.plan.Tenant,
			Name:        plan.Name,
			ChannelID:   channel.ID,
			Type:        message.ChannelType(plan.Type),
			Enabled:     plan.Enabled,
			Config:      serializer.NewCrypto([]byte(plan.ConfigJSON)),
			Language:    plan.Language,
			Description: plan.Description,
		}
		if err := w.tx.Create(target).Error; err != nil {
			return errors.Wrapf(err, "failed to create notification target %q", plan.Name)
		}
		w.targets[plan.Name] = target
		w.seed.written["targets"]++
	}
	return nil
}

// writeNotificationGroups 创建通知目标组及其与目标的关联。
func (w *coreWriter) writeNotificationGroups() error {
	for _, plan := range w.plan.TargetGroups {
		group := &core.NotificationGroup{
			TenantName:  w.plan.Tenant,
			Name:        plan.Name,
			IsDefault:   plan.IsDefault,
			Description: plan.Description,
		}
		if err := w.tx.Create(group).Error; err != nil {
			return errors.Wrapf(err, "failed to create notification group %q", plan.Name)
		}
		linked := make(map[uint]struct{}, len(plan.TargetNames))
		for _, targetName := range plan.TargetNames {
			target, ok := w.targets[targetName]
			if !ok {
				return errors.Newf("notification group %q references target %q that was not created", plan.Name, targetName)
			}
			if _, dup := linked[target.ID]; dup {
				continue
			}
			linked[target.ID] = struct{}{}
			link := &core.NotificationGroupTarget{GroupID: group.ID, TargetID: target.ID}
			if err := w.tx.Create(link).Error; err != nil {
				return errors.Wrapf(err, "failed to add target %q to notification group %q", targetName, plan.Name)
			}
		}
		w.targetGroups[plan.Name] = group
		w.seed.written["targetGroups"]++
	}
	return nil
}

// writeDatasources 创建第三方数据源；演示数据一律不启用，避免注入后触发外部连接。
func (w *coreWriter) writeDatasources() error {
	for _, plan := range w.plan.Datasources {
		source := &core.Datasource{
			TenantName:  w.plan.Tenant,
			Name:        plan.Name,
			Type:        plan.Type,
			Enabled:     false,
			Config:      serializer.NewCrypto([]byte(plan.ConfigJSON)),
			Description: plan.Description,
		}
		if err := w.tx.Create(source).Error; err != nil {
			return errors.Wrapf(err, "failed to create datasource %q", plan.Name)
		}
		w.seed.written["datasources"]++
	}
	return nil
}

// writeTagRules 创建标签识别规则，写入前再次执行 Rego 校验。
func (w *coreWriter) writeTagRules() error {
	for _, plan := range w.plan.TagRules {
		if err := tagengine.ValidateRego(plan.Rego); err != nil {
			return errors.Wrapf(err, "tag rule %q Rego failed validation", plan.Name)
		}
		rule := &tag.TagRule{
			TenantName:   w.plan.Tenant,
			Model:        models.TaggableModelKeyHttpTransport,
			Name:         plan.Name,
			Description:  plan.Description,
			Rego:         plan.Rego,
			RevealFields: datatypes.NewJSONSlice(make([]string, 0)),
			Enabled:      plan.Enabled,
		}
		if err := w.tx.Create(rule).Error; err != nil {
			return errors.Wrapf(err, "failed to create tag rule %q", plan.Name)
		}
		// 记录规则 ID 与产出标签：演示流量不经过标签识别阶段，写入后需据此回填标签归属；
		// 产出标签从 Rego 正文解析，与计划校验使用同一口径
		w.seed.tagRuleIDs[plan.Name] = rule.ID
		w.seed.tagRuleTags[plan.Name] = tagsOfRego(plan.Rego)
		w.seed.written["tagRules"]++
	}
	return nil
}

// writeTagSamples 创建标签规则验证样例。
func (w *coreWriter) writeTagSamples() error {
	for _, plan := range w.plan.TagSamples {
		sample := &tag.TagRuleSample{
			TenantName:  w.plan.Tenant,
			Model:       models.TaggableModelKeyHttpTransport,
			Name:        plan.Name,
			Input:       datatypes.JSON([]byte(plan.InputJSON)),
			Description: plan.Description,
		}
		if err := w.tx.Create(sample).Error; err != nil {
			return errors.Wrapf(err, "failed to create tag sample %q", plan.Name)
		}
		w.seed.written["tagSamples"]++
	}
	return nil
}

// writeEventRules 创建标签事件规则及其条件，并记录条件 ID 供命中明细引用。
// 规则即主体：主体字段写在规则上，条件只写自身字段（名称、窗口、阈值、表达式、启用与描述）。
func (w *coreWriter) writeEventRules() error {
	w.eventRules = make([]*tag.TagEventRule, 0, len(w.plan.EventRules))
	w.conditionIDs = make([][]uint, len(w.plan.EventRules))
	for i, plan := range w.plan.EventRules {
		group, ok := w.targetGroups[plan.TargetGroupName]
		if !ok {
			return errors.Newf("event rule %q references notification group %q that was not created", plan.Name, plan.TargetGroupName)
		}
		rule := &tag.TagEventRule{
			TenantName:          w.plan.Tenant,
			Name:                plan.Name,
			Enabled:             plan.Enabled,
			MatchAll:            plan.MatchAll,
			Model:               plan.Model,
			Dimension:           plan.Dimension,
			Item:                plan.Item,
			SubdivideClientID:   plan.SubdivideClientID,
			SubdivideUserID:     plan.SubdivideUserID,
			NotificationGroupID: &group.ID,
			SuppressWindow:      serializer.DurationNS(plan.SuppressWindow),
			Description:         plan.Description,
		}
		if err := w.tx.Create(rule).Error; err != nil {
			return errors.Wrapf(err, "failed to create event rule %q", plan.Name)
		}
		ids := make([]uint, 0, len(plan.Conditions))
		for _, condition := range plan.Conditions {
			row := &tag.TagEventCondition{
				TagEventRuleID: rule.ID,
				Name:           condition.Name,
				Window:         serializer.DurationNS(condition.Window),
				Threshold:      condition.Threshold,
				Expression:     condition.Expression,
				Enabled:        condition.Enabled,
				Description:    condition.Description,
			}
			if err := w.tx.Create(row).Error; err != nil {
				return errors.Wrapf(err, "failed to create event rule %q condition %q", plan.Name, condition.Name)
			}
			ids = append(ids, row.ID)
		}
		w.eventRules = append(w.eventRules, rule)
		w.conditionIDs[i] = ids
		w.seed.written["eventRules"]++
	}
	return nil
}

// writeEventRecords 创建事件记录及其命中明细：命中明细的主体快照取自规则主体，
// 条件的阈值、窗口与名称取自对应条件。
func (w *coreWriter) writeEventRecords() error {
	for i, plan := range w.plan.EventRecords {
		if plan.RuleIndex < 0 || plan.RuleIndex >= len(w.plan.EventRules) {
			return errors.Newf("event record %d has out-of-range rule index %d", i, plan.RuleIndex)
		}
		rulePlan := w.plan.EventRules[plan.RuleIndex]
		rule := w.eventRules[plan.RuleIndex]
		hits := make([]tag.TagEventRecordHit, 0, len(plan.Hits))
		for _, hit := range plan.Hits {
			if hit.ConditionIndex < 0 || hit.ConditionIndex >= len(rulePlan.Conditions) {
				return errors.Newf("event record %d has out-of-range condition index %d", i, hit.ConditionIndex)
			}
			condition := rulePlan.Conditions[hit.ConditionIndex]
			hits = append(hits, tag.TagEventRecordHit{
				ConditionID:   w.conditionIDs[plan.RuleIndex][hit.ConditionIndex],
				ConditionName: condition.Name,
				Model:         rulePlan.Model,
				Dimension:     rulePlan.Dimension,
				Item:          rulePlan.Item,
				Count:         uint64(hit.Count),
				Threshold:     condition.Threshold,
				Window:        serializer.DurationNS(condition.Window),
				IDs:           serializer.HexUUIDs{},
			})
		}
		record := &tag.TagEventRecord{
			TenantName: w.plan.Tenant,
			RuleID:     rule.ID,
			RuleName:   rule.Name,
			MatchAll:   rulePlan.MatchAll,
			DedupKey:   dedupKey(w.plan.Tenant, rule.ID, plan.Hits, rulePlan.Conditions),
			Status:     plan.Status,
			DetectedAt: w.now.Add(-plan.DetectedOffset),
			Hits:       hits,
		}
		if err := w.tx.Create(record).Error; err != nil {
			return errors.Wrapf(err, "failed to create event record %d", i)
		}
		w.seed.eventRecordIDs = append(w.seed.eventRecordIDs, record.ID)
		w.seed.written["eventRecords"]++
		w.seed.written["eventHits"] += len(hits)
	}
	return nil
}

// writeNotificationRecords 创建通知发送记录。
// 表上 (event_type, event_id, target_id) 为唯一约束，因此未关联合事件（event_id=0）的记录
// 在同一目标上重复出现时会被跳过——计划在大规模下会产生这种组合，跳过以保证写入成功，
// 并把实际条数回填到统计中。
func (w *coreWriter) writeNotificationRecords() error {
	used := make(map[eventTargetKey]struct{}, len(w.plan.NotificationRecords))
	for i, plan := range w.plan.NotificationRecords {
		target, ok := w.targets[plan.TargetName]
		if !ok {
			return errors.Newf("notification record %d references target %q that was not created", i, plan.TargetName)
		}
		channel, ok := w.channels[plan.ChannelName]
		if !ok {
			return errors.Newf("notification record %d references channel %q that was not created", i, plan.ChannelName)
		}
		var eventID uint
		if plan.EventRecordIndex >= 0 {
			if plan.EventRecordIndex >= len(w.seed.eventRecordIDs) {
				return errors.Newf("notification record %d has out-of-range event index %d", i, plan.EventRecordIndex)
			}
			eventID = w.seed.eventRecordIDs[plan.EventRecordIndex]
		}
		key := eventTargetKey{eventID: eventID, targetID: target.ID}
		if _, dup := used[key]; dup {
			continue
		}
		used[key] = struct{}{}

		var notifiedAt *time.Time
		if plan.NotifiedOffset > 0 {
			at := w.now.Add(-plan.NotifiedOffset)
			notifiedAt = &at
		}
		record := &core.NotificationRecord{
			TenantName:  w.plan.Tenant,
			EventType:   models.EventTypeTagEventRecord,
			EventID:     eventID,
			TargetID:    target.ID,
			ChannelID:   channel.ID,
			ChannelType: message.ChannelType(plan.ChannelType),
			Status:      models.NotificationRecordStatus(plan.Status),
			Error:       plan.Err,
			MessageID:   plan.MessageID,
			Payload:     plan.Payload,
			NotifiedAt:  notifiedAt,
		}
		created := w.now.Add(-plan.CreatedOffset).UTC()
		record.CreatedAt = created
		record.UpdatedAt = created
		if err := w.tx.Create(record).Error; err != nil {
			return errors.Wrapf(err, "failed to create notification record %d", i)
		}
		w.seed.written["notificationRecords"]++
	}
	if skipped := len(w.plan.NotificationRecords) - w.seed.written["notificationRecords"]; skipped > 0 {
		w.seed.warnings = append(w.seed.warnings,
			translate.T("demo.warning.notification-skipped", map[string]any{"Count": skipped}))
	}
	return nil
}

// writeSkills 创建自定义技能：正文加密落库，输入字段与固定参数写空 JSON 容器。
func (w *coreWriter) writeSkills() error {
	for _, plan := range w.plan.Skills {
		skill := &modelsai.AgentSkill{
			TenantName:      w.plan.Tenant,
			Source:          models.SkillSourceCustom,
			Name:            plan.Name,
			Description:     plan.Description,
			Content:         serializer.NewCrypto([]byte(plan.Content)),
			Enabled:         plan.Enabled,
			PeriodicCapable: plan.PeriodicCapable,
			InputFields:     datatypes.JSON([]byte(emptyJSONArray)),
			FixedFields:     datatypes.JSON([]byte(emptyJSONObject)),
		}
		if err := w.tx.Create(skill).Error; err != nil {
			return errors.Wrapf(err, "failed to create skill %q", plan.Name)
		}
		w.skills[plan.Name] = skill
		w.seed.written["skills"]++
	}
	return nil
}

// writePeriodicPlans 创建周期报告计划，属主取租户管理员，默认按计划停用。
func (w *coreWriter) writePeriodicPlans() error {
	if len(w.seed.users) == 0 {
		return errors.New("demo data has no users, cannot create periodic plans")
	}
	owner := w.seed.users[0]
	for _, plan := range w.plan.PeriodicPlans {
		skill, ok := w.skills[plan.SkillName]
		if !ok {
			return errors.Newf("periodic plan %q references skill %q that was not created", plan.Name, plan.SkillName)
		}
		nextRun := w.now.Add(plan.NextRunOffset)
		row := &modelsai.PeriodicReportPlan{
			TenantName:    w.plan.Tenant,
			Name:          plan.Name,
			Description:   plan.Description,
			SkillID:       skill.ID,
			CronSpec:      plan.Cron,
			InputValues:   datatypes.JSON([]byte(plan.InputValuesJSON)),
			Enabled:       plan.Enabled,
			UserUnionID:   owner.UnionID,
			RetentionDays: plan.RetentionDays,
			NextRunAt:     &nextRun,
		}
		if err := w.tx.Create(row).Error; err != nil {
			return errors.Wrapf(err, "failed to create periodic plan %q", plan.Name)
		}
		w.seed.written["periodicPlans"]++
	}
	return nil
}

// dedupKey 计算事件记录的抑制指纹：sha256(租户 + 规则 ID + 排序后的条件命中键) 的小写十六进制。
// 命中键由条件名称与命中次数组成，命中顺序不影响结果，保证同一语义事件得到同一指纹。
func dedupKey(tenant string, ruleID uint, hits []EventHitPlan, conditions []EventConditionPlan) string {
	keys := make([]string, 0, len(hits))
	for _, hit := range hits {
		name := ""
		if hit.ConditionIndex >= 0 && hit.ConditionIndex < len(conditions) {
			name = conditions[hit.ConditionIndex].Name
		}
		keys = append(keys, fmt.Sprintf("%s#%d", name, hit.Count))
	}
	sort.Strings(keys)
	payload := strings.Join([]string{
		tenant,
		strconv.FormatUint(uint64(ruleID), 10),
		strings.Join(keys, ","),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// writeRBAC 写入成员关系（g 行）并物化自建用户组的权限行（p 行），完成后广播策略变更。
// 未提供策略引擎时跳过并在结果中记录说明。
func writeRBAC(ctx context.Context, deps Deps, p *Plan, seed *coreSeed, result *Result) error {
	if deps.Enforcer == nil {
		result.Skipped = appendUnique(result.Skipped, skipNoRBACEngine)
		result.Counts["memberships"] = 0
		return nil
	}
	err := rbac.WithWriteLock(func() error {
		for _, membership := range p.Memberships {
			if membership.UserIndex < 0 || membership.UserIndex >= len(seed.users) {
				return errors.Newf("membership has out-of-range user index %d", membership.UserIndex)
			}
			unionID := seed.users[membership.UserIndex].UnionID.String()
			groupKey := core.GroupKey(membership.GroupOwner, membership.GroupName)
			if _, err := deps.Enforcer.AddGroupingPolicy(unionID, groupKey, p.Tenant); err != nil {
				return errors.Wrapf(err, "failed to write membership of user %d in group %q", membership.UserIndex, membership.GroupName)
			}
		}
		for _, group := range p.Groups {
			if _, _, err := rbac.ReconcileGroupLocked(deps.Core.WithContext(ctx), deps.Enforcer, p.Tenant, group.Name); err != nil {
				return errors.Wrapf(err, "failed to materialize permission rows for group %q", group.Name)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	result.Counts["memberships"] = len(p.Memberships)
	if deps.HotSync == nil {
		result.Warnings = appendUnique(result.Warnings, translate.T(warnNoRBACBroadcast, nil))
		return nil
	}
	// 事件租户取演示数据所属租户（p.Tenant），供面板按租户筛选演示变更
	if err := deps.HotSync.Broadcast(ctx, hotsync.ScopeRBAC, p.Tenant, "", "demo-inject"); err != nil {
		return errors.Wrapf(err, "failed to broadcast RBAC changes")
	}
	return nil
}

// capturerEtcdEntry 是一条待写入 etcd 的采集器键值对。
type capturerEtcdEntry struct {
	// key etcd 键（report.../cfg）。
	key string
	// value proto 序列化后的配置。
	value []byte
}

// capturerEtcdEntries 构造采集器的 etcd 键值对，只包含配置键（cfg）。
//
// 刻意不产出运行状态键（sts）：演示环境没有任何采集器在运行，写入 RUNNING 心跳会让
// 「系统状态 - 采集器」页显示并不存在的在线会话。该页只读真实心跳（带租约、离线即过期），
// 因此演示采集器只作为「已配置未运行」出现在采集器管理列表。
func capturerEtcdEntries(p *Plan) ([]capturerEtcdEntry, error) {
	entries := make([]capturerEtcdEntry, 0, len(p.Capturers))
	for _, plan := range p.Capturers {
		resource := &reporter_v1.Resource{Tenant: p.Tenant, Name: plan.Name, Version: plan.Version}
		// 采集端（internal/adapter/capture）把 timeout 按秒解释，故此处写入秒数。
		config := &reporter_v1.Config{
			Device:  plan.Device,
			SnapLen: plan.SnapLen,
			Promisc: plan.Promisc,
			Timeout: int64(plan.Timeout / time.Second),
			BpfExpr: plan.BPF,
			Enabled: true,
		}
		payload, err := core.ReporterConfigMarshalAsBytes(config)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to serialize config of capturer %q", plan.Name)
		}
		entries = append(entries, capturerEtcdEntry{
			key:   core.ReporterConfigKey(resource),
			value: payload,
		})
	}
	return entries, nil
}

// writeCapturerEtcd 把采集器配置写入 etcd（仅 cfg，不写运行状态），键结构复用 core 包的 reporter 键生成函数。
// 未提供 etcd 时跳过并记录说明。
func writeCapturerEtcd(ctx context.Context, deps Deps, p *Plan, result *Result) error {
	if deps.Etcd == nil {
		result.Skipped = appendUnique(result.Skipped, skipNoEtcd)
		return nil
	}
	entries, err := capturerEtcdEntries(p)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := deps.Etcd.Put(ctx, entry.key, string(entry.value)); err != nil {
			return errors.Wrapf(err, "failed to write etcd config for capturer %q", entry.key)
		}
	}
	return nil
}
