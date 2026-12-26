// 本文件是预算与窗口规划的不变量测试：预算公式的兜底、恰好等于预算、单条超预算、摘要占满预算与
// 容量未知等边界都必须给出可解释的窗口起点。

package budget

import "testing"

// TestBudgetFormula 校验预算公式：容量 × 占比 − 固定开销 − 输出预留 − 工具预留，其中工具预留最多
// 占用可用空间的一半（见 toolReserveShare）；缺失容量或占比非法时返回 0（表示不做预算裁剪）。
func TestBudgetFormula(t *testing.T) {
	cases := []struct {
		name   string
		limits Limits
		want   int
	}{
		{
			// 可用空间 8000−2048−500=5452，工具预留配置 4096 超过一半 2726，故生效值取 2726
			name:   "完整公式",
			limits: Limits{Capacity: 10000, Ratio: 0.8, OutputReserve: 2048, ToolReserve: 4096, Overhead: 500},
			want:   2726,
		},
		{
			name:   "容量未知",
			limits: Limits{Ratio: 0.8},
			want:   0,
		},
		{
			name:   "占比非法",
			limits: Limits{Capacity: 10000},
			want:   0,
		},
		{
			name:   "预留超过容量",
			limits: Limits{Capacity: 1000, Ratio: 0.8, OutputReserve: 2048},
			want:   0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.limits.Budget(); got != c.want {
				t.Fatalf("Budget() = %d, want %d", got, c.want)
			}
		})
	}
}

// TestBudgetKeepsHistoryShareOnSmallWindow 校验小窗口下工具预留被收敛到可用空间的一半，历史预算
// 不再因为出厂工具预留（20480）超过整段可用空间而被算成 0。
func TestBudgetKeepsHistoryShareOnSmallWindow(t *testing.T) {
	limits := Limits{Capacity: 8192, Ratio: 0.8, OutputReserve: 2048, ToolReserve: 20480, Overhead: 4000}
	// 可用空间 6553−2048−4000=505；工具预留收敛到 252，历史预算保留 253
	if got := limits.ToolInjectionBudget(InjectionSharesPerTurn); got != 126 {
		t.Fatalf("ToolInjectionBudget() = %d, want 126（252 的一半）", got)
	}
	if got := limits.Budget(); got != 253 {
		t.Fatalf("Budget() = %d, want 253（可用空间的一半）", got)
	}
}

// TestBudgetIgnoresUnknownCapacityForInjection 校验容量未知时不按可用空间收敛工具预留：注入预算取
// 配置预留的 1/shares，历史预算仍为 0（不做预算裁剪）。
func TestBudgetIgnoresUnknownCapacityForInjection(t *testing.T) {
	limits := Limits{Ratio: 0.8, ToolReserve: 20480}
	if got := limits.ToolInjectionBudget(InjectionSharesPerTurn); got != 10240 {
		t.Fatalf("ToolInjectionBudget() = %d, want 10240", got)
	}
	if got := limits.Budget(); got != 0 {
		t.Fatalf("Budget() = %d, want 0（容量未知不做裁剪）", got)
	}
}

// TestRetrievalCap 校验按注入预算推导的检索条数上限：预算充足时等于 maxTopK，紧张时按切片下限收缩，
// 至少保留 1 条；非正入参不覆盖检索上限。
func TestRetrievalCap(t *testing.T) {
	cases := []struct {
		name     string
		tokens   int
		minChunk int
		maxTopK  int
		want     int
	}{
		{name: "预算充足", tokens: 10240, minChunk: 256, maxTopK: 10, want: 10},
		{name: "预算紧张", tokens: 1500, minChunk: 256, maxTopK: 10, want: 5},
		{name: "不足一条", tokens: 100, minChunk: 256, maxTopK: 10, want: 1},
		{name: "预算为零仍保留一条", tokens: 0, minChunk: 256, maxTopK: 10, want: 10},
		{name: "上限为零表示不覆盖", tokens: 10240, minChunk: 256, maxTopK: 0, want: 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := RetrievalCap(c.tokens, c.minChunk, c.maxTopK); got != c.want {
				t.Fatalf("RetrievalCap(%d, %d, %d) = %d, want %d", c.tokens, c.minChunk, c.maxTopK, got, c.want)
			}
		})
	}
}

