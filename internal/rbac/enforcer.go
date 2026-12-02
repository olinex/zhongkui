package rbac

import (
	// 第三方
	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	gormadapter "github.com/casbin/gorm-adapter/v3"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// NewEnforcer 基于核心库构造 Casbin 策略引擎。
//
// 采用 SyncedEnforcer（内部读写锁）而非裸 Enforcer：后台广播触发的全量重载会整体
// 替换策略模型，必须与请求链路上的 Enforce / HasPolicy 等读取互斥，否则存在数据竞争。
// 模型取自 base.RbacModel（鉴权链固定为「用户 → 用户组 → p 行」，角色不参与鉴权）；
// 策略行落在 rbac_policies 表，走 gorm adapter 读写，并关闭其自动迁移
// （表结构由项目的迁移脚本统一管理）。构造时即从共享存储全量加载策略。
//
// 参数:
//   - db: 核心库连接
//
// 返回值:
//   - *casbin.SyncedEnforcer: 已完成策略加载的策略引擎
//   - error: 模型或适配器构造失败时返回错误
func NewEnforcer(db *database.DB) (*casbin.SyncedEnforcer, error) {
	mdl, err := model.NewModelFromString(base.RbacModel)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	gormadapter.TurnOffAutoMigrate(db)
	adapter, err := gormadapter.NewAdapterByDBWithCustomTable(db, &core.RbacPolicy{}, "rbac_policies")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 不启用 casbin 内置日志：鉴权失败的完整上下文（用户、object、方法、租户、原因）
	// 已由 Authorize 中间件统一记录，重复打印策略求值细节只会放大日志量。
	enforcer, err := casbin.NewSyncedEnforcer(mdl, adapter)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return enforcer, nil
}
