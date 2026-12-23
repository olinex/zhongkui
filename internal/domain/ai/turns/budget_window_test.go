// 本文件验证预算驱动的窗口规划：未摘要历史的估算超过档位预算时，窗口之前的消息被折叠进滚动
// 摘要，summary_upto_seq 随窗口起点推进，且历史行不被删除。

package turns

import (
	"context"
	"strings"
	"testing"
)

// TestTurnFoldsUncoveredHistoryWhenOverBudget 校验有真实测量时按预算折叠：容量 20000、占比 0.5，
// 扣除输出 / 工具预留与固定开销后的预算远小于三段长历史，回合开始前应折叠最旧的历史。
func TestTurnFoldsUncoveredHistoryWhenOverBudget(t *testing.T) {
	h := newHarness(t, harnessOptions{
		SlotLimit: 20000,
		Params: map[string]string{
			"context.budgetRatio":             "0.5",
			"context.toolResultReserveTokens": "2048",
			"agent.maxToolRounds":             "1",
		},
		SummaryAnswer: "累计摘要",
		Answer:        "ok",
		Usage:         []usageTurn{{PromptTokens: 5000, CompletionTokens: 10}},
	})
	content := strings.Repeat("历史内容。", 800)
	for i := 0; i < 3; i++ {
		h.seedUserMessage(content)
		h.seedAssistantMessage(content, 5000)
	}

	h.runChat("新的问题")

	sess := h.reloadSession()
	if sess.SummaryUptoSeq == 0 {
		t.Fatalf("summary_upto_seq = 0, want 窗口起点前一条的 seq")
	}
	compactions, err := h.Store.ListCompactions(context.Background(), sess.ID, sess.UserUnionID)
	if err != nil {
		t.Fatalf("list compactions: %v", err)
	}
	if len(compactions) != 1 {
		t.Fatalf("压缩检查点数 = %d, want 1", len(compactions))
	}
	if compactions[0].Reason != "auto" {
		t.Fatalf("压缩原因 = %q, want auto", compactions[0].Reason)
	}
	if compactions[0].TokensBeforeEstimated {
		t.Fatalf("压缩前占用被标记为估算，但会话已有真实测量")
	}
	if compactions[0].TokensBefore != 5000 {
		t.Fatalf("压缩前占用 = %d, want 末次真实测量 5000", compactions[0].TokensBefore)
	}
	if compactions[0].FoldedCount == 0 {
		t.Fatalf("折叠条数 = 0, want 至少一条")
	}
	// 折叠只推进摘要游标，不删除历史行：六条历史 + 本轮用户提问 + 助手回答。
	rows := h.messages()
	if len(rows) != 8 {
		t.Fatalf("消息数 = %d, want 8（折叠不删除历史）", len(rows))
	}
	if compactions[0].UptoSeq != uint64(sess.SummaryUptoSeq) {
		t.Fatalf("检查点 upto_seq = %d, want %d（与窗口起点同源）", compactions[0].UptoSeq, sess.SummaryUptoSeq)
	}
	found := false
	for _, row := range rows {
		if row.Seq == compactions[0].UptoSeq {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("检查点 upto_seq = %d 未对应任何历史消息", compactions[0].UptoSeq)
	}
}
