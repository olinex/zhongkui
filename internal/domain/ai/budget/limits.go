// Package budget 是 AI 上下文预算的唯一计算点：容量、预算占比、固定开销与各类预留的换算，工具注入
// 与历史消息在可用空间内的分配，以及按 token 从最新消息反向累加选出窗口的规划。本包只做纯计算，
// 不依赖会话存储或运行时，避免循环依赖。
package budget

// toolReserveShare 是工具结果在「输出预留与固定开销之外」的可用空间中最多占用的份额分母：工具预留
// 配置得再大也最多用掉一半，另一半留给历史消息与本轮提问。小窗口档位上工具预留（出厂 20480）会
// 超过整段可用空间，若原样扣减会把历史预算算成 0，故在这里收敛而不是让两方互相挤占。
const toolReserveShare = 2

// InjectionSharesPerTurn 是一次回合内工具注入可重复发生的次数上界：单次工具注入的预算取工具预留的
// 1/InjectionSharesPerTurn，为同一回合内后续的注入（例如模型多次调用 knowledge_search）留出空间，
// 避免首次注入吃满预留、后续结果只能被运行期降级裁剪。
const InjectionSharesPerTurn = 2

// Limits 是一次上下文预算的输入。
type Limits struct {
	// Capacity 是档位的上下文窗口容量（token）；非正数表示容量未知。
	Capacity int
	// Ratio 是预算占比（0, 1]：容量按该比例折算为可用预算。
	Ratio float64
	// OutputReserve 是留给本轮模型输出的 token。
	OutputReserve int
	// ToolReserve 是留给回合内工具结果累积的 token（配置值，实际生效值见 effectiveToolReserve）。
	ToolReserve int
	// Overhead 是本档位每次调用都必然占用的非消息固定开销（系统提示、工具 schema、模板）。
	Overhead int
}

// Budget 返回可用于「滚动摘要 + 窗口历史 + 本轮提问」的 token 预算：容量未知或占比非法时返回 0
// （0 表示不做预算裁剪，由运行期降级兜底）。工具预留按 effectiveToolReserve 收敛后扣减，因此历史
// 预算不会因为工具预留过大而变成负数或 0（只要可用空间本身大于 0）。
func (l Limits) Budget() int {
	if l.Capacity <= 0 || l.Ratio <= 0 {
		return 0
	}
	value := l.availableTokens() - l.effectiveToolReserve()
	if value < 0 {
		return 0
	}
	return value
}

// ToolInjectionBudget 返回单次工具注入可用的 token 预算：容量已知时先按 effectiveToolReserve 收敛
// 工具预留再按 shares 均分，容量未知时无法判断可用空间，直接取配置预留的 1/shares。shares 非正时
// 按 1 处理；结果可能为 0（可用空间容不下任何正文），由注入侧按「至少一条整块」兜底。
func (l Limits) ToolInjectionBudget(shares int) int {
	if shares < 1 {
		shares = 1
	}
	reserve := max(l.ToolReserve, 0)
	if l.Capacity > 0 && l.Ratio > 0 {
		reserve = l.effectiveToolReserve()
	}
	return reserve / shares
}

// availableTokens 返回输出预留与固定开销之外、可被工具结果与历史共同使用的 token 空间。
func (l Limits) availableTokens() int {
	if l.Capacity <= 0 || l.Ratio <= 0 {
		return 0
	}
	value := int(float64(l.Capacity)*l.Ratio) - l.OutputReserve - l.Overhead
	return max(value, 0)
}

// effectiveToolReserve 返回实际生效的工具预留：配置值在可用空间内最多占 toolReserveShare 分之一，
// 且不超过可用空间本身。容量未知时按配置值返回（预算裁剪同样关闭）。
func (l Limits) effectiveToolReserve() int {
	reserve := max(l.ToolReserve, 0)
	if l.Capacity <= 0 || l.Ratio <= 0 {
		return reserve
	}
	available := l.availableTokens()
	reserve = min(reserve, available/toolReserveShare)
	return min(reserve, available)
}

// RetrievalCap 返回按注入预算推导的检索条数上限：以切片下限作为单条最坏占用估算可容纳条数，至少
// 保留 1 条（单条仍超预算时由注入侧整块保留），且不超过 maxTopK。tokens / minChunkTokens 非正或
// maxTopK 非正时视为无法推导，返回 maxTopK（非正时为 0，表示不覆盖检索的条数上限）。
func RetrievalCap(tokens, minChunkTokens, maxTopK int) int {
	if maxTopK <= 0 {
		return 0
	}
	if tokens <= 0 || minChunkTokens <= 0 {
		return maxTopK
	}
	limit := max(tokens/minChunkTokens, 1)
	return min(limit, maxTopK)
}
