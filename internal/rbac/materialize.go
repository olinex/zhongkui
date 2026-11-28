// Package rbac 提供 Casbin 策略引擎的模块层能力：
// 权限策略的物化（用户组 p 行重算）、策略写入的进程级串行化，
// 以及基于 etcd 广播的多进程策略同步与兜底重载。
//
// 视图层（管理端写路径）、CLI（zki sync rbac）与运行时编排均通过依赖注入
// 获取本包的 *Sync，再经中间件注入请求上下文，不自行实现广播与重载。
package rbac

import (
	// 标准库
	"sort"
	"sync"

	// 第三方
	"github.com/casbin/casbin/v2"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// writeMu 串行化「元数据写入 + 物化」与「全量重载」两类临界区。
//
// Casbin 的 p 行差量是「先读现有行、再增删」的非原子序列：两个并发请求各自读到的旧集合
// 不同时，后写入的一方会把另一方的结果覆盖掉。以进程级互斥把元数据写入、物化与策略重载
// 串行化，保证任意时刻只有一条差量或一次重载在跑。
var writeMu sync.Mutex

// WithWriteLock 在持有进程级策略写锁的情况下执行 fn。
//
// 所有会改动角色权限模板、用户组角色关联、用户组成员关系与策略引擎内存的路径
// （含视图层写路径与 *Sync 的重载）都应经本函数包裹，并在 fn 内调用
// ReconcileGroupLocked / ReconcileRoleLocked（避免重入死锁）。
//
// 参数:
//   - fn: 在持锁状态下执行的临界区逻辑
//
// 返回值:
//   - error: fn 返回的错误
func WithWriteLock(fn func() error) error {
	writeMu.Lock()
	defer writeMu.Unlock()
	return fn()
}

// MaterializeNamespace 返回用户组 p 行的物化命名空间：
// 归属 system 的平台用户组与归属 * 的共享内置用户组物化在 "*"，租户用户组物化在其归属命名空间。
//
// 参数:
//   - ownerNamespace: 用户组归属命名空间
//
// 返回值:
//   - string: 物化命名空间
func MaterializeNamespace(ownerNamespace string) string {
	if ownerNamespace == base.SystemNamespace || ownerNamespace == base.WideMatchLabel {
		return base.WideMatchLabel
	}
	return ownerNamespace
}

// groupPolicyTuple 表示用户组应具备的一条权限模板（目标对象 + 动作）。
type groupPolicyTuple struct {
	// Target 目标对象名
	Target string
	// Action 操作名
	Action string
}

// loadGroupPolicyTuples 按「用户组 → 角色 → 权限模板」求出用户组的权限模板并集。
//
// 参数:
//   - db: 数据库连接
//   - groupID: 用户组主键
//
// 返回值:
//   - []groupPolicyTuple: 去重后的权限模板集合，按目标与动作排序
//   - error: 查询失败时返回错误
func loadGroupPolicyTuples(db *database.DB, groupID uint) ([]groupPolicyTuple, error) {
	tuples := make([]groupPolicyTuple, 0)
	err := db.Table("group_roles AS gr").
		Select("DISTINCT t.target AS target, t.action AS action").
		Joins("JOIN role_permissions AS rp ON rp.role_id = gr.role_id").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("gr.group_id = ?", groupID).
		Order("t.target ASC, t.action ASC").
		Scan(&tuples).Error
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return tuples, nil
}

// planGroupPolicies 计算用户组 p 行的差量计划。
//
// existing 为该用户组节点现有的 p 行（Casbin 返回的字段切片，v1..v4 依次为目标、动作、命名空间、效果）；
// desired 为目标权限模板集合（并集，可重复）；nsp 为物化命名空间。
// 已完全匹配目标的行保留；其余现有行进入删除集合；未被现有行覆盖的目标进入新增集合。
// 新增集合按目标与动作排序，保证多次重建的写入顺序一致。
//
// 参数:
//   - nsp: 物化命名空间
//   - desired: 目标权限模板集合
//   - existing: 现有 p 行
//
// 返回值:
//   - add: 待新增的权限模板
//   - remove: 待删除的现有 p 行字段
func planGroupPolicies(nsp string, desired []groupPolicyTuple, existing [][]string) (add []groupPolicyTuple, remove [][]string) {
	pending := make(map[string]groupPolicyTuple, len(desired))
	for _, tuple := range desired {
		pending[tuple.Target+"\x00"+tuple.Action] = tuple
	}
	for _, row := range existing {
		if len(row) < 5 {
			continue
		}
		key := row[1] + "\x00" + row[2]
		if _, ok := pending[key]; ok && row[3] == nsp && row[4] == base.EffectAllow {
			delete(pending, key)
			continue
		}
		remove = append(remove, row)
	}

	add = make([]groupPolicyTuple, 0, len(pending))
	for _, tuple := range pending {
		add = append(add, tuple)
	}
	sort.Slice(add, func(i, j int) bool {
		if add[i].Target != add[j].Target {
			return add[i].Target < add[j].Target
		}
		return add[i].Action < add[j].Action
	})
	return add, remove
}

// ReconcileGroupLocked 在调用方已持有 WithWriteLock 锁的前提下，把指定用户组的 p 行重算为
// 「关联角色权限模板的并集」。
//
// 物化是幂等的：先读取该用户组节点现有 p 行，与目标集合做差量，经 enforcer 增删；
// 目标集合之外的旧行（含命名空间或效果不一致的行）一并删除。
//
// 参数:
//   - db: 数据库连接
//   - enforcer: Casbin 策略引擎（p 行的唯一写入口）
//   - ownerNamespace: 用户组归属命名空间
//   - groupName: 用户组名称
//
// 返回值:
//   - added: 新增的 p 行数量
//   - removed: 删除的 p 行数量
//   - error: 查询或写入失败时返回错误
func ReconcileGroupLocked(
	db *database.DB,
	enforcer *casbin.SyncedEnforcer,
	ownerNamespace, groupName string,
) (added, removed int, err error) {
	groupKey := core.GroupKey(ownerNamespace, groupName)

	var group core.Group
	if err := db.First(&group, "owner_namespace = ? AND name = ?", ownerNamespace, groupName).Error; err != nil {
		return added, removed, errors.WithStack(err)
	}

	tuples, err := loadGroupPolicyTuples(db, group.ID)
	if err != nil {
		return added, removed, err
	}

	existing, err := enforcer.GetFilteredPolicy(0, groupKey)
	if err != nil {
		return added, removed, errors.WithStack(err)
	}
	add, remove := planGroupPolicies(MaterializeNamespace(ownerNamespace), tuples, existing)

	for _, row := range remove {
		ok, removeErr := enforcer.RemovePolicy(groupKey, row[1], row[2], row[3], row[4])
		if removeErr != nil {
			return added, removed, errors.WithStack(removeErr)
		}
		if ok {
			removed++
		}
	}
	for _, tuple := range add {
		ok, addErr := enforcer.AddPolicy(groupKey, tuple.Target, tuple.Action, MaterializeNamespace(ownerNamespace), base.EffectAllow)
		if addErr != nil {
			return added, removed, errors.WithStack(addErr)
		}
		if ok {
			added++
		}
	}
	return added, removed, nil
}

// ReconcileRoleLocked 在调用方已持有 WithWriteLock 锁的前提下，对关联该角色的全部用户组重新物化。
//
// 参数:
//   - db: 数据库连接
//   - enforcer: Casbin 策略引擎
//   - roleID: 角色主键
//
// 返回值:
//   - error: 查询或写入失败时返回错误
func ReconcileRoleLocked(db *database.DB, enforcer *casbin.SyncedEnforcer, roleID uint) error {
	groups := make([]core.Group, 0)
	if err := db.Table("groups AS g").
		Select("DISTINCT g.*").
		Joins("JOIN group_roles AS gr ON gr.group_id = g.id").
		Where("gr.role_id = ?", roleID).
		Scan(&groups).Error; err != nil {
		return errors.WithStack(err)
	}
	for _, group := range groups {
		if _, _, err := ReconcileGroupLocked(db, enforcer, group.OwnerNamespace, group.Name); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileResult 汇总一次「用户组 p 行重建」的结果，供重建命令输出与运维核对。
type ReconcileResult struct {
	// Groups 参与重算的用户组数量
	Groups int
	// Added 新增的 p 行数量
	Added int
	// Removed 删除的 p 行数量
	Removed int
}

// ReconcileAllGroups 遍历全部用户组，按「用户组 → 角色 → 权限模板」重算 p 行。
//
// 供 `zki sync rbac` 重建命令与启动期校验兜底调用：幂等，连续执行两次第二次不产生变更；
// 元数据与 p 行漂移时可据此收敛。
//
// 参数:
//   - db: 数据库连接
//   - enforcer: Casbin 策略引擎
//
// 返回值:
//   - ReconcileResult: 参与重算的用户组数与 p 行增删汇总
//   - error: 查询或写入失败时返回错误
func ReconcileAllGroups(db *database.DB, enforcer *casbin.SyncedEnforcer) (ReconcileResult, error) {
	result := ReconcileResult{}
	err := WithWriteLock(func() error {
		groups := make([]core.Group, 0)
		if err := db.Find(&groups).Error; err != nil {
			return errors.WithStack(err)
		}
		for _, group := range groups {
			added, removed, err := ReconcileGroupLocked(db, enforcer, group.OwnerNamespace, group.Name)
			if err != nil {
				return err
			}
			result.Added += added
			result.Removed += removed
		}
		result.Groups = len(groups)
		return nil
	})
	if err != nil {
		return ReconcileResult{}, err
	}
	return result, nil
}
