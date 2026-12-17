package metrics

import (
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// MetricDisplayName 返回指标名的本地化展示名：取 metric.<指标名> 文案。
// 未登记文案（第三方 instrumentation 或新增埋点）时回退原始指标名，保证界面始终有可读文本。
func MetricDisplayName(lang *base.Language, name string) string {
	key := "metric." + name
	if localized := translate.L(lang, key, nil); localized != key {
		return localized
	}
	return name
}

// MetricTypeDisplayName 返回指标类型（counter / gauge / histogram）的本地化展示名：
// 取 metricType.<类型> 文案；未登记文案时回退原始类型名。
func MetricTypeDisplayName(lang *base.Language, metricType string) string {
	key := "metricType." + metricType
	if localized := translate.L(lang, key, nil); localized != key {
		return localized
	}
	return metricType
}
