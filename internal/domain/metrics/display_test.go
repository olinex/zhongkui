package metrics

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// TestMetricDisplayName 校验指标展示名：已登记指标按语言取文案，未登记指标回退原始指标名。
func TestMetricDisplayName(t *testing.T) {
	if got := MetricDisplayName(&base.LangSimplifiedChinese, MetricFeedback); got != "识别反馈量" {
		t.Errorf("MetricDisplayName(zh-Hans, %q) = %q，期望 %q", MetricFeedback, got, "识别反馈量")
	}
	if got := MetricDisplayName(&base.LangEnglish, "db.client.connections.hits"); got != "Redis Connection Pool Hits" {
		t.Errorf("MetricDisplayName(en, db.client.connections.hits) = %q，期望 %q", got, "Redis Connection Pool Hits")
	}
	if got := MetricDisplayName(&base.LangEnglish, "unknown.metric"); got != "unknown.metric" {
		t.Errorf("MetricDisplayName 未登记指标回退 = %q，期望原始指标名", got)
	}
}

// TestMetricTypeDisplayName 校验指标类型展示名与未登记类型回退。
func TestMetricTypeDisplayName(t *testing.T) {
	if got := MetricTypeDisplayName(&base.LangSimplifiedChinese, "histogram"); got != "直方图" {
		t.Errorf("MetricTypeDisplayName(zh-Hans, histogram) = %q，期望 %q", got, "直方图")
	}
	if got := MetricTypeDisplayName(&base.LangEnglish, "counter"); got != "Counter" {
		t.Errorf("MetricTypeDisplayName(en, counter) = %q，期望 %q", got, "Counter")
	}
	if got := MetricTypeDisplayName(&base.LangEnglish, "summary"); got != "summary" {
		t.Errorf("MetricTypeDisplayName 未登记类型回退 = %q，期望原始类型名", got)
	}
}
