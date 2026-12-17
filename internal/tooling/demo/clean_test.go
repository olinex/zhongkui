package demo

import (
	"context"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// requiredCoreTenantTables 是审计清单必须覆盖的 core 表：与清理/审计的需求口径一致，
// 缺少任一表都可能让残留逃过审计。
var requiredCoreTenantTables = []string{
	"tenants",
	"users",
	"access_key_tenants",
	"tenant_invitations",
	"groups",
	"roles",
	"capturers",
	"notification_channels",
	"notification_targets",
	"notification_groups",
	"notification_records",
	"notification_templates",
	"tag_rules",
	"tag_rule_versions",
	"tag_rule_samples",
	"tag_event_rules",
	"tag_event_records",
	"datasources",
	"knowledge_documents",
	"agent_sessions",
	"agent_messages",
	"agent_memories",
	"agent_skills",
	"agent_interactions",
	"agent_runs",
	"agent_session_compactions",
	"periodic_report_plans",
	"periodic_report_runs",
	"periodic_report_plan_watches",
	"http_api_nodes_head",
	"http_api_meta_head",
}

// requiredRawTenantTables 是 raw 库清理与审计必须覆盖的表：全部报文表、协议栈、
// HTTP 传输以及标签与维度汇总表。
var requiredRawTenantTables = []string{
	"http_transports",
	"http2_transports",
	"packet_ethernets",
	"packet_linux_slls",
	"packet_linux_sll2s",
	"packet_ppps",
	"packet_dot11s",
	"packet_ipv4",
	"packet_ipv6",
	"packet_ipv4_tcps",
	"packet_ipv6_tcps",
	"packet_ipv4_udps",
	"packet_ipv6_udps",
	"network_stacks",
	"tag_summings",
	"dimension_summings",
}

// TestCleanupRejectsNonDemoTenant 验证清理入口拒绝一切非 demo- 前缀的租户，
// 且校验先于任何数据库访问：这里传入零值连接句柄，一旦触库就会 panic。
func TestCleanupRejectsNonDemoTenant(t *testing.T) {
	ctx := context.Background()
	placeholder := &database.DB{}
	for _, tenant := range []string{"default", "system", "demo", "prod", "demo_20261209", "Demo-20261209"} {
		if TenantNameValid(tenant) {
			t.Fatalf("%q 不应被判定为合法的演示租户名", tenant)
		}
		result, err := Cleanup(ctx, Deps{Core: placeholder}, tenant)
		if err == nil {
			t.Fatalf("租户 %q 应当被清理入口拒绝", tenant)
		}
		if result != nil {
			t.Fatalf("拒绝清理时不应返回结果，实际为 %+v", result)
		}
	}
}

// TestCleanupRejectsNilCore 验证缺少 core 连接时清理入口返回错误而不 panic。
func TestCleanupRejectsNilCore(t *testing.T) {
	if _, err := Cleanup(context.Background(), Deps{}, "demo-20261209-1030"); err == nil {
		t.Fatal("缺少 core 连接应返回错误")
	}
	if _, err := Cleanup(nil, Deps{}, "demo-20261209-1030"); err == nil {
		t.Fatal("空上下文与缺少 core 连接应返回错误")
	}
}

// TestAuditRejectsNilCore 验证审计入口缺少 core 连接时返回错误：core 是判定残留的
// 必要依据，缺少它无法给出可信结论。
func TestAuditRejectsNilCore(t *testing.T) {
	if _, err := Audit(context.Background(), Deps{}, "demo-20261209-1030"); err == nil {
		t.Fatal("缺少 core 连接应返回错误")
	}
}

// TestListDemoTenantsRejectsNilCore 验证列出租户时缺少 core 连接返回错误。
func TestListDemoTenantsRejectsNilCore(t *testing.T) {
	if _, err := ListDemoTenants(context.Background(), nil); err == nil {
		t.Fatal("缺少 core 连接应返回错误")
	}
}

// TestCoreTenantTablesComplete 验证审计的 core 表清单完整、无重复且列名正确。
func TestCoreTenantTablesComplete(t *testing.T) {
	columns := make(map[string]string, len(coreTenantTables))
	for _, target := range coreTenantTables {
		if target.table == "" || target.column == "" {
			t.Fatalf("表清单存在空表名或空列名：%+v", target)
		}
		if prev, ok := columns[target.table]; ok {
			t.Fatalf("表 %q 在清单中重复（列 %q 与 %q）", target.table, prev, target.column)
		}
		columns[target.table] = target.column
	}
	for _, table := range requiredCoreTenantTables {
		if _, ok := columns[table]; !ok {
			t.Errorf("审计清单缺少表 %q", table)
		}
	}
	if len(coreTenantTables) != len(requiredCoreTenantTables) {
		t.Errorf("审计清单共 %d 张表，期望 %d 张", len(coreTenantTables), len(requiredCoreTenantTables))
	}
	// 三个特殊归属列：租户基表用 name，用户/组/角色用 owner_tenant，API 树 head 用 tenant。
	expectedColumns := map[string]string{
		"tenants":              "name",
		"users":                "owner_tenant",
		"groups":               "owner_tenant",
		"roles":                "owner_tenant",
		"http_api_nodes_head":  "tenant",
		"http_api_meta_head":   "tenant",
		"notification_records": "tenant_name",
	}
	for table, want := range expectedColumns {
		if got := columns[table]; got != want {
			t.Errorf("表 %q 的归属列应为 %q，实际为 %q", table, want, got)
		}
	}
}

// TestRawTenantCleanTablesComplete 验证 raw 表清单完整且无重复。
func TestRawTenantCleanTablesComplete(t *testing.T) {
	seen := make(map[string]struct{}, len(rawTenantCleanTables))
	for _, table := range rawTenantCleanTables {
		if table == "" {
			t.Fatal("raw 表清单存在空表名")
		}
		if _, ok := seen[table]; ok {
			t.Fatalf("raw 表 %q 在清单中重复", table)
		}
		seen[table] = struct{}{}
	}
	for _, table := range requiredRawTenantTables {
		if _, ok := seen[table]; !ok {
			t.Errorf("raw 表清单缺少表 %q", table)
		}
	}
	if len(rawTenantCleanTables) != len(requiredRawTenantTables) {
		t.Errorf("raw 表清单共 %d 张表，期望 %d 张", len(rawTenantCleanTables), len(requiredRawTenantTables))
	}
}

// TestCleanupAuditIntegration 在启用集成测试时验证「注入 → 审计为空 → 清理 → 审计为空 →
// 重复清理幂等」的完整闭环；未设置 ZKI_TEST_INTEGRATION=1 时跳过，保证默认 go test
// 不依赖外部服务。
func TestCleanupAuditIntegration(t *testing.T) {
	if !testdb.IntegrationEnabled() {
		t.Skip("集成测试跳过：需设置 ZKI_TEST_INTEGRATION=1 并配置 core / raw 测试库")
	}
	initTestKeyDerivation(t)
	coreDB := testdb.Core(t)
	rawDB := testdb.Raw(t)
	ctx := context.Background()

	plan, err := BuildPlan(Options{Tenant: "demo-clean-integration", Scale: ScaleSmall, Seed: 23, Now: time.Now().UTC()})
	if err != nil {
		t.Fatalf("规划演示数据失败：%v", err)
	}
	// Enforcer / Etcd / AI / Learner 全部留空：清理与审计必须在缺少可选依赖时仍能完成。
	deps := Deps{Core: coreDB, Raw: rawDB}
	if _, err := Seed(ctx, deps, plan); err != nil {
		t.Fatalf("注入演示数据失败：%v", err)
	}
	// 兜底：断言提前失败时仍尝试清理。
	defer func() { _ = rollbackSeed(context.Background(), deps, plan.Tenant) }()

	// 注入后审计必须能发现该租户的数据：这是「清理后零残留」断言的前提。
	// 反向验证审计没有因为表清单遗漏而永远为空。
	residues, err := Audit(ctx, deps, plan.Tenant)
	if err != nil {
		t.Fatalf("注入后审计失败：%v", err)
	}
	if len(residues) == 0 {
		t.Fatal("注入后审计应能发现演示租户的数据，实际为空")
	}

	result, err := Cleanup(ctx, deps, plan.Tenant)
	if err != nil {
		t.Fatalf("清理演示租户失败：%v", err)
	}
	if result.Tenant != plan.Tenant {
		t.Fatalf("清理结果的租户应为 %q，实际为 %q", plan.Tenant, result.Tenant)
	}
	if got := result.Removed["users"]; got != len(plan.Users) {
		t.Fatalf("删除的用户数应为 %d，实际为 %d", len(plan.Users), got)
	}
	if got := result.Removed["groups"]; got != len(plan.Groups) {
		t.Fatalf("删除的用户组数应为 %d，实际为 %d", len(plan.Groups), got)
	}
	if got := result.Removed["roles"]; got != len(plan.Roles) {
		t.Fatalf("删除的角色数应为 %d，实际为 %d", len(plan.Roles), got)
	}
	if got := result.Removed["tenants"]; got != 1 {
		t.Fatalf("删除的租户行数应为 1，实际为 %d", got)
	}

	// raw 侧删除是 ClickHouse 异步 mutation，轮询等待其收敛后确认零残留。
	waitAuditClean(t, ctx, deps, plan.Tenant)

	again, err := Cleanup(ctx, deps, plan.Tenant)
	if err != nil {
		t.Fatalf("重复清理应幂等成功：%v", err)
	}
	// 租户行已不存在时仍走完整清理链路（用于收敛上次遗留的 raw / etcd 残留），
	// 因此不再有可删除的数据，各项删除计数应全为 0。
	for key, count := range again.Removed {
		if count != 0 {
			t.Fatalf("租户已不存在时 %s 的删除计数应为 0，实际为 %d", key, count)
		}
	}

	tenants, err := ListDemoTenants(ctx, coreDB)
	if err != nil {
		t.Fatalf("列出演示租户失败：%v", err)
	}
	for _, name := range tenants {
		if name == plan.Tenant {
			t.Fatalf("清理后的租户 %q 不应出现在演示租户列表中", plan.Tenant)
		}
	}
}

// waitAuditClean 轮询审计直至零残留，用于等待 ClickHouse 异步 mutation 收敛。
// 超过时限仍有残留则判定失败：core 侧的残留不会随时间自行消失。
func waitAuditClean(t *testing.T, ctx context.Context, deps Deps, tenant string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		residues, err := Audit(ctx, deps, tenant)
		if err != nil {
			t.Fatalf("清理后审计失败：%v", err)
		}
		if len(residues) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("清理后仍有残留：%v", residues)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
