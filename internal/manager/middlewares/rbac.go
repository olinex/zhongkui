package middlewares

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/rbac"
)

// BroadcastRbacChange 广播 RBAC 策略变更事件（管理端写路径使用）。
// 在元数据写入与本地物化均已完成（DB 已提交）后调用，通知其它副本重载策略。
// 广播属尽力而为：同步器为 nil 时直接跳过，广播失败仅记录告警，
// 均不影响已提交的业务变更与接口成功语义。
//
// 参数:
//   - c: Gin 上下文（作为广播 ctx 与请求日志来源）
//   - sync: 模块层策略同步器（注册期依赖，可为 nil）
//   - reason: 触发本次变更的写路径标识
func BroadcastRbacChange(c *gin.Context, sync *rbac.Sync, reason string) {
	if sync == nil {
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