// TestPlanKeepsHistoryWithinBudget 校验恰好等于预算时保留全部历史、超出预算时从最旧开始折叠。
func TestPlanKeepsHistoryWithinBudget(t *testing.T) {
	limits := Limits{Capacity: 1000, Ratio: 1}
	history := []int{100, 200, 300}
	plan := Plan(history, 0, 0, limits)
	if plan.Budget != 1000 {
		t.Fatalf("预算 = %d, want 1000", plan.Budget)
	}
	if plan.WindowStart != 0 || plan.EvictedCount != 0 {
		t.Fatalf("窗口起点 = %d, 折叠 = %d, want 0/0", plan.WindowStart, plan.EvictedCount)
	}
	if plan.EstimatedTokens != 600 || plan.OverBudget {
		t.Fatalf("估算 = %d, 超预算 = %v, want 600/false", plan.EstimatedTokens, plan.OverBudget)
	}

	exact := Plan(history, 400, 0, limits)
	if exact.EvictedCount != 0 || exact.EstimatedTokens != 1000 {
		t.Fatalf("恰好等于预算：折叠 = %d, 估算 = %d, want 0/1000", exact.EvictedCount, exact.EstimatedTokens)
	}

	tight := Plan(history, 500, 0, limits)
	if tight.EvictedCount != 1 || tight.WindowStart != 1 {
		t.Fatalf("超出预算：窗口起点 = %d, 折叠 = %d, want 1/1", tight.WindowStart, tight.EvictedCount)
	}
	if tight.WindowTokens != 500 {
		t.Fatalf("窗口估算 = %d, want 500", tight.WindowTokens)
	}
}

// TestPlanHandlesSummaryAndQueryOverBudget 校验摘要与本轮提问已占满预算时只保留最新一条历史，
// 且标记超预算（交由运行期降级处理）。
func TestPlanHandlesSummaryAndQueryOverBudget(t *testing.T) {
	plan := Plan([]int{100, 200}, 900, 200, Limits{Capacity: 1000, Ratio: 1})
	if plan.WindowStart != 1 || plan.EvictedCount != 1 {
		t.Fatalf("窗口起点 = %d, 折叠 = %d, want 1/1（只保留最新一条）", plan.WindowStart, plan.EvictedCount)
	}
	if !plan.OverBudget {
		t.Fatalf("估算 = %d, budget = %d, want OverBudget", plan.EstimatedTokens, plan.Budget)
	}
}

// TestPlanKeepsLatestMessageEvenIfOversized 校验单条最新消息超预算时不被折叠：折叠集合只取窗口
// 之前的消息，最新消息始终留在窗口内。
func TestPlanKeepsLatestMessageEvenIfOversized(t *testing.T) {
	plan := Plan([]int{100, 5000}, 0, 0, Limits{Capacity: 1000, Ratio: 1})
	if plan.WindowStart != 1 || plan.EvictedCount != 1 {
		t.Fatalf("窗口起点 = %d, 折叠 = %d, want 1/1", plan.WindowStart, plan.EvictedCount)
	}
	if plan.WindowTokens != 5000 {
		t.Fatalf("窗口估算 = %d, want 5000（最新消息不折叠）", plan.WindowTokens)
	}
}

// TestPlanWithoutCapacityKeepsAll 校验容量未知时不裁剪历史。
func TestPlanWithoutCapacityKeepsAll(t *testing.T) {
	plan := Plan([]int{100, 200}, 50, 10, Limits{})
	if plan.WindowStart != 0 || plan.EvictedCount != 0 || plan.Budget != 0 {
		t.Fatalf("plan = %+v, want 全保留且预算 0", plan)
	}
	if plan.EstimatedTokens != 360 {
		t.Fatalf("估算 = %d, want 360", plan.EstimatedTokens)
	}
}

// TestPlanEmptyHistory 校验空历史时窗口起点为 0。
func TestPlanEmptyHistory(t *testing.T) {
	plan := Plan(nil, 100, 50, Limits{Capacity: 1000, Ratio: 1})
	if plan.WindowStart != 0 || plan.EvictedCount != 0 {
		t.Fatalf("plan = %+v, want 空窗口起点 0", plan)
	}
	if plan.EstimatedTokens != 150 {
		t.Fatalf("估算 = %d, want 150", plan.EstimatedTokens)
	}
}
