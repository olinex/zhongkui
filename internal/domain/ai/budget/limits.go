// Package budget 是 AI 上下文预算的唯一计算点：容量、预算占比、固定开销与各类预留的换算，以及
// 按 token 从最新消息反向累加选出窗口的规划。本包只做纯计算，不依赖会话存储或运行时，避免循环依赖。
package budget

// Limits 是一次上下文预算的输入。
type Limits struct {
	// Capacity 是档位的上下文窗口容量（token）；非正数表示容量未知。
	Capacity int
	// Ratio 是预算占比（0, 1]：容量按该比例折算为可用预算。
	Ratio float64
	// OutputReserve 是留给本轮模型输出的 token。
	OutputReserve int
	// ToolReserve 是留给回合内工具结果累积的 token。
	ToolReserve int
	// Overhead 是本档位每次调用都必然占用的非消息固定开销（系统提示、工具 schema、模板）。
	Overhead int
}

// Budget 返回可用于「滚动摘要 + 窗口历史 + 本轮提问」的 token 预算：容量未知或占比非法时返回 0
// （0 表示不做预算裁剪，由运行期降级兜底）。
func (l Limits) Budget() int {
	if l.Capacity <= 0 || l.Ratio <= 0 {
		return 0
	}
	value := int(float64(l.Capacity)*l.Ratio) - l.OutputReserve - l.ToolReserve - l.Overhead
	if value < 0 {
		return 0
	}
	return value
}
