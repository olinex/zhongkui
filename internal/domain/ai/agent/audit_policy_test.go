package agent

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestNeedsHumanReview_TruthTable 用表驱动逐项验证判定矩阵：5 档审核重要级（must / suggest /
// auto / none / unavailable）与 3 档审核阀门（each / auto / none）的全部组合，断言返回值与矩阵中
// 「人工=true / 自动=false」的结论一致。
func TestNeedsHumanReview_TruthTable(t *testing.T) {
	tests := []struct {
		name  string
		level contract.AuditLevel
		valve models.ReviewValve
		want  bool
	}{
		{"必须审核且逐一审核时需人工", contract.AuditLevelMust, models.ReviewValveEach, true},
		{"必须审核且自动审核时需人工", contract.AuditLevelMust, models.ReviewValveAuto, true},
		{"必须审核且无需审核时需人工", contract.AuditLevelMust, models.ReviewValveNone, true},
		{"建议审核且逐一审核时需人工", contract.AuditLevelSuggest, models.ReviewValveEach, true},
		{"建议审核且自动审核时需人工", contract.AuditLevelSuggest, models.ReviewValveAuto, true},
		{"建议审核且无需审核时可自动", contract.AuditLevelSuggest, models.ReviewValveNone, false},
		{"可自动审核且逐一审核时需人工", contract.AuditLevelAuto, models.ReviewValveEach, true},
		{"可自动审核且自动审核时可自动", contract.AuditLevelAuto, models.ReviewValveAuto, false},
		{"可自动审核且无需审核时可自动", contract.AuditLevelAuto, models.ReviewValveNone, false},
		{"无需审核且逐一审核时需人工", contract.AuditLevelNone, models.ReviewValveEach, true},
		{"无需审核且自动审核时可自动", contract.AuditLevelNone, models.ReviewValveAuto, false},
		{"无需审核且无需审核时可自动", contract.AuditLevelNone, models.ReviewValveNone, false},
		{"分级不可用且逐一审核时需人工", contract.AuditLevelUnavailable, models.ReviewValveEach, true},
		{"分级不可用且自动审核时可自动", contract.AuditLevelUnavailable, models.ReviewValveAuto, false},
		{"分级不可用且无需审核时可自动", contract.AuditLevelUnavailable, models.ReviewValveNone, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := needsHumanReview(tt.level, tt.valve); got != tt.want {
				t.Errorf("needsHumanReview(%q, %q) = %v, want %v", tt.level, tt.valve, got, tt.want)
			}
		})
	}
}

// TestEvaluateGradingUnavailableFollowsFallback 校验分级模型不可用时的审批口径：followValve 下
// 审批只由会话阀门决定（auto 阀门不再产生全量人工审批），forceMust 下所有调用一律人工审核；
// 问卷类调用始终豁免。
func TestEvaluateGradingUnavailableFollowsFallback(t *testing.T) {
	calls := []messaging.ToolCall{
		{ID: "call_api", Name: contract.ApiInvokeToolName, Args: `{"capability":"traffic.list"}`},
		{ID: "call_builtin", Name: "json", Args: `{}`},
		{ID: "call_ask", Name: contract.AskUserToolName, Args: `{"questions":[]}`},
	}
	cases := []struct {
		// name 子测试名
		name string
		// fallback 降级策略
		fallback contract.AuditFallbackStrategy
		// valve 会话审核阀门
		valve models.ReviewValve
		// wantClient client 调用是否需人工审核
		wantClient bool
		// wantBackend 后端调用是否需人工审核
		wantBackend bool
	}{
		{"follow valve with auto", contract.AuditFallbackFollowValve, models.ReviewValveAuto, false, false},
		{"follow valve with each", contract.AuditFallbackFollowValve, models.ReviewValveEach, true, true},
		{"follow valve with none", contract.AuditFallbackFollowValve, models.ReviewValveNone, false, false},
		{"force must with auto", contract.AuditFallbackForceMust, models.ReviewValveAuto, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			middleware, ok := newAuditMiddleware[*schema.Message](
				newAuditor(auditorDeps{Chats: slotResolver(nil), Params: aitest.Params(t, nil)}),
				nil, nil, tc.fallback,
			).(*auditMiddleware[*schema.Message])
			if !ok {
				t.Fatal("unexpected audit middleware type")
			}
			decisions := middleware.evaluate(context.Background(), tc.valve, calls, 1)
			if len(decisions) != len(calls) {
				t.Fatalf("decisions = %d, want %d", len(decisions), len(calls))
			}
			for _, decision := range decisions {
				if decision.AuditLevel != contract.AuditLevelUnavailable && decision.AuditLevel != contract.AuditLevelNone {
					t.Errorf("call %q audit level = %q, want unavailable (or none for the questionnaire)", decision.CallID, decision.AuditLevel)
				}
			}
			if got := decisions[0].ApprovalRequired; got != tc.wantClient {
				t.Errorf("client call approval required = %v, want %v", got, tc.wantClient)
			}
			if got := decisions[1].ApprovalRequired; got != tc.wantBackend {
				t.Errorf("backend call approval required = %v, want %v", got, tc.wantBackend)
			}
			if decisions[2].ApprovalRequired {
				t.Error("the questionnaire call must never require human review")
			}
		})
	}
}
