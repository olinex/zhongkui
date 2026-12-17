package demo

import (
	"context"
	"fmt"

	clientv3 "go.etcd.io/etcd/client/v3"

	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

const (
	// apiRootDepth API 树根节点的深度。根节点不属于任何租户，故其 tenant 列为空字符串。
	apiRootDepth int64 = 0
	// apiTenantNodeDepth 租户节点的深度：根节点的直接子节点，key 为租户名。
	// 一个租户在头快照中只有这一个直接挂在根下的节点，其全部后代同行携带同一 tenant。
	apiTenantNodeDepth int64 = 1
)

// tenantTable 描述一张按租户隔离的 core 表及其归属列。
// 表名与列名均取自 internal/migrations/core/001_init.sql，不接受外部输入拼接。
type tenantTable struct {
	// table 表名。
	table string
	// column 归属租户的列名：tenant_name（带外键的业务表）、owner_tenant（users/groups/roles）
	// 或 tenant（API 树 head 快照）。
	column string
}

// coreTenantTables 是审计阶段遍历的「租户维度」core 表清单。
//
// 这些表的行要么以 tenant_name 外键指向 tenants(name) 并随租户级联删除，要么以
// owner_tenant（users/groups/roles）与 tenant（API 树 head）冗余归属，需要清理阶段
// 显式处理。它与清理阶段的删除步骤共同构成「租户数据全集」的核对依据。
//
// access_key_tenants、tenant_invitations、agent_interactions、agent_runs 与
// agent_session_compactions 的行都随租户（或其用户/会话）级联删除，正常不会残留；
// 这里仍显式列出并核对，避免级联未生效或旁路写入让残留逃过审计。
var coreTenantTables = []tenantTable{
	{table: "tenants", column: "name"},
	{table: "users", column: "owner_tenant"},
	{table: "access_key_tenants", column: "tenant_name"},
	{table: "tenant_invitations", column: "tenant_name"},
	{table: "groups", column: "owner_tenant"},
	{table: "roles", column: "owner_tenant"},
	{table: "capturers", column: "tenant_name"},
	{table: "notification_channels", column: "tenant_name"},
	{table: "notification_targets", column: "tenant_name"},
	{table: "notification_groups", column: "tenant_name"},
	{table: "notification_records", column: "tenant_name"},
	{table: "notification_templates", column: "tenant_name"},
	{table: "tag_rules", column: "tenant_name"},
	{table: "tag_rule_versions", column: "tenant_name"},
	{table: "tag_rule_samples", column: "tenant_name"},
	{table: "tag_event_rules", column: "tenant_name"},
	{table: "tag_event_records", column: "tenant_name"},
	{table: "datasources", column: "tenant_name"},
	{table: "knowledge_documents", column: "tenant_name"},
	{table: "agent_sessions", column: "tenant_name"},
	{table: "agent_messages", column: "tenant_name"},
	{table: "agent_memories", column: "tenant_name"},
	{table: "agent_skills", column: "tenant_name"},
	{table: "agent_interactions", column: "tenant_name"},
	{table: "agent_runs", column: "tenant_name"},
	{table: "agent_session_compactions", column: "tenant_name"},
	{table: "periodic_report_plans", column: "tenant_name"},
	{table: "periodic_report_runs", column: "tenant_name"},
	{table: "periodic_report_plan_watches", column: "tenant_name"},
	{table: "http_api_nodes_head", column: "tenant"},
	{table: "http_api_meta_head", column: "tenant"},
}

// rawTenantCleanTables 是 raw 库（ClickHouse）中按租户隔离、清理与审计时需要逐表处理的清单，
// 覆盖全部报文表、协议栈、HTTP 传输与标签/维度汇总表。
//
// 与 seed_raw.go 的 rawTenantTables 不同：后者只包含演示样例直接写入的表，
// 本清单是清理与审计的完整口径，演示流量若经学习流程扩散到其它报文表也能一并清理。
var rawTenantCleanTables = []string{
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

// coreDeleteStep 描述一条按租户删除 core 数据的语句。
type coreDeleteStep struct {
	// key 删除条数在 CleanResult.Removed 中的键名（使用表名，便于阅读）。
	key string
	// statement 参数化删除语句，唯一参数为租户名。
	statement string
}

// coreDeleteSteps 是 core 侧的删除顺序。
//
// users 必须先删：users.owner_tenant 的外键是 ON DELETE RESTRICT，软删除不会释放约束，
// 直接删租户会失败；users 的从属数据（访问密钥、会话、消息、记忆、周期计划等）随
// ON DELETE CASCADE 一并清理。groups / roles 的 owner_tenant 没有指向 tenants 的外键，
// 且可能取 "*"（共享内置组/角色），因此只能按 owner_tenant = <租户> 精确删除。
var coreDeleteSteps = []coreDeleteStep{
	{key: "users", statement: "DELETE FROM users WHERE owner_tenant = ?"},
	{key: "groups", statement: "DELETE FROM groups WHERE owner_tenant = ?"},
	{key: "roles", statement: "DELETE FROM roles WHERE owner_tenant = ?"},
	{key: "tenants", statement: "DELETE FROM tenants WHERE name = ?"},
}

// Cleanup 清理一个演示租户留下的全部数据，并把各类删除条数汇总到清理结果。
//
// 只接受 demo- 前缀的租户：非演示租户直接返回错误且不接触任何数据库，因此不会误删
// 生产租户。租户行不存在时仍走完整清理链路（core 删除影响 0 行），使「上次清理已删除
// 租户但 raw mutation 或 etcd 未清干净」的情况能通过重复清理收敛。
//
// 执行顺序：RBAC 策略 → etcd 采集器键 → core 元数据（users、groups、roles、tenants、
// API 树 head）→ raw 流量表。RBAC 必须先于 core 删除：用户组行一旦删除就无法再按
// group:<tenant>/<name> 定位策略行，会留下永久残留。core 与 RBAC 失败返回错误，
// etcd 与 raw 失败只追加 Warnings（ClickHouse 删除已同步等待 mutation，仍可能因连接
// 或权限问题失败）。
//
// 清理后是否干净由调用方经 Audit 核对，本函数不自行审计，也不调用 Seed / rollbackSeed。
//
// 参数:
//   - ctx: 上下文，nil 时按 context.Background() 处理
//   - deps: 外部依赖，Core 必填；Enforcer / Etcd / Raw 缺失时跳过对应域
//   - tenant: 待清理的演示租户名称，必须为 demo- 前缀
//
// 返回值:
//   - *CleanResult: 清理结果（租户、各类删除条数、非致命告警）
//   - error: 参数非法、core 查询/删除失败或 RBAC 撤销失败
func Cleanup(ctx context.Context, deps Deps, tenant string) (*CleanResult, error) {
	if deps.Core == nil {
		return nil, errors.New("demo cleanup requires a core database connection")
	}
	if !TenantNameValid(tenant) {
		return nil, errors.Newf("refusing to clean tenant %q: only demo- tenants with lowercase letters, digits and hyphens are allowed", tenant)
	}
	ctx = ensureContext(ctx)

	// 租户行是否存在不决定是否清理：租户行已被上次清理删除、但 raw mutation 或 etcd 键
	// 残留时，重复清理仍要走到这些步骤才能真正收敛。core 删除在租户不存在时影响 0 行。
	result := &CleanResult{Tenant: tenant, Removed: make(map[string]int, 8)}

	// 自建用户组名称须在删除元数据之前取出，否则无法定位需要撤销的 p 行。
	groupNames, err := selfBuiltGroupNames(ctx, deps.Core, tenant)
	if err != nil {
		return nil, err
	}
	removedPolicies, err := cleanupRBAC(deps, tenant, groupNames)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to revoke RBAC policies for tenant %q", tenant)
	}
	if deps.Enforcer != nil {
		result.Removed["rbac_policies"] = removedPolicies
		if deps.HotSync == nil {
			result.Warnings = appendUnique(result.Warnings, translate.T(warnNoRBACBroadcast, nil))
		}
	}

	cleanupEtcd(ctx, deps, tenant, result)

	if err := cleanupCoreTables(ctx, deps.Core, tenant, result); err != nil {
		return nil, err
	}
	if err := cleanupAPITreeHead(ctx, deps.Core, tenant, result); err != nil {
		return nil, err
	}
	cleanupRawTenant(ctx, deps.Raw, tenant, result)
	return result, nil
}

// ListDemoTenants 列出 core 库中全部 demo- 前缀的租户名称（按名称升序）。
//
// 供 `zki clear demo --all` 确定清理范围；只做读取，不修改任何数据。
//
// 参数:
//   - ctx: 上下文，nil 时按 context.Background() 处理
//   - core: core 数据库连接，必填
//
// 返回值:
//   - []string: 演示租户名称，无匹配时为空切片
//   - error: 连接缺失或查询失败
func ListDemoTenants(ctx context.Context, core *database.DB) ([]string, error) {
	if core == nil {
		return nil, errors.New("listing demo tenants requires a core database connection")
	}
	ctx = ensureContext(ctx)
	names := make([]string, 0)
	if err := core.WithContext(ctx).
		Table("tenants").
		Where("name LIKE ?", demoTenantPrefix+"%").
		Order("name ASC").
		Pluck("name", &names).Error; err != nil {
		return nil, errors.Wrapf(err, "failed to query tenants with prefix %q", demoTenantPrefix)
	}
	return names, nil
}

// cleanupRBAC 撤销租户的成员关系（g 行）与自建用户组的权限行（p 行），返回删除的策略行数。
//
// 策略行只经 enforcer 增删，不直写 rbac_policies：gorm-adapter 需要在删除的同时更新
// 内存模型，直写数据库会让本进程的鉴权结果与库内策略长期不一致。写入经
// rbac.WithWriteLock 包裹，与其它物化/重载路径串行化。
//
// 参数:
//   - deps: 外部依赖，Enforcer 为 nil 时直接返回
//   - tenant: 演示租户名称
//   - groupNames: 该租户的自建用户组名称（须在删除 groups 行之前取得）
//
// 返回值:
//   - int: 删除的 g 行与 p 行总数
//   - error: 查询或撤销失败
func cleanupRBAC(deps Deps, tenant string, groupNames []string) (int, error) {
	if deps.Enforcer == nil {
		return 0, nil
	}
	removed := 0
	err := rbac.WithWriteLock(func() error {
		grouping, err := deps.Enforcer.GetFilteredGroupingPolicy(2, tenant)
		if err != nil {
			return errors.Wrapf(err, "failed to query memberships for tenant %q", tenant)
		}
		if _, err := deps.Enforcer.RemoveFilteredGroupingPolicy(2, tenant); err != nil {
			return errors.Wrapf(err, "failed to revoke memberships for tenant %q", tenant)
		}
		removed += len(grouping)

		for _, name := range groupNames {
			rows, err := deps.Enforcer.GetFilteredPolicy(0, core.GroupKey(tenant, name))
			if err != nil {
				return errors.Wrapf(err, "failed to query permission rows for group %q", name)
			}
			for _, row := range rows {
				params := make([]interface{}, 0, len(row))
				for _, value := range row {
					params = append(params, value)
				}
				ok, err := deps.Enforcer.RemovePolicy(params...)
				if err != nil {
					return errors.Wrapf(err, "failed to revoke permission rows for group %q", name)
				}
				if ok {
					removed++
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// cleanupEtcd 删除租户在 etcd 中的采集器配置与状态前缀，并广播 RBAC 变更。
//
// 前缀由 core.ReporterEtcdPrefix（已含 reporter/）与租户名拼接，覆盖该租户全部采集器的
// cfg 与 sts 键。任一步失败只追加 Warning：etcd 不可用不应阻断 core 与 raw 的清理。
//
// 参数:
//   - ctx: 上下文
//   - deps: 外部依赖，Etcd 为 nil 时直接返回
//   - tenant: 演示租户名称
//   - result: 清理结果，用于累计删除条数（键 etcd_reporter_keys）与告警
func cleanupEtcd(ctx context.Context, deps Deps, tenant string, result *CleanResult) {
	if deps.Etcd == nil {
		return
	}
	prefix := core.ReporterEtcdPrefix + tenant + "/"
	resp, err := deps.Etcd.Delete(ctx, prefix, clientv3.WithPrefix())
	if err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.etcd-delete-failed", map[string]any{
			"Prefix": prefix,
			"Err":    err,
		}))
	} else {
		result.Removed["etcd_reporter_keys"] = int(resp.Deleted)
	}
	// RBAC 变更已在 cleanupRBAC 中落库并更新内存模型，这里经配置变更总线通知其它副本重载策略；
	// 总线未装配时跳过（在线实例仍由周期兜底收敛）。
	if deps.HotSync == nil {
		return
	}
	// 事件租户取被清理的演示租户（tenant），供面板按租户筛选
	if err := deps.HotSync.Broadcast(ctx, hotsync.ScopeRBAC, tenant, "", "demo-clean"); err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.rbac-broadcast-failed", map[string]any{"Err": err}))
	}
}

// cleanupCoreTables 按 coreDeleteSteps 顺序删除该租户的 core 元数据，并把每条语句的
// RowsAffected 记入清理结果。任一步失败立即返回错误（已执行的步骤保留生效，可重试收敛）。
//
// 参数:
//   - ctx: 上下文
//   - db: core 数据库连接
//   - tenant: 演示租户名称
//   - result: 清理结果，用于累计删除条数
//
// 返回值:
//   - error: 任一删除语句失败
func cleanupCoreTables(ctx context.Context, db *database.DB, tenant string, result *CleanResult) error {
	for _, step := range coreDeleteSteps {
		affected := db.WithContext(ctx).Exec(step.statement, tenant)
		if affected.Error != nil {
			return errors.Wrapf(affected.Error, "failed to clean tenant %q: %s", tenant, step.key)
		}
		result.Removed[step.key] = int(affected.RowsAffected)
	}
	return nil
}

// cleanupAPITreeHead 删除该租户在 API 树 head 快照中的节点与元信息，并把根节点的直接
// 子节点计数回退相应的租户节点数。
//
// head 快照以 tenant 为空字符串且 depth=0 的根节点为起点，租户节点是它的直接子节点（depth=1）；
// 删除租户节点及其后代后，根节点的 childs_count 必须同步回退，否则接口树的懒加载会
// 认为仍有子节点。根行不存在时 UPDATE 自然影响 0 行，无需特判。
//
// 参数:
//   - ctx: 上下文
//   - db: core 数据库连接
//   - tenant: 演示租户名称
//   - result: 清理结果，用于累计删除条数
//
// 返回值:
//   - error: 统计或删除失败
func cleanupAPITreeHead(ctx context.Context, db *database.DB, tenant string, result *CleanResult) error {
	// 租户节点数须在删除之前统计：删除后已无从区分租户节点与其后代。
	var tenantNodes int64
	if err := db.WithContext(ctx).
		Table("http_api_nodes_head").
		Where("tenant = ? AND depth = ?", tenant, apiTenantNodeDepth).
		Count(&tenantNodes).Error; err != nil {
		return errors.Wrapf(err, "failed to count API tree nodes for tenant %q", tenant)
	}

	nodes := db.WithContext(ctx).Exec("DELETE FROM http_api_nodes_head WHERE tenant = ?", tenant)
	if nodes.Error != nil {
		return errors.Wrapf(nodes.Error, "failed to delete API tree nodes for tenant %q", tenant)
	}
	result.Removed["http_api_nodes_head"] = int(nodes.RowsAffected)

	metas := db.WithContext(ctx).Exec("DELETE FROM http_api_meta_head WHERE tenant = ?", tenant)
	if metas.Error != nil {
		return errors.Wrapf(metas.Error, "failed to delete API metadata for tenant %q", tenant)
	}
	result.Removed["http_api_meta_head"] = int(metas.RowsAffected)

	if tenantNodes == 0 {
		return nil
	}
	result.Removed["http_api_tenant_nodes"] = int(tenantNodes)
	if err := db.WithContext(ctx).Exec(
		"UPDATE http_api_nodes_head SET childs_count = GREATEST(childs_count - ?, 0) WHERE tenant = '' AND depth = ?",
		tenantNodes, apiRootDepth,
	).Error; err != nil {
		return errors.Wrapf(err, "failed to fix child count of the API tree root for tenant %q", tenant)
	}
	return nil
}

// cleanupRawTenant 按固定表清单删除 raw 库中该租户的流量与派生数据。
//
// 语句模板（rawDeleteStatement）带 SETTINGS mutations_sync = 2，ClickHouse 会同步等待
// 本副本的 mutation 执行完毕再返回，因此语句成功后紧随的审计不应再看到该租户的数据；
// 语句在内存压力下有限重试，最终失败仍只追加 Warning，由调用方重试清理收敛。
//
// 参数:
//   - ctx: 上下文
//   - raw: raw 数据库连接，nil 时直接返回
//   - tenant: 演示租户名称
//   - result: 清理结果，用于累计告警
func cleanupRawTenant(ctx context.Context, raw *database.DB, tenant string, result *CleanResult) {
	if raw == nil {
		return
	}
	for _, table := range rawTenantCleanTables {
		// 表名来自本包的固定清单，不参与用户输入拼接；租户名按参数传入。
		statement := fmt.Sprintf(rawDeleteStatement, table)
		if _, err := retryOnMemoryPressure(ctx, func() error {
			return raw.WithContext(ctx).Exec(statement, tenant).Error
		}); err != nil {
			result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.raw-delete-failed", map[string]any{
				"Table":  table,
				"Tenant": tenant,
				"Err":    err,
			}))
		}
	}
}
