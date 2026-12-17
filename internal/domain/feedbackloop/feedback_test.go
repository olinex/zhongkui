package feedbackloop

import (
	"testing"

	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TestFeedbackDedupKey 校验去重键按唯一索引列拼接，且区分租户与操作人。
func TestFeedbackDedupKey(t *testing.T) {
	base := &core.IdentificationFeedback{
		TenantName:      "tenant-a",
		Domain:          "tag",
		RelatedID:       "r1",
		TargetID:        "1",
		OperatorUnionID: serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000001"),
	}
	if got, want := feedbackDedupKey(base), "tenant-a|tag|r1|1|00000000-0000-0000-0000-000000000001"; got != want {
		t.Errorf("去重键为 %q，期望 %q", got, want)
	}
	other := *base
	other.OperatorUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000002")
	if feedbackDedupKey(base) == feedbackDedupKey(&other) {
		t.Error("不同操作人的去重键不应相同")
	}
	other = *base
	other.TenantName = "tenant-b"
	if feedbackDedupKey(base) == feedbackDedupKey(&other) {
		t.Error("不同租户的去重键不应相同")
	}
	other = *base
	other.RelatedID = "r2"
	if feedbackDedupKey(base) == feedbackDedupKey(&other) {
		t.Error("不同相关主体的去重键不应相同")
	}
	other = *base
	other.TargetID = "2"
	if feedbackDedupKey(base) == feedbackDedupKey(&other) {
		t.Error("不同目标主体的去重键不应相同")
	}
}

// TestFeedbackRuleID 校验规则维度由「识别域 + 目标主体标识」按需派生：
// tag / risk 域的目标主体标识即规则 ID，API 域与非正整数标识一律无规则归属（空串）。
func TestFeedbackRuleID(t *testing.T) {
	cases := []struct {
		name   string
		domain models.IdentificationDomain
		target string
		want   string
	}{
		{name: "标签域目标为规则", domain: models.IdentificationDomainTag, target: "42", want: "42"},
		{name: "风险域目标为规则", domain: models.IdentificationDomainRisk, target: "7", want: "7"},
		{name: "API 域无规则", domain: models.IdentificationDomainAPI, target: "42", want: ""},
		{name: "目标标识非数字", domain: models.IdentificationDomainTag, target: "rule-a", want: ""},
		{name: "目标标识为空", domain: models.IdentificationDomainRisk, target: "", want: ""},
	}
	for _, c := range cases {
		if got := feedbackRuleID(c.domain, c.target); got != c.want {
			t.Errorf("%s：规则维度为 %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestFeedbackContextProtocol 校验协议维度只取 JSON 对象中的合法协议值：
// 缺失字段、非法 JSON、非字符串取值与未登记的协议一律返回空串，不影响反馈落库。
func TestFeedbackContextProtocol(t *testing.T) {
	cases := []struct {
		name string
		raw  datatypes.JSON
		want models.Protocol
	}{
		{name: "空上下文", raw: nil, want: ""},
		{name: "稳定空对象", raw: datatypes.JSON([]byte("{}")), want: ""},
		{name: "字符串协议", raw: datatypes.JSON([]byte(`{"protocol":"http1"}`)), want: models.ProtocolHTTP1},
		{name: "未登记协议", raw: datatypes.JSON([]byte(`{"protocol":"tcp"}`)), want: ""},
		{name: "非字符串协议", raw: datatypes.JSON([]byte(`{"protocol":1}`)), want: ""},
		{name: "非法 JSON", raw: datatypes.JSON([]byte(`{`)), want: ""},
	}
	for _, c := range cases {
		if got := feedbackContextProtocol(c.raw); got != c.want {
			t.Errorf("%s：协议提取为 %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestFeedbackUniqueColumnsMatchMigration 守卫 upsert 冲突目标与唯一索引列的一致性。
func TestFeedbackUniqueColumnsMatchMigration(t *testing.T) {
	want := []string{"tenant_name", "domain", "related_id", "target_id", "operator_union_id"}
	if len(feedbackUniqueColumns) != len(want) {
		t.Fatalf("冲突目标列数为 %d，期望 %d", len(feedbackUniqueColumns), len(want))
	}
	for i, name := range want {
		if feedbackUniqueColumns[i] != name {
			t.Errorf("冲突目标第 %d 列为 %q，期望 %q", i, feedbackUniqueColumns[i], name)
		}
	}
}
