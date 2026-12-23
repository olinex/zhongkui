// 本文件实现上下文窗口规划：以预算为界，从最新消息反向累加选出窗口起点，窗口之前的消息即应折叠
// 集合。规划与折叠集合同源，避免「窗口按条数选、折叠按另一套规则选」导致的历史缺口。
package budget

// Result 是一次窗口规划的结果。
type Result struct {
	// WindowStart 是历史中的窗口起点下标（0 表示全部保留）；该下标之前的消息应折叠进摘要。
	WindowStart int
	// EvictedCount 是应折叠的消息条数，等于 WindowStart。
	EvictedCount int
	// WindowTokens 是窗口内历史消息的估算 token 合计。
	WindowTokens int
	// EstimatedTokens 是「摘要 + 窗口历史 + 本轮提问」的估算 token 合计。
	EstimatedTokens int
	// Budget 是本次规划使用的预算。
	Budget int
	// OverBudget 表示即使清空窗口（摘要与本轮提问本身）仍超出预算：交由运行期降级处理。
	OverBudget bool
}

// Plan 按预算规划窗口：summaryTokens 为滚动摘要占用，queryTokens 为本轮提问与业务数据占用，
// historyTokens 为未摘要消息按 seq 升序的逐条估算。
//
// 容量未知（预算 <= 0）时不裁剪：WindowStart 为 0，全部历史进入窗口，由运行期降级兜底。
// 否则从最新一条往前累加，累计超过「预算 − 摘要 − 本轮提问」处即为窗口起点；最新消息即使单条
// 超预算也不会被折叠（折叠集合只取窗口之前的消息）。
func Plan(historyTokens []int, summaryTokens, queryTokens int, limits Limits) Result {
	plan := Result{Budget: limits.Budget()}
	if plan.Budget <= 0 {
		plan.WindowTokens = sumTokens(historyTokens)
		plan.EstimatedTokens = summaryTokens + plan.WindowTokens + queryTokens
		return plan
	}
	remaining := plan.Budget - summaryTokens - queryTokens
	if remaining < 0 {
		remaining = 0
	}
	total := 0
	start := len(historyTokens)
	for i := len(historyTokens) - 1; i >= 0; i-- {
		tokens := historyTokens[i]
		if tokens < 0 {
			tokens = 0
		}
		// 最新一条消息始终保留在窗口内（即使单条就超预算）：折叠集合只取窗口之前的消息，
		// 本轮上下文的最小可用性不能因预算不足而被削掉。
		if i < len(historyTokens)-1 && total+tokens > remaining {
			break
		}
		total += tokens
		start = i
	}
	plan.WindowStart = start
	plan.EvictedCount = start
	plan.WindowTokens = total
	plan.EstimatedTokens = summaryTokens + total + queryTokens
	plan.OverBudget = plan.EstimatedTokens > plan.Budget
	return plan
}

// sumTokens 求估算 token 合计。
func sumTokens(values []int) int {
	total := 0
	for _, value := range values {
		if value > 0 {
			total += value
		}
	}
	return total
}
