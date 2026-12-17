package middlewares

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
)

// BroadcastRbacChange 发布 RBAC 策略变更信号（管理端写路径使用）。
// 在元数据写入与本地物化均已完成（DB 已提交）后调用：总线先同步收敛本进程策略
// （重载策略并刷新租户缓存），再广播事件通知其它副本。总线未装配时静默跳过，
// 发布失败仅记录告警，均不影响已提交的业务变更与接口成功语义。
//
// 参数:
//   - c: Gin 上下文（作为发布 ctx 与请求日志来源）
//   - bus: 统一配置变更总线（注册期依赖，可为 nil）
//   - tenant: 本次变更实际影响的租户；平台级策略变更（如 CLI 全量重建）传空字符串。
//     该值只随事件负载与审计记录落库，RBAC 收敛仍是全量重载，租户不改变收敛语义
//   - reason: 触发本次变更的写路径标识
func BroadcastRbacChange(c *gin.Context, bus *hotsync.Bus, tenant, reason string) {
	if bus == nil {
		return
	}
	if err := bus.Publish(c, hotsync.ScopeRBAC, tenant, "", reason); err != nil {
		if logger, ok := c.Get(LoggerCtxName); ok {
			if apiLogger, ok := logger.(*ApiLogger); ok {
				apiLogger.Warnf(c, nil, "publish rbac change failed, reason=%s, err=%v", reason, err)
			}
		}
	}
}
