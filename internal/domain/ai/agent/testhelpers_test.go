package agent

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// testUserUnionID 是单元测试使用的固定属主用户 UnionID。
var testUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000001")

// testParams 构造单元测试用的行为参数读取器。agent 只读取这些键，故用固定值即可，
// 需要覆盖阈值时用 overrides 覆盖。
func testParams(overrides map[string]string) *config.Params {
	values := map[string]string{
		"agent.systemPrompt":                 "base system prompt",
		"agent.generalSystemPrompt":          "general system prompt",
		"agent.auditLevelSystemPrompt":       "audit system prompt",
		"agent.auditFallback":                string(contract.AuditFallbackFollowValve),
		"agent.mcpCatalogTTLSeconds":         "60",
		"agent.skillReserveTokens":           "8192",
		"agent.promptOptimizeSystemPrompt":   "prompt optimize system prompt",
		"agent.nextStepsSystemPrompt":        "next steps system prompt",
		"agent.nextStepsEnabled":             "true",
		"agent.maxToolRounds":                "3",
		"agent.defaultSlot":                  "standard",
		"agent.runDetachGraceSeconds":        "0",
		"agent.llmTimeoutRetryEnabled":       "true",
		"agent.llmTimeoutRetryMaxRetries":    "1",
		"agent.llmTimeoutRetryMultiplier":    "2",
		"retrieval.maxTopK":                  "10",
		"retrieval.adaptiveTopK":             "true",
		"retrieval.adaptiveScoreRatio":       "0.8",
		"retrieval.adaptiveMinClusterGap":    "0.5",
		"retrieval.candidates":               "30",
		"retrieval.paths":                    "hybrid",
		"retrieval.fusion":                   "rrf",
		"retrieval.fineRerank":               "false",
		"retrieval.weightVector":             "0.6",
		"retrieval.weightKeyword":            "0.4",
		"retrieval.rerankSystemPrompt":       "rerank system prompt",
		"retrieval.rerankSnippetLimit":       "500",
		"retrieval.rerankTemperature":        "0.2",
		"retrieval.minRelevanceScore":        "0",
		"retrieval.minVectorSimilarity":      "0.47",
		"retrieval.keywordWindow":            "4",
		"retrieval.keywordRelaxed":           "true",
		"retrieval.keywordScanLimit":         "1000",
		"retrieval.keywordTimeoutMs":         "300",
		"retrieval.queryRewriteEnabled":      "false",
		"retrieval.queryRewriteVariants":     "2",
		"retrieval.queryRewriteSystemPrompt": "test query rewrite system prompt",
		"retrieval.queryRewriteTemperature":  "0",
		"retrieval.queryRewriteTimeoutMs":    "1500",
		"session.topicSystemPrompt":          "topic system prompt",
		"session.maxContextBytes":            "8192",
		"session.maxUserTurns":               "20",
		"session.maxSessions":                "50",
		"context.budgetRatio":                "0.8",
		"context.outputReserveTokens":        "2048",
		"context.toolResultReserveTokens":    "6144",
		"context.toolResultTrimBytes":        "4096",
		"context.retainToolRounds":           "2",
		"memory.enabled":                     "false",
		"memory.topK":                        "3",
		"memory.candidates":                  "10",
		"memory.maxItems":                    "5",
		"memory.maxItemBytes":                "1024",
		"memory.dedupeThreshold":             "0.9",
		"memory.summarySystemPrompt":         "summary system prompt",
		"memory.evictedMessageByteLimit":     "2000",
		"memory.extractSystemPrompt":         "extract system prompt",
		"memory.extractMaxItems":             "3",
		"chunking.mode":                      "structural",
		"chunking.sizeTokens":                "512",
		"chunking.overlapTokens":             "64",
		"chunking.minSizeTokens":             "256",
		"chunking.semanticWindowTokens":      "2048",
		"chunking.semanticSystemPrompt":      "semantic system prompt",
		"eval.answerSystemPrompt":            "eval answer system prompt",
		"eval.chunkRelevanceSystemPrompt":    "eval chunk relevance system prompt",
		"eval.claimsSystemPrompt":            "eval claims system prompt",
		"eval.reverseQuestionsSystemPrompt":  "eval reverse questions system prompt",
		"eval.suggestionsSystemPrompt":       "eval suggestions system prompt",
		"eval.reverseQuestionCount":          "3",
		"eval.snippetLimit":                  "500",
		"sanitize.maxItems":                  "0",
		"sanitize.maxBytes":                  "0",
		"skill.maxContentRunes":              "20000",
	}
	for key, value := range overrides {
		values[key] = value
	}
	settings, err := config.DecodeSettings(values)
	if err != nil {
		panic("agent: decode test params: " + err.Error())
	}
	return config.NewParams(settings)
}

// mustParams 是 testParams 的便捷包装，便于在表驱动测试里直接使用。
func mustParams(t *testing.T, overrides map[string]string) *config.Params {
	t.Helper()
	return testParams(overrides)
}
