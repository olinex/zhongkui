package config

import (
	"slices"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// validValues 返回一组可通过全部校验的参数值（与出厂值同量级），供解码与校验用例复用。
func validValues() map[string]string {
	return map[string]string{
		"agent.systemPrompt":                 "system prompt",
		"agent.generalSystemPrompt":          "general system prompt",
		"agent.auditLevelSystemPrompt":       "audit level system prompt",
		"agent.auditFallback":                string(contract.AuditFallbackFollowValve),
		"agent.mcpCatalogTTLSeconds":         "60",
		"agent.skillReserveTokens":           "8192",
		"agent.promptOptimizeSystemPrompt":   "prompt optimize system prompt",
		"agent.nextStepsSystemPrompt":        "next steps system prompt",
		"agent.nextStepsEnabled":             "true",
		"agent.defaultSlot":                  "standard",
		"agent.maxToolRounds":                "10",
		"agent.runDetachGraceSeconds":        "90",
		"agent.llmTimeoutRetryEnabled":       "true",
		"agent.llmTimeoutRetryMaxRetries":    "3",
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
		"session.maxContextBytes":            "32768",
		"session.topicSystemPrompt":          "session topic system prompt",
		"session.maxUserTurns":               "20",
		"session.maxSessions":                "50",
		"context.budgetRatio":                "0.8",
		"context.outputReserveTokens":        "2048",
		"context.toolResultReserveTokens":    "20480",
		"context.toolResultTrimBytes":        "32768",
		"context.retainToolRounds":           "2",
		"memory.enabled":                     "false",
		"memory.topK":                        "5",
		"memory.candidates":                  "20",
		"memory.maxItems":                    "8",
		"memory.maxItemBytes":                "1024",
		"memory.dedupeThreshold":             "0.92",
		"memory.summarySystemPrompt":         "memory summary system prompt",
		"memory.evictedMessageByteLimit":     "2000",
		"memory.extractSystemPrompt":         "memory extract system prompt",
		"memory.extractMaxItems":             "5",
		"chunking.mode":                      "structural",
		"chunking.sizeTokens":                "512",
		"chunking.overlapTokens":             "64",
		"chunking.minSizeTokens":             "256",
		"chunking.semanticWindowTokens":      "2048",
		"chunking.semanticSystemPrompt":      "chunking semantic system prompt",
		"eval.answerSystemPrompt":            "eval answer system prompt",
		"eval.chunkRelevanceSystemPrompt":    "eval chunk relevance system prompt",
		"eval.claimsSystemPrompt":            "eval claims system prompt",
		"eval.reverseQuestionsSystemPrompt":  "eval reverse questions system prompt",
		"eval.suggestionsSystemPrompt":       "eval suggestions system prompt",
		"eval.reverseQuestionCount":          "3",
		"eval.snippetLimit":                  "500",
		"sanitize.maxItems":                  "0",
		"sanitize.maxBytes":                  "32768",
		"skill.maxContentRunes":              "20000",
	}
}

// TestSpecs_DerivedFromSettings 校验派生的参数注册表与 Settings 声明一致：键集合、声明顺序、
// 分组首次出现顺序、类型映射，以及封闭取值参数的 Options / EnumType 均由字段声明派生。
func TestSpecs_DerivedFromSettings(t *testing.T) {
	if len(Specs) != len(fields) {
		t.Fatalf("Specs has %d entries, fields has %d", len(Specs), len(fields))
	}
	if Specs[0].Key != "agent.systemPrompt" {
		t.Errorf("Specs[0].Key = %q, want agent.systemPrompt", Specs[0].Key)
	}
	var groups []string
	for _, spec := range Specs {
		if spec.Key == "" || spec.Group == "" {
			t.Errorf("spec has an empty key or group: %+v", spec)
		}
		if _, ok := Lookup(spec.Key); !ok {
			t.Errorf("Lookup(%q) misses the derived key", spec.Key)
		}
		if len(groups) == 0 || groups[len(groups)-1] != spec.Group {
			groups = append(groups, spec.Group)
		}
	}
	want := []string{"agent", "retrieval", "session", "context", "memory", "chunking", "eval", "sanitize", "skill"}
	if strings.Join(groups, ",") != strings.Join(want, ",") {
		t.Errorf("group order = %v, want %v", groups, want)
	}
	kinds := map[string]ParamKind{
		"agent.systemPrompt":              ParamKindText,
		"agent.defaultSlot":               ParamKindString,
		"retrieval.maxTopK":               ParamKindInt,
		"retrieval.adaptiveTopK":          ParamKindBool,
		"retrieval.adaptiveScoreRatio":    ParamKindFloat,
		"retrieval.adaptiveMinClusterGap": ParamKindFloat,
		"retrieval.weightVector":          ParamKindFloat,
		"retrieval.fineRerank":            ParamKindBool,
		"agent.nextStepsEnabled":          ParamKindBool,
	}
	for key, want := range kinds {
		spec, ok := Lookup(key)
		if !ok {
			t.Errorf("Lookup(%q) ok = false, want true", key)
			continue
		}
		if spec.Kind != want {
			t.Errorf("Lookup(%q).Kind = %q, want %q", key, spec.Kind, want)
		}
	}
}

// TestSpecs_ValueSpaces 校验封闭取值参数的取值空间派生：清单与取值空间的唯一声明一致，
// 且 EnumType 指向已登记的枚举类。
func TestSpecs_ValueSpaces(t *testing.T) {
	cases := []struct {
		key      string
		enumType string
		options  []string
	}{
		{"agent.defaultSlot", "llmSlot", models.ChatSlotValues()},
		{"retrieval.paths", "retrievalPath", []string{
			string(RetrievalPathHybrid), string(RetrievalPathVector), string(RetrievalPathKeyword),
		}},
		{"retrieval.fusion", "fusionStrategy", retrieval.FusionStrategyValues()},
		{"chunking.mode", "chunkMode", llm.ChunkModeValues()},
		{"agent.auditFallback", "auditFallback", contract.AuditFallbackValues()},
	}
	for _, c := range cases {
		spec, ok := Lookup(c.key)
		if !ok {
			t.Errorf("Lookup(%q) ok = false, want true", c.key)
			continue
		}
		if spec.EnumType != c.enumType {
			t.Errorf("Lookup(%q).EnumType = %q, want %q", c.key, spec.EnumType, c.enumType)
		}
		if !slices.Equal(spec.Options, c.options) {
			t.Errorf("Lookup(%q).Options = %v, want %v", c.key, spec.Options, c.options)
		}
	}
}

// TestLookup 校验按键查询参数元信息：命中时返回完整元信息，未声明时返回 ok=false。
func TestLookup(t *testing.T) {
	spec, ok := Lookup("retrieval.maxTopK")
	if !ok {
		t.Fatal("Lookup(retrieval.maxTopK) ok = false, want true")
	}
	if spec.Group != "retrieval" || spec.Kind != ParamKindInt {
		t.Errorf("Lookup(retrieval.maxTopK) = %+v, want group=retrieval kind=int", spec)
	}
	if _, ok := Lookup("not.declared"); ok {
		t.Errorf("Lookup(not.declared) ok = true, want false")
	}
}

// TestDecodeSettings_Values 校验解码按字段类型收敛：整数、浮点、布尔、多行文本与封闭取值
// 均落到对应字段，封闭取值保留具名类型。
func TestDecodeSettings_Values(t *testing.T) {
	settings, err := DecodeSettings(validValues())
	if err != nil {
		t.Fatalf("DecodeSettings(valid values) error = %v, want nil", err)
	}
	if settings.Retrieval.MaxTopK != 10 {
		t.Errorf("Retrieval.MaxTopK = %d, want 10", settings.Retrieval.MaxTopK)
	}
	if !settings.Retrieval.AdaptiveTopK {
		t.Error("Retrieval.AdaptiveTopK = false, want true")
	}
	if settings.Retrieval.AdaptiveScoreRatio != 0.8 {
		t.Errorf("Retrieval.AdaptiveScoreRatio = %v, want 0.8", settings.Retrieval.AdaptiveScoreRatio)
	}
	if settings.Retrieval.AdaptiveMinClusterGap != 0.5 {
		t.Errorf("Retrieval.AdaptiveMinClusterGap = %v, want 0.5", settings.Retrieval.AdaptiveMinClusterGap)
	}
	if settings.Retrieval.WeightVector != 0.6 {
		t.Errorf("Retrieval.WeightVector = %v, want 0.6", settings.Retrieval.WeightVector)
	}
	if !settings.Agent.LlmTimeoutRetryEnabled {
		t.Error("Agent.LlmTimeoutRetryEnabled = false, want true")
	}
	if settings.Agent.DefaultSlot != models.Slot("standard") {
		t.Errorf("Agent.DefaultSlot = %q, want standard", settings.Agent.DefaultSlot)
	}
	if settings.Chunking.Mode != llm.ChunkModeStructural {
		t.Errorf("Chunking.Mode = %q, want structural", settings.Chunking.Mode)
	}
	if string(settings.Memory.SummarySystemPrompt) != "memory summary system prompt" {
		t.Errorf("Memory.SummarySystemPrompt = %q, want the decoded prompt", settings.Memory.SummarySystemPrompt)
	}
}

// TestDecodeSettings_Errors 校验解码与标签校验的错误：缺失 / 空串 / 类型不符 / 封闭取值外 /
// 单键范围 / 同组关系 / 跨分组关系 / 权重双零，错误文案一律带参数键。
func TestDecodeSettings_Errors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]string)
		want   string
	}{
		{
			name:   "missing key",
			mutate: func(values map[string]string) { delete(values, "retrieval.maxTopK") },
			want:   `parameter "retrieval.maxTopK" is missing`,
		},
		{
			name:   "empty value",
			mutate: func(values map[string]string) { values["agent.systemPrompt"] = "" },
			want:   `parameter "agent.systemPrompt" is missing`,
		},
		{
			name:   "invalid int",
			mutate: func(values map[string]string) { values["retrieval.maxTopK"] = "not-a-number" },
			want:   `parameter "retrieval.maxTopK" is not a valid int`,
		},
		{
			name:   "invalid bool",
			mutate: func(values map[string]string) { values["memory.enabled"] = "yes" },
			want:   `parameter "memory.enabled" is not a valid bool`,
		},
		{
			name:   "chunk mode out of the value space",
			mutate: func(values map[string]string) { values["chunking.mode"] = "fixed-size" },
			want:   `parameter "chunking.mode" is not one of`,
		},
		{
			name:   "fusion out of the value space",
			mutate: func(values map[string]string) { values["retrieval.fusion"] = "sum" },
			want:   `parameter "retrieval.fusion" is not one of`,
		},
		{
			name:   "default slot cannot be embedding",
			mutate: func(values map[string]string) { values["agent.defaultSlot"] = "embedding" },
			want:   `parameter "agent.defaultSlot" is not one of`,
		},
		{
			name:   "chunk size must be positive",
			mutate: func(values map[string]string) { values["chunking.sizeTokens"] = "0" },
			want:   `parameter "chunking.sizeTokens" violates "gt=0"`,
		},
		{
			name:   "overlap must be less than the chunk size",
			mutate: func(values map[string]string) { values["chunking.overlapTokens"] = "512" },
			want:   `parameter "chunking.overlapTokens" violates "ltfield=SizeTokens"`,
		},
		{
			name:   "minimum size must not exceed the chunk size",
			mutate: func(values map[string]string) { values["chunking.minSizeTokens"] = "1024" },
			want:   `parameter "chunking.minSizeTokens" violates "ltefield=SizeTokens"`,
		},
		{
			name:   "semantic window must exceed the chunk size",
			mutate: func(values map[string]string) { values["chunking.semanticWindowTokens"] = "512" },
			want:   `parameter "chunking.semanticWindowTokens" violates "gtfield=SizeTokens"`,
		},
		{
			name:   "negative fusion weight",
			mutate: func(values map[string]string) { values["retrieval.weightVector"] = "-0.1" },
			want:   `parameter "retrieval.weightVector" violates "gte=0"`,
		},
		{
			name:   "retrieval topK must be positive",
			mutate: func(values map[string]string) { values["retrieval.maxTopK"] = "0" },
			want:   `parameter "retrieval.maxTopK" violates "gt=0"`,
		},
		{
			name: "both fusion weights zero",
			mutate: func(values map[string]string) {
				values["retrieval.weightVector"] = "0"
				values["retrieval.weightKeyword"] = "0"
			},
			want: "retrieval.weightVector and retrieval.weightKeyword must not both be zero",
		},
		{
			name:   "tool result trim budget must be positive",
			mutate: func(values map[string]string) { values["context.toolResultTrimBytes"] = "0" },
			want:   `parameter "context.toolResultTrimBytes" violates "gt=0"`,
		},
	}
	for _, c := range cases {
		values := validValues()
		c.mutate(values)
		_, err := DecodeSettings(values)
		if err == nil {
			t.Errorf("%s: DecodeSettings() error = nil, want containing %q", c.name, c.want)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: DecodeSettings() error = %q, want containing %q", c.name, err, c.want)
		}
	}
}

// TestParams_Get 校验读取器按结构体返回生效值，且 nil 接收者返回零值（未装配参数的降级场景）。
func TestParams_Get(t *testing.T) {
	settings, err := DecodeSettings(validValues())
	if err != nil {
		t.Fatalf("DecodeSettings(valid values) error = %v, want nil", err)
	}
	params := NewParams(settings)
	if got := params.Get().Retrieval.MaxTopK; got != 10 {
		t.Errorf("Get().Retrieval.MaxTopK = %d, want 10", got)
	}
	var nilParams *Params
	if got := nilParams.Get().Retrieval.MaxTopK; got != 0 {
		t.Errorf("nil Get().Retrieval.MaxTopK = %d, want 0", got)
	}
}
