package middlewares

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/rbac"
)

// RbacSyncCtxName 是 RBAC 策略同步器在 Gin 上下文中存储的键名。
const RbacSyncCtxName = "rbac-sync"

// RbacSyncMiddleware 创建 Gin 中间件，把模块层 RBAC 策略同步器注入请求上下文。
// 写路径完成「DB 提交 + 本地物化」后经 BroadcastRbacChange 广播变更；
// sync 为 nil 时不注入，BroadcastRbacChange 自动降级为跳过。
//
// 参数:
//   - sync: 模块层策略同步器（可为 nil）
//
// 返回值:
//   - gin.HandlerFunc: 注入同步器的中间件
func RbacSyncMiddleware(sync *rbac.Sync) gin.HandlerFunc {
	return func(c *gin.Context) {
		if sync != nil {
			c.Set(RbacSyncCtxName, sync)
		}
		c.Next()
	}
}

// GetRbacSync 从 Gin 上下文中获取 RBAC 策略同步器。
//
// 注意: 未注册 RbacSyncMiddleware 时触发 panic，这是故意的快速失败设计。
//
// 参数:
//   - c: Gin 上下文
//
// 返回值:
//   - *rbac.Sync: 上下文中的策略同步器
func GetRbacSync(c *gin.Context) *rbac.Sync {
	if value, ok := c.Get(RbacSyncCtxName); ok {
		return value.(*rbac.Sync)
	}
	panic("rbac sync does not exists")
}

// BroadcastRbacChange 广播 RBAC 策略变更事件（管理端写路径使用）。
// 在元数据写入与本地物化均已完成（DB 已提交）后调用，通知其它副本重载策略。
// 广播属尽力而为：上下文未注入同步器时直接跳过，广播失败仅记录告警，
// 均不影响已提交的业务变更与接口成功语义。
//
// 参数:
//   - c: Gin 上下文（用于取得同步器与请求日志）
//   - reason: 触发本次变更的写路径标识
func BroadcastRbacChange(c *gin.Context, reason string) {
	value, ok := c.Get(RbacSyncCtxName)
	if !ok {
		return
	}
	sync, ok := value.(*rbac.Sync)
	if !ok || sync == nil {
		return
	}
	if err := sync.Broadcast(c, reason); err != nil {
		if logger, ok := c.Get(LoggerCtxName); ok {
			if apiLogger, ok := logger.(*ApiLogger); ok {
				apiLogger.Warnf(c, nil, "broadcast rbac change failed, reason=%s, err=%v", reason, err)
			}
		}
	}
}
