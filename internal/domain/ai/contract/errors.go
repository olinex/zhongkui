// 本文件声明跨层共享的错误哨兵：持久化层产出，执行层与调度层按 errors.Is 判定。
package contract

import (
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// 跨层共享的错误哨兵：持久化层产生、执行层与调度层经 errors.Is 判定，归属 contract 使
// 上层无需反向依赖具体持久化实现。会话层与交互状态派生直接引用这里的同一变量，不再声明
// 同名副本。
var (
	// ErrSessionNotFound 会话不存在
	ErrSessionNotFound = errors.New("agent session not found")
	// ErrMessageNotFound 消息不存在
	ErrMessageNotFound = errors.New("agent message not found")
	// ErrAgentRunNotFound 运行现场不存在
	ErrAgentRunNotFound = errors.New("agent run not found")
	// ErrAgentRunConsumed 运行现场已被消费（重复恢复）
	ErrAgentRunConsumed = errors.New("agent run already consumed")
	// ErrInteractionLocked 会话已达轮次上限，拒绝新提问（视图层映射为业务码 1305）
	ErrInteractionLocked = errors.New("agent interaction locked")
	// ErrSessionQuotaExceeded 会话数量已达上限，拒绝新建普通会话（视图层映射为业务码 1307）
	ErrSessionQuotaExceeded = errors.New("agent session quota exceeded")
	// ErrInteractionBusy 当前交互状态不允许该操作（视图层映射为业务码 1306）
	ErrInteractionBusy = errors.New("agent interaction busy")
	// ErrInteractionNotFound 交互不存在（含归属不符）
	ErrInteractionNotFound = errors.New("agent interaction not found")
	// ErrInteractionRewindUnavailable 交互已无法回退：该交互之后的产物已被上下文摘要覆盖，或载荷缺少
	// 可续跑的调用清单
	ErrInteractionRewindUnavailable = errors.New("agent interaction rewind unavailable")
)
