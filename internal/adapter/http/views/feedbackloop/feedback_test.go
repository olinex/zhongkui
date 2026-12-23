package feedbackloop

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creasty/defaults"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestFeedbackCreateInValidation 校验反馈入参的形状规则在视图边界一次表达：
// 域 / 判定 / 来源 / 相关主体模型取值来自枚举类，长度上限对齐列宽，两组主体标识必填。
// 来源与相关主体模型的缺省由 In 结构体的 default 标签给出（与处理器一致先经 defaults.Set），
// 枚举字段不接受显式空串。目标主体模型由识别域推导，不在入参中提交。
func TestFeedbackCreateInValidation(t *testing.T) {
	valid := FeedbackCreateIn{
		Domain:       models.IdentificationDomainTag,
		Verdict:      models.IdentificationVerdictWrong,
		RelatedModel: models.IdentificationRelatedModelKeyHttpTransport,
		RelatedID:    "transport-1",
		TargetID:     "42",
	}
	if err := defaults.Set(&valid); err != nil {
		t.Fatalf("填充缺省值失败：%v", err)
	}
	if err := validator.Check(&valid); err != nil {
		t.Fatalf("合法反馈不应报错：%v", err)
	}
	if valid.Source != models.IdentificationFeedbackSourceManual || valid.RelatedModel != models.IdentificationRelatedModelKeyHttpTransport {
		t.Errorf("缺省值与显式值填充错误：%+v", valid)
	}

	invalid := []struct {
		name string
		in   FeedbackCreateIn
	}{
		{name: "缺少识别域", in: FeedbackCreateIn{Verdict: models.IdentificationVerdictCorrect}},
		{name: "非法识别域", in: FeedbackCreateIn{Domain: "flow", Verdict: models.IdentificationVerdictCorrect}},
		{name: "缺少判定", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag}},
		{name: "非法判定", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: "unknown"}},
		{name: "非法来源", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, Source: "robot"}},
		{name: "租户超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, Tenant: strings.Repeat("t", 33)}},
		{name: "缺少相关主体标识", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, TargetID: "42"}},
		{name: "缺少目标主体标识", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedID: "transport-1"}},
		{name: "非法相关主体模型", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedModel: "unknown.Model", RelatedID: "transport-1", TargetID: "42"}},
		{name: "相关主体模型超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedModel: models.IdentificationRelatedModelKey(strings.Repeat("m", 129)), RelatedID: "transport-1", TargetID: "42"}},
		{name: "相关主体标识超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedID: strings.Repeat("i", 65), TargetID: "42"}},
		{name: "目标主体标识超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedID: "transport-1", TargetID: strings.Repeat("i", 65)}},
		{name: "相关主体引用超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedID: "transport-1", TargetID: "42", RelatedRef: strings.Repeat("r", 257)}},
		{name: "目标主体引用超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedID: "transport-1", TargetID: "42", TargetRef: strings.Repeat("r", 257)}},
		{name: "原因超长", in: FeedbackCreateIn{Domain: models.IdentificationDomainTag, Verdict: models.IdentificationVerdictCorrect, RelatedID: "transport-1", TargetID: "42", Reason: strings.Repeat("x", 513)}},
	}
	for _, c := range invalid {
		// 缺省值先行填充，确保每个用例只因自身缺陷被拒绝，而不是因来源等可选字段为空。
		if err := defaults.Set(&c.in); err != nil {
			t.Fatalf("%s 填充缺省值失败：%v", c.name, err)
		}
		if err := validator.Check(&c.in); err == nil {
			t.Errorf("%s 应被拒绝", c.name)
		}
	}
}

// TestIdentificationTargetModelOf 校验目标主体模型按识别域唯一推导：
// 标签域为标签规则、风险域为标签事件规则、API 域为元信息，未知域为 none。
func TestIdentificationTargetModelOf(t *testing.T) {
	cases := map[models.IdentificationDomain]models.IdentificationTargetModelKey{
		models.IdentificationDomainTag:  models.IdentificationTargetModelKeyTagRule,
		models.IdentificationDomainRisk: models.IdentificationTargetModelKeyTagEventRule,
		models.IdentificationDomainAPI:  models.IdentificationTargetModelKeyHttpApiMeta,
		"":                              models.IdentificationTargetModelKeyNone,
	}
	for domain, want := range cases {
		if got := identificationTargetModelOf(domain); got != want {
			t.Errorf("域 %q 的目标主体模型为 %q，期望 %q", domain, got, want)
		}
	}
}

// TestNewIdentificationFeedback 校验入参到反馈记录的映射：空来源按人工复核落库、
// 相关主体原样写入、目标主体模型按域推导、上下文编码为 JSONB，规则维度不由本层派生。
func TestNewIdentificationFeedback(t *testing.T) {
	in := FeedbackCreateIn{
		Domain:       models.IdentificationDomainAPI,
		Verdict:      models.IdentificationVerdictWrong,
		RelatedModel: models.IdentificationRelatedModelKeyHttpTransport,
		RelatedID:    "related-1",
		RelatedRef:   "related-ref",
		TargetID:     "target-1",
		TargetRef:    "target-ref",
		Context:      map[string]any{"protocol": "http1"},
	}
	// 来源与相关主体模型的缺省由 In 结构体的 default 标签给出，处理器在绑定前统一填充。
	if err := defaults.Set(&in); err != nil {
		t.Fatalf("填充缺省值失败：%v", err)
	}
	unionID := serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-00000000000a")
	record, err := newIdentificationFeedback(in, "tenant-a", unionID)
	if err != nil {
		t.Fatalf("映射反馈记录失败：%v", err)
	}
	if record.TenantName != "tenant-a" || record.OperatorUnionID.String() != unionID.String() {
		t.Errorf("租户或操作人映射错误：%+v", record)
	}
	if record.Source != models.IdentificationFeedbackSourceManual {
		t.Errorf("缺省来源应为人工复核，实际 %q", record.Source)
	}
	if string(record.RelatedModel) != string(models.IdentificationRelatedModelKeyHttpTransport) ||
		record.RelatedID != "related-1" || record.RelatedRef != "related-ref" {
		t.Errorf("相关主体映射错误：%+v", record)
	}
	if string(record.TargetModel) != string(models.IdentificationTargetModelKeyHttpApiMeta) ||
		record.TargetID != "target-1" || record.TargetRef != "target-ref" {
		t.Errorf("目标主体映射错误（API 域应为元信息模型）：%+v", record)
	}
	if !strings.Contains(string(record.Context), `"protocol":"http1"`) {
		t.Errorf("上下文映射缺少 protocol 字段：%s", string(record.Context))
	}
}

// TestResolveTagEventRelatedModel 校验风险域相关主体模型取标签事件记录本身的模型类型键：
// 记录存在且归属租户时返回记录模型键；标识非法、记录不存在或跨租户时返回空串。
func TestResolveTagEventRelatedModel(t *testing.T) {
	coreDB := testdb.Core(t)
	rule := &tag.TagEventRule{TenantName: base.DefaultTenant, Name: "feedback-related-model", Enabled: true}
	if err := coreDB.Create(rule).Error; err != nil {
		t.Fatalf("创建标签事件规则失败：%v", err)
	}
	record := &tag.TagEventRecord{
		TenantName: base.DefaultTenant,
		RuleID:     rule.ID,
		RuleName:   rule.Name,
		Status:     models.EventStatusPending,
		DetectedAt: time.Now().UTC(),
	}
	if err := coreDB.Create(record).Error; err != nil {
		t.Fatalf("创建标签事件记录失败：%v", err)
	}
	relatedID := strconv.FormatUint(uint64(record.ID), 10)

	got, err := resolveTagEventRelatedModel(coreDB, base.DefaultTenant, relatedID)
	if err != nil {
		t.Fatalf("解析相关主体模型失败：%v", err)
	}
	want := models.IdentificationRelatedModelKeyTagEventRecord
	if got != want {
		t.Fatalf("相关主体模型为 %q，期望标签事件记录模型键 %q", got, want)
	}

	cases := map[string]struct{ tenant, relatedID string }{
		"标识非数字": {tenant: base.DefaultTenant, relatedID: "event-1"},
		"标识为零":  {tenant: base.DefaultTenant, relatedID: "0"},
		"记录不存在": {tenant: base.DefaultTenant, relatedID: "99999999"},
		"跨租户":   {tenant: "feedback-other-tenant", relatedID: relatedID},
	}
	for name, c := range cases {
		got, err := resolveTagEventRelatedModel(coreDB, c.tenant, c.relatedID)
		if err != nil {
			t.Fatalf("%s：解析失败：%v", name, err)
		}
		if got != models.IdentificationRelatedModelKeyNone {
			t.Fatalf("%s：相关主体模型应回退为 none，实际 %q", name, got)
		}
	}
}

// TestFeedbackCreateInDefaults 校验来源缺省为人工复核（由 default 标签在绑定前填充）。
func TestFeedbackCreateInDefaults(t *testing.T) {
	var in FeedbackCreateIn
	if err := defaults.Set(&in); err != nil {
		t.Fatalf("填充默认值失败：%v", err)
	}
	if in.Source != models.IdentificationFeedbackSourceManual {
		t.Errorf("来源缺省值为 %q，期望 %q", in.Source, models.IdentificationFeedbackSourceManual)
	}

	explicit := FeedbackCreateIn{Source: models.IdentificationFeedbackSourceAuto}
	if err := defaults.Set(&explicit); err != nil {
		t.Fatalf("填充默认值失败：%v", err)
	}
	if explicit.Source != models.IdentificationFeedbackSourceAuto {
		t.Errorf("显式来源被改写为 %q", explicit.Source)
	}
}

// TestMarshalFeedbackContext 校验域内上下文的编码：空值落为空对象、正常值保留字段、
// 超限对象被拒绝。
func TestMarshalFeedbackContext(t *testing.T) {
	empty, err := marshalFeedbackContext(nil)
	if err != nil {
		t.Fatalf("空上下文不应报错：%v", err)
	}
	if string(empty) != "{}" {
		t.Errorf("空上下文应落为 {}，实际 %s", string(empty))
	}

	raw, err := marshalFeedbackContext(map[string]any{"protocol": "http1"})
	if err != nil {
		t.Fatalf("合法上下文不应报错：%v", err)
	}
	if !strings.Contains(string(raw), `"protocol":"http1"`) {
		t.Errorf("上下文缺少 protocol 字段：%s", string(raw))
	}

	oversize := map[string]any{"x": strings.Repeat("a", feedbackContextMaxBytes)}
	if _, err := marshalFeedbackContext(oversize); err == nil {
		t.Error("超限上下文应被拒绝")
	}
}
