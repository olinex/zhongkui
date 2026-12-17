package admin

import (
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// missingRoleTemplates 返回满足 scope 条件、但未被指定内置角色覆盖的权限模板键（target + action）。
//
// 覆盖判定按「角色 → role_permissions → rbac_policy_templates」求解；返回值按目标与动作排序，
// 便于失败时直接打印缺口。
func missingRoleTemplates(db *database.DB, owner, role, scopeCondition string, scopeArgs ...any) ([]string, error) {
	missing := make([]string, 0)
	err := db.Table("rbac_policy_templates AS t").
		Select("t.target || ' ' || t.action").
		Where(scopeCondition, scopeArgs...).
		Where(`NOT EXISTS (
			SELECT 1
			FROM role_permissions AS rp
			JOIN roles AS r ON r.id = rp.role_id
			WHERE rp.template_id = t.id AND r.owner_tenant = ? AND r.name = ?
		)`, owner, role).
		Order("t.target ASC, t.action ASC").
		Scan(&missing).Error
	if err != nil {
		return nil, err
	}
	return missing, nil
}

// TestBuiltinRoleTemplateCoverage 守卫内置角色的权限模板覆盖范围。
//
// 断言：
//   - 共享角色 * / tenant-admin 覆盖全部 scope=tenant 模板（租户管理员可自治全部业务权限点）；
//   - 平台角色 system / admin 覆盖全部 scope=system 与 scope=tenant 模板，但通配模板 ('*','*')
//     只属于 system/superuser，不纳入 admin 的期望集合。
//
// 新增接口漏配模板时本测试失败，暴露具体缺口。测试库不可用时由 testdb 自动跳过。
func TestBuiltinRoleTemplateCoverage(t *testing.T) {
	db := testdb.Core(t)

	t.Run("tenant-admin covers all tenant scoped templates", func(t *testing.T) {
		missing, err := missingRoleTemplates(db, base.WideMatchLabel, base.TenantAdminGroup, "t.scope = ?", base.ScopeTenant)
		if err != nil {
			t.Fatalf("query missing tenant-admin templates: %v", err)
		}
		if len(missing) > 0 {
			t.Fatalf("*/tenant-admin 未覆盖以下 scope=tenant 模板：\n%s", strings.Join(missing, "\n"))
		}
	})

	t.Run("system admin covers all system and tenant templates except wildcard", func(t *testing.T) {
		missing, err := missingRoleTemplates(db, base.SystemTenant, base.AdminGroup, "t.scope IN ?", []string{base.ScopeSystem, base.ScopeTenant})
		if err != nil {
			t.Fatalf("query missing admin templates: %v", err)
		}
		wildcardKey := strings.Join([]string{base.WideMatchLabel, base.WideMatchLabel}, " ")
		filtered := make([]string, 0, len(missing))
		for _, key := range missing {
			if key != wildcardKey {
				filtered = append(filtered, key)
			}
		}
		if len(filtered) > 0 {
			t.Fatalf("system/admin 未覆盖以下 scope=system 与 scope=tenant 模板（通配模板除外）：\n%s", strings.Join(filtered, "\n"))
		}
	})
}

// roleTemplateKeys 返回指定角色经 role_permissions 关联的权限模板键集合。
//
// 参数:
//   - db: 数据库连接
//   - owner: 角色归属租户
//   - name: 角色名称
//
// 返回值:
//   - map[roleTemplateKey]struct{}: 权限模板键集合
//   - error: 查询失败时返回错误
func roleTemplateKeys(db *database.DB, owner, name string) (map[roleTemplateKey]struct{}, error) {
	rows := make([]core.RbacPolicyTemplate, 0)
	err := db.Table("role_permissions AS rp").
		Select("t.target AS target", "t.action AS action").
		Joins("JOIN roles AS r ON r.id = rp.role_id").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("r.owner_tenant = ? AND r.name = ?", owner, name).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	keys := make(map[roleTemplateKey]struct{}, len(rows))
	for _, row := range rows {
		keys[roleTemplateKey{target: row.Target, action: row.Action}] = struct{}{}
	}
	return keys, nil
}

// tenantOpsExclusionCondition 是「租户运维」排除的权限模板条件：安全类能力与账号治理。
// Reporter gRPC 上报权限点（grpc:*）由租户流量采集者角色专管，不并入租户运维。
// ETL 是全局资源（不按租户隔离），其权限模板登记为 scope=system 只属于平台角色，
// 租户运维不得持有。
// 租户邀请属账号治理（决定谁能进入本租户），与 user / group / role 同级，只属于 tenant-admin。
// 与 002_fixtures.sql 的 tenant-ops 段、以及 tenantOperationInclusionCondition 一一对应。
const tenantOpsExclusionCondition = `
	t.target NOT LIKE 'web:/api/v1/tag-event/%'
	AND t.target NOT LIKE 'web:/api/v1/ai/periodic-report/%'
	AND t.target NOT LIKE 'web:/api/v1/ai/session/%'
	AND t.target NOT LIKE 'web:/api/v1/ai/agent/%'
	AND t.target NOT LIKE 'web:/api/v1/ai/skill/%'
	AND t.target NOT LIKE 'web:/api/v1/ai/memory/%'
	AND t.target NOT LIKE 'web:/api/v1/ai/prompt/%'
	AND t.target <> 'web:/api/v1/ai/status'
	AND t.target NOT LIKE 'web:/api/v1/admin/user/%'
	AND t.target NOT LIKE 'web:/api/v1/admin/group/%'
	AND t.target NOT LIKE 'web:/api/v1/admin/role/%'
	AND t.target NOT LIKE 'web:/api/v1/admin/invitation/%'
	AND t.target <> 'web:/api/v1/admin/rbac-policy-template/list'
	AND t.target NOT LIKE 'web:/api/v1/etl/%'
	AND t.target NOT LIKE 'grpc:%'`

// tenantOperationInclusionCondition 是「租户运营」纳入的权限模板条件（与排除条件互补）。
const tenantOperationInclusionCondition = `(
	t.target LIKE 'web:/api/v1/tag-event/%'
	OR t.target LIKE 'web:/api/v1/ai/periodic-report/%'
	OR t.target LIKE 'web:/api/v1/ai/session/%'
	OR t.target LIKE 'web:/api/v1/ai/agent/%'
	OR t.target LIKE 'web:/api/v1/ai/skill/%'
	OR t.target LIKE 'web:/api/v1/ai/memory/%'
	OR t.target LIKE 'web:/api/v1/ai/prompt/%'
	OR t.target = 'web:/api/v1/ai/status')`

// TestBuiltinPresetsSeeded 守卫内置角色 / 用户组的种子一致性：
// 每个内置名称都必须同时存在内置角色与内置用户组、两者按同名同归属关联，
// 且除 system/default 外每个用户组都物化出 nsp="*" 的 p 行（追加预设漏种子时本测试失败）。
func TestBuiltinPresetsSeeded(t *testing.T) {
	db := testdb.Core(t)

	cases := []struct {
		owner       string
		name        string
		hasPolicies bool
	}{
		{base.SystemTenant, base.SuperuserGroup, true},
		{base.SystemTenant, base.AdminGroup, true},
		{base.SystemTenant, base.DefaultGroup, false},
		{base.SystemTenant, base.PlatformOpsGroup, true},
		{base.WideMatchLabel, base.TenantAdminGroup, true},
		{base.WideMatchLabel, base.TenantOpsGroup, true},
		{base.WideMatchLabel, base.TenantOperationGroup, true},
		{base.WideMatchLabel, base.TenantReportReaderGroup, true},
		{base.WideMatchLabel, base.TrafficCollectorGroup, true},
	}

	for _, tc := range cases {
		t.Run(tc.owner+"/"+tc.name, func(t *testing.T) {
			var role core.Role
			if err := db.First(&role, "owner_tenant = ? AND name = ? AND builtin = true", tc.owner, tc.name).Error; err != nil {
				t.Fatalf("内置角色 %s/%s 缺失或非内置：%v", tc.owner, tc.name, err)
			}

			var group core.Group
			if err := db.First(&group, "owner_tenant = ? AND name = ? AND builtin = true", tc.owner, tc.name).Error; err != nil {
				t.Fatalf("内置用户组 %s/%s 缺失或非内置：%v", tc.owner, tc.name, err)
			}

			var links int64
			if err := db.Model(&core.GroupRole{}).
				Where("group_id = ? AND role_id = ?", group.ID, role.ID).
				Count(&links).Error; err != nil {
				t.Fatalf("查询用户组角色关联失败：%v", err)
			}
			if links != 1 {
				t.Fatalf("内置用户组 %s/%s 未与同名角色关联", tc.owner, tc.name)
			}

			policies := make([]core.RbacPolicy, 0)
			if err := db.Where("ptype = ? AND v0 = ?", base.PolicyLabel, core.GroupKey(tc.owner, tc.name)).
				Find(&policies).Error; err != nil {
				t.Fatalf("查询用户组 p 行失败：%v", err)
			}
			if !tc.hasPolicies {
				if len(policies) != 0 {
					t.Fatalf("内置用户组 %s/%s 期望无 p 行，实际 %d 条", tc.owner, tc.name, len(policies))
				}
				return
			}
			if len(policies) == 0 {
				t.Fatalf("内置用户组 %s/%s 未物化任何 p 行", tc.owner, tc.name)
			}
			for _, policy := range policies {
				if policy.V3 != base.WideMatchLabel {
					t.Fatalf("内置用户组 %s/%s 的 p 行租户期望 *，实际 %q", tc.owner, tc.name, policy.V3)
				}
			}
		})
	}
}

// TestPlatformOpsCoverage 守卫「平台运维」的权限边界：
// 覆盖除通配模板外的全部 scope=system 模板，且不得持有通配模板（通配只属于 system/superuser）。
func TestPlatformOpsCoverage(t *testing.T) {
	db := testdb.Core(t)

	missing, err := missingRoleTemplates(
		db, base.SystemTenant, base.PlatformOpsGroup,
		"t.scope = ? AND NOT (t.target = ? AND t.action = ?)",
		base.ScopeSystem, base.WideMatchLabel, base.WideMatchLabel,
	)
	if err != nil {
		t.Fatalf("query missing platform-ops templates: %v", err)
	}
	if len(missing) > 0 {
		t.Fatalf("system/platform-ops 未覆盖以下 scope=system 模板（通配模板除外）：\n%s", strings.Join(missing, "\n"))
	}

	var wildcard int64
	if err := db.Table("role_permissions AS rp").
		Joins("JOIN roles AS r ON r.id = rp.role_id").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("r.owner_tenant = ? AND r.name = ? AND t.target = ? AND t.action = ?",
			base.SystemTenant, base.PlatformOpsGroup, base.WideMatchLabel, base.WideMatchLabel).
		Count(&wildcard).Error; err != nil {
		t.Fatalf("query platform-ops wildcard template: %v", err)
	}
	if wildcard != 0 {
		t.Fatalf("system/platform-ops 不应持有通配模板，实际 %d 条", wildcard)
	}
}

// TestEtlPlatformOnly 守卫「ETL 只属于平台角色」的边界。
//
// ETL 的队列 / 任务 / 定时任务是全局资源（视图层不按租户过滤），一旦租户角色持有其
// 权限点，租户就能列出并操作全平台流水线。因此断言：
//   - 所有 ETL 权限模板必须登记为 scope=system；
//   - 除 system 归属角色外，任何角色（含共享租户角色与自定义租户角色）都不得持有；
//   - system/admin 与 system/platform-ops 必须完整覆盖。
func TestEtlPlatformOnly(t *testing.T) {
	db := testdb.Core(t)

	var nonSystem int64
	if err := db.Table("rbac_policy_templates").
		Where("target LIKE ? AND scope <> ?", "web:/api/v1/etl/%", base.ScopeSystem).
		Count(&nonSystem).Error; err != nil {
		t.Fatalf("query etl template scope: %v", err)
	}
	if nonSystem != 0 {
		t.Fatalf("ETL 权限模板必须全部为 scope=system，仍有 %d 条不是", nonSystem)
	}

	held := make([]string, 0)
	if err := db.Table("role_permissions AS rp").
		Select("r.owner_tenant || '/' || r.name || ' ' || t.target").
		Joins("JOIN roles AS r ON r.id = rp.role_id").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("t.target LIKE ? AND r.owner_tenant <> ?", "web:/api/v1/etl/%", base.SystemTenant).
		Order("r.owner_tenant ASC, r.name ASC, t.target ASC").
		Scan(&held).Error; err != nil {
		t.Fatalf("query etl grants: %v", err)
	}
	if len(held) > 0 {
		t.Fatalf("以下非平台角色持有了 ETL 权限点：\n%s", strings.Join(held, "\n"))
	}

	for _, role := range []string{base.AdminGroup, base.PlatformOpsGroup} {
		missing, err := missingRoleTemplates(db, base.SystemTenant, role, "t.target LIKE ?", "web:/api/v1/etl/%")
		if err != nil {
			t.Fatalf("query missing %s etl templates: %v", role, err)
		}
		if len(missing) > 0 {
			t.Fatalf("system/%s 未覆盖以下 ETL 权限点：\n%s", role, strings.Join(missing, "\n"))
		}
	}
}

// TestTenantOpsCoverage 守卫「租户运维」的权限边界：
// 覆盖 scope=tenant 中排除安全类能力与账号治理后的全部模板，且对排除项一条都不持有。
func TestTenantOpsCoverage(t *testing.T) {
	db := testdb.Core(t)

	missing, err := missingRoleTemplates(
		db, base.WideMatchLabel, base.TenantOpsGroup,
		"t.scope = ? AND "+tenantOpsExclusionCondition,
		base.ScopeTenant,
	)
	if err != nil {
		t.Fatalf("query missing tenant-ops templates: %v", err)
	}
	if len(missing) > 0 {
		t.Fatalf("*/tenant-ops 未覆盖以下应有模板：\n%s", strings.Join(missing, "\n"))
	}

	var excluded int64
	if err := db.Table("role_permissions AS rp").
		Joins("JOIN roles AS r ON r.id = rp.role_id").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("r.owner_tenant = ? AND r.name = ?", base.WideMatchLabel, base.TenantOpsGroup).
		Where("NOT (" + tenantOpsExclusionCondition + ")").
		Count(&excluded).Error; err != nil {
		t.Fatalf("query tenant-ops excluded templates: %v", err)
	}
	if excluded != 0 {
		t.Fatalf("*/tenant-ops 不应持有安全类或账号治理模板，实际 %d 条", excluded)
	}
}

// TestTenantOperationCoverage 守卫「租户运营」的权限边界：
// 只覆盖标签 / 告警规则 / 周期报告与 AI 交互类模板，纳入前缀之外的模板一条都不持有。
func TestTenantOperationCoverage(t *testing.T) {
	db := testdb.Core(t)

	missing, err := missingRoleTemplates(
		db, base.WideMatchLabel, base.TenantOperationGroup,
		"t.scope = ? AND "+tenantOperationInclusionCondition,
		base.ScopeTenant,
	)
	if err != nil {
		t.Fatalf("query missing tenant-operation templates: %v", err)
	}
	if len(missing) > 0 {
		t.Fatalf("*/tenant-operation 未覆盖以下应有模板：\n%s", strings.Join(missing, "\n"))
	}

	var outside int64
	if err := db.Table("role_permissions AS rp").
		Joins("JOIN roles AS r ON r.id = rp.role_id").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("r.owner_tenant = ? AND r.name = ?", base.WideMatchLabel, base.TenantOperationGroup).
		Where("NOT " + tenantOperationInclusionCondition).
		Count(&outside).Error; err != nil {
		t.Fatalf("query tenant-operation out-of-scope templates: %v", err)
	}
	if outside != 0 {
		t.Fatalf("*/tenant-operation 不应持有纳入前缀之外的模板，实际 %d 条", outside)
	}
}

// TestTrafficCollectorCoverage 守卫「租户流量采集者」的权限边界：
// 其权限模板集合必须恰好是 Reporter gRPC 的 Watch / Feedback 两个权限点，
// 任何 Web 接口或其它能力误入即失败（采集端凭据只应具备上报权限）。
func TestTrafficCollectorCoverage(t *testing.T) {
	db := testdb.Core(t)

	expected := []roleTemplateKey{
		{target: "grpc:/reporter.v1.ReporterService/Watch", action: base.ActionInvoke},
		{target: "grpc:/reporter.v1.ReporterService/Feedback", action: base.ActionInvoke},
	}

	keys, err := roleTemplateKeys(db, base.WideMatchLabel, base.TrafficCollectorGroup)
	if err != nil {
		t.Fatalf("query traffic-collector templates: %v", err)
	}

	missing := make([]string, 0)
	for _, key := range expected {
		if _, ok := keys[key]; !ok {
			missing = append(missing, key.target+" "+key.action)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("*/traffic-collector 缺少以下 Reporter 权限点：\n%s", strings.Join(missing, "\n"))
	}

	extra := make([]string, 0)
	for key := range keys {
		found := false
		for _, want := range expected {
			if key == want {
				found = true
				break
			}
		}
		if !found {
			extra = append(extra, key.target+" "+key.action)
		}
	}
	if len(extra) > 0 {
		t.Fatalf("*/traffic-collector 持有上报之外的权限模板：\n%s", strings.Join(extra, "\n"))
	}
}

// TestTenantOpsAndOperationDisjoint 守卫「租户运维」与「租户运营」的权限不相交约束。
func TestTenantOpsAndOperationDisjoint(t *testing.T) {
	db := testdb.Core(t)

	opsKeys, err := roleTemplateKeys(db, base.WideMatchLabel, base.TenantOpsGroup)
	if err != nil {
		t.Fatalf("query tenant-ops templates: %v", err)
	}
	operationKeys, err := roleTemplateKeys(db, base.WideMatchLabel, base.TenantOperationGroup)
	if err != nil {
		t.Fatalf("query tenant-operation templates: %v", err)
	}
	if len(opsKeys) == 0 || len(operationKeys) == 0 {
		t.Fatalf("tenant-ops / tenant-operation 权限模板不应为空：%d / %d", len(opsKeys), len(operationKeys))
	}

	intersection := make([]string, 0)
	for key := range opsKeys {
		if _, ok := operationKeys[key]; ok {
			intersection = append(intersection, key.target+" "+key.action)
		}
	}
	if len(intersection) > 0 {
		t.Fatalf("tenant-ops 与 tenant-operation 的权限模板相交：\n%s", strings.Join(intersection, "\n"))
	}
}

// TestTenantReportReaderReadOnly 守卫「租户报告读者」的只读白名单：
// 其权限模板集合必须与预期白名单完全相等，任何写接口误入即失败。
func TestTenantReportReaderReadOnly(t *testing.T) {
	db := testdb.Core(t)

	expected := []roleTemplateKey{
		{target: "web:/api/v1/ai/periodic-report/feed/list", action: "POST"},
		{target: "web:/api/v1/ai/periodic-report/run/list", action: "POST"},
		{target: "web:/api/v1/ai/periodic-report/run/:id/get", action: "POST"},
		{target: "web:/api/v1/ai/periodic-report/watch/list", action: "POST"},
		{target: "web:/api/v1/ai/periodic-report/watch/set", action: "POST"},
		{target: "web:/api/v1/traffic/ipv4-tcp/list", action: "POST"},
		{target: "web:/api/v1/traffic/ipv4-tcp/detail", action: "POST"},
		{target: "web:/api/v1/traffic/ipv6-tcp/list", action: "POST"},
		{target: "web:/api/v1/traffic/ipv6-tcp/detail", action: "POST"},
		{target: "web:/api/v1/traffic/http-transport/list", action: "POST"},
		{target: "web:/api/v1/traffic/http-transport/detail", action: "POST"},
		{target: "web:/api/v1/traffic/http-transport/stack/list", action: "POST"},
		{target: "web:/api/v1/traffic/http2-transport/list", action: "POST"},
		{target: "web:/api/v1/traffic/http2-transport/detail", action: "POST"},
		{target: "web:/api/v1/traffic/api-meta/list", action: "POST"},
		{target: "web:/api/v1/traffic/api-meta/tag-stats", action: "POST"},
		{target: "web:/api/v1/traffic/api-meta/summary", action: "POST"},
		{target: "web:/api/v1/traffic/api-tree/children", action: "POST"},
		{target: "web:/api/v1/traffic/dimension/list", action: "POST"},
		{target: "web:/api/v1/traffic/dimension/summary", action: "POST"},
		{target: "web:/api/v1/traffic/fingerprint/tag-stats", action: "POST"},
		{target: "web:/api/v1/tag-event/record/list", action: "POST"},
		{target: "web:/api/v1/tag-event/record/:id/get", action: "POST"},
		{target: "web:/api/v1/ai/doc/system/list", action: "POST"},
		{target: "web:/api/v1/ai/doc/system/:id/get", action: "POST"},
		{target: "web:/api/v1/ai/doc/system/:id/chunks", action: "POST"},
	}

	keys, err := roleTemplateKeys(db, base.WideMatchLabel, base.TenantReportReaderGroup)
	if err != nil {
		t.Fatalf("query tenant-report-reader templates: %v", err)
	}

	missing := make([]string, 0)
	for _, key := range expected {
		if _, ok := keys[key]; !ok {
			missing = append(missing, key.target+" "+key.action)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("*/tenant-report-reader 缺少以下只读模板：\n%s", strings.Join(missing, "\n"))
	}

	extra := make([]string, 0)
	for key := range keys {
		found := false
		for _, want := range expected {
			if key == want {
				found = true
				break
			}
		}
		if !found {
			extra = append(extra, key.target+" "+key.action)
		}
	}
	if len(extra) > 0 {
		t.Fatalf("*/tenant-report-reader 持有白名单之外的模板（写接口不得进入）：\n%s", strings.Join(extra, "\n"))
	}
}
