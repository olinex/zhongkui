package demo

import (
	"context"
	"fmt"

	clientv3 "go.etcd.io/etcd/client/v3"

	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// rbacResidueCheck 描述一条 rbac_policies 残留检查：策略类型与承载租户的列。
//
// g 行是「用户 → 用户组」的成员关系，租户写在 v2；p 行是「用户组 → 权限」的物化结果，
// 物化租户写在 v3（自建组等于归属租户，共享组为 "*"）。
type rbacResidueCheck struct {
	// ptype 策略类型：g 或 p。
	ptype string
	// column 承载租户的列名：g 行为 v2，p 行为 v3。
	column string
	// detail 该检查项说明的 i18n 键。
	detail string
}

// rbacResidueChecks 是 rbac_policies 的残留检查清单。
var rbacResidueChecks = []rbacResidueCheck{
	{ptype: "g", column: "v2", detail: "demo.audit.check.membership"},
	{ptype: "p", column: "v3", detail: "demo.audit.check.group-policy"},
}

// Audit 审计一个演示租户在各数据域的残留，返回仍有数据的项。
//
// 只有 Count > 0 的项会被返回：空切片表示 core、raw 与 etcd 三个域均已无该租户的数据。
// core 域覆盖租户行本身、该租户的用户/用户组/角色，以及所有以租户为归属维度的业务表
// （清单见 coreTenantTables）与 rbac_policies 的两类策略行；raw 域逐表统计
// rawTenantCleanTables 中的流量与汇总数据；etcd 域统计 reporter/ 下该租户前缀的键数。
//
// Raw / Etcd 为 nil 时对应域直接跳过（不视为残留）；单个 raw 表或 etcd 的统计失败
// 属于「无法确认」而非「确认残留」，只经 Logger 记录告警并跳过该表，不中断审计。
//
// 参数:
//   - ctx: 上下文，nil 时按 context.Background() 处理
//   - deps: 外部依赖，Core 必填
//   - tenant: 待审计的演示租户名称
//
// 返回值:
//   - []Residue: 残留明细，按 core 表清单、rbac_policies、raw 表清单、etcd 的顺序排列
//   - error: core 连接缺失或 core 侧统计失败（此时无法判定是否干净）
func Audit(ctx context.Context, deps Deps, tenant string) ([]Residue, error) {
	if deps.Core == nil {
		return nil, errors.New("demo residue audit requires a core database connection")
	}
	ctx = ensureContext(ctx)
	residues := make([]Residue, 0)

	for _, target := range coreTenantTables {
		count, err := countTenantRows(ctx, deps.Core, target.table, target.column+" = ?", tenant)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to count residual rows in core table %s", target.table)
		}
		if count > 0 {
			residues = append(residues, Residue{
				Table:  target.table,
				Count:  count,
				Detail: fmt.Sprintf("%s = %q", target.column, tenant),
			})
		}
	}

	for _, check := range rbacResidueChecks {
		count, err := countTenantRows(ctx, deps.Core, "rbac_policies", "ptype = ? AND "+check.column+" = ?", check.ptype, tenant)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to count residual %s rows in rbac_policies", check.ptype)
		}
		if count > 0 {
			residues = append(residues, Residue{
				Table: "rbac_policies",
				Count: count,
				Detail: translate.T("demo.audit.ptype-residue", map[string]any{
					"Check":  translate.T(check.detail, nil),
					"Ptype":  check.ptype,
					"Column": check.column,
					"Tenant": tenant,
				}),
			})
		}
	}

	if deps.Raw != nil {
		for _, table := range rawTenantCleanTables {
			count, err := countTenantRows(ctx, deps.Raw, table, "tenant = ?", tenant)
			if err != nil {
				// 统计失败可能来自连接或内存压力，无法确认是否干净，这里只告警并跳过该表。
				warnAudit(deps, ctx, translate.T("demo.audit.raw-count-failed", map[string]any{
					"Table":  table,
					"Tenant": tenant,
					"Err":    err,
				}))
				continue
			}
			if count > 0 {
				residues = append(residues, Residue{
					Table:  table,
					Count:  count,
					Detail: translate.T("demo.audit.raw-residue", map[string]any{"Tenant": tenant}),
				})
			}
		}
	}

	if deps.Etcd != nil {
		prefix := core.ReporterEtcdPrefix + tenant + "/"
		resp, err := deps.Etcd.Get(ctx, prefix, clientv3.WithPrefix(), clientv3.WithCountOnly())
		if err != nil {
			warnAudit(deps, ctx, translate.T("demo.audit.etcd-count-failed", map[string]any{
				"Prefix": prefix,
				"Err":    err,
			}))
		} else if resp.Count > 0 {
			residues = append(residues, Residue{
				Table:  "etcd",
				Count:  int(resp.Count),
				Detail: translate.T("demo.audit.etcd-residue", map[string]any{"Prefix": prefix}),
			})
		}
	}
	return residues, nil
}

// countTenantRows 统计一张表中满足条件（按租户过滤）的行数。
//
// 表名与列名来自包内固定清单或本文件的字面量，不接受用户输入拼接；
// 租户值始终以参数传入，避免注入。
//
// 参数:
//   - ctx: 上下文
//   - db: 数据库连接（core 或 raw）
//   - table: 表名
//   - condition: 参数化的过滤条件
//   - args: 过滤条件参数
//
// 返回值:
//   - int: 行数
//   - error: 查询失败
func countTenantRows(ctx context.Context, db *database.DB, table, condition string, args ...interface{}) (int, error) {
	var count int64
	if err := db.WithContext(ctx).Table(table).Where(condition, args...).Count(&count).Error; err != nil {
		return 0, errors.WithStack(err)
	}
	return int(count), nil
}

// warnAudit 在提供日志记录器时输出审计告警；未提供时静默跳过（不视为残留）。
func warnAudit(deps Deps, ctx context.Context, message string) {
	if deps.Logger == nil {
		return
	}
	deps.Logger.Ctx(ctx).Warn(message)
}
