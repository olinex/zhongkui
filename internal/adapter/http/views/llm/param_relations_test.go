package llm

import (
	// 标准库
	"strings"
	"testing"

	// 第三方
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	aimodel "zhongkuisec.com/zhongkui/internal/models/ai"
)

// newParamRelationTestDB 构造参数写入校验用的 sqlite 内存库并迁移 agent_params 表。
func newParamRelationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open(sqlite) error = %v", err)
	}
	if err := db.AutoMigrate(&aimodel.AgentParam{}); err != nil {
		t.Fatalf("AutoMigrate error = %v", err)
	}
	return db
}

// relationTestValues 是跨键校验涉及的参数取值与需为正数的单键取值，其余参数由
// defaultLiteralOf 按类型给出合法值。
func relationTestValues() map[string]string {
	return map[string]string{
		"retrieval.maxTopK":                 "10",
		"retrieval.adaptiveTopK":            "true",
		"retrieval.adaptiveScoreRatio":      "0.8",
		"retrieval.adaptiveMinClusterGap":   "0.5",
		"retrieval.weightVector":            "0.6",
		"retrieval.weightKeyword":           "0.4",
		"retrieval.keywordWindow":           "4",
		"retrieval.queryRewriteEnabled":     "false",
		"retrieval.queryRewriteVariants":    "2",
		"retrieval.queryRewriteTemperature": "0",
		"retrieval.queryRewriteTimeoutMs":   "1500",
		"context.budgetRatio":               "0.8",
		"context.outputReserveTokens":       "2048",
		"context.toolResultReserveTokens":   "20480",
		"context.toolResultTrimBytes":       "32768",
		"context.retainToolRounds":          "2",
		"chunking.sizeTokens":               "512",
		"chunking.overlapTokens":            "64",
		"chunking.minSizeTokens":            "256",
		"chunking.semanticWindowTokens":     "2048",
		"skill.maxContentRunes":             "20000",
	}
}

// seedParamRows 写入全部注册参数（与启动期强校验后的库内状态一致：当前值与出厂值相同），
// 使写入前校验面对与生产一致的完整参数集。
func seedParamRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	values := relationTestValues()
	rows := make([]aimodel.AgentParam, 0, len(config.Specs))
	for _, spec := range config.Specs {
		value, ok := values[spec.Key]
		if !ok {
			value = defaultLiteralOf(spec)
		}
		rows = append(rows, aimodel.AgentParam{Key: spec.Key, Value: value, DefaultValue: value})
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed agent_params error = %v", err)
	}
}

// defaultLiteralOf 按参数类型给出一个合法的库内字面量：文本类给占位正文，封闭取值取清单
// 首项，数值与布尔给零值（跨键关系涉及的键由 relationTestValues 显式覆盖）。
func defaultLiteralOf(spec config.ParamSpec) string {
	switch spec.Kind {
	case config.ParamKindText:
		return "test prompt"
	case config.ParamKindString:
		if len(spec.Options) > 0 {
			return spec.Options[0]
		}
		return "value"
	case config.ParamKindFloat:
		return "1"
	default:
		return "0"
	}
}

// TestValidateParamRelations 校验写入前的关系检查：非法组合被拒绝，恢复出厂值与合法更新通过。
func TestValidateParamRelations(t *testing.T) {
	cases := []struct {
		name    string
		updates []paramUpdate
		want    string
	}{
		{
			name:    "valid update",
			updates: []paramUpdate{{key: "retrieval.weightVector", value: "0.7"}},
		},
		{
			name: "reset falls back to default",
			updates: []paramUpdate{
				{key: "retrieval.weightKeyword", value: "0"},
				{key: "retrieval.weightVector", value: ""},
			},
		},
		{
			name: "both weights zero",
			updates: []paramUpdate{
				{key: "retrieval.weightVector", value: "0"},
				{key: "retrieval.weightKeyword", value: "0"},
			},
			want: "must not both be zero",
		},
		{
			name:    "negative weight",
			updates: []paramUpdate{{key: "retrieval.weightVector", value: "-0.5"}},
			want:    `parameter "retrieval.weightVector" violates "gte=0"`,
		},
		{
			name:    "tool result trim budget must be positive",
			updates: []paramUpdate{{key: "context.toolResultTrimBytes", value: "0"}},
			want:    `parameter "context.toolResultTrimBytes" violates "gt=0"`,
		},
		{
			name:    "chunk overlap not below the chunk size",
			updates: []paramUpdate{{key: "chunking.overlapTokens", value: "512"}},
			want:    `parameter "chunking.overlapTokens" violates "ltfield=SizeTokens"`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := newParamRelationTestDB(t)
			seedParamRows(t, db)
			err := validateParamRelations(db, c.updates)
			if c.want == "" {
				if err != nil {
					t.Fatalf("validateParamRelations() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("validateParamRelations() error = %v, want containing %q", err, c.want)
			}
		})
	}
}

// TestValidateParamRelations_MissingRow 校验重置一个尚未种子化的键时返回与启动期一致的错误。
func TestValidateParamRelations_MissingRow(t *testing.T) {
	db := newParamRelationTestDB(t)
	err := validateParamRelations(db, []paramUpdate{{key: "retrieval.weightVector", value: ""}})
	if err == nil || !strings.Contains(err.Error(), "has no seeded row") {
		t.Fatalf("validateParamRelations() error = %v, want a missing-row error", err)
	}
}
