package feedbackloop

import (
	// 标准库
	"io"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// MetricCatalogIn 定义指标目录查询入参：可按识别域过滤。
type MetricCatalogIn struct {
	// Domain 识别域（tag / risk / api），可选；为空时返回三个域的全部指标，
	// 取值来自枚举类 identificationDomain
	Domain models.IdentificationDomain `json:"domain" binding:"omitempty,enum=identificationDomain"`
}

// MetricCatalogItemOut 定义指标目录中的一条指标口径，字段与 domain/metrics.MetricSpec 一一对应，
// 并补充按请求语言本地化后的展示名与定义。
type MetricCatalogItemOut struct {
	// Key 指标键，取值来自枚举类 identificationMetricKey
	Key models.IdentificationMetricKey `json:"key"`
	// Layer 指标分层（base / trend / qualitative），取值来自 metrics.Layer
	Layer metrics.Layer `json:"layer"`
	// Domains 适用识别域，取值来自枚举类 identificationDomain；空表示三个域通用
	Domains []models.IdentificationDomain `json:"domains"`
	// Unit 单位取值，取值来自枚举类 metricUnit（如 count / s / ms / ratio）
	Unit base.Unit `json:"unit"`
	// UnitLabel 单位展示文案，按请求语言经 enum.metricUnit.<value> 翻译
	UnitLabel string `json:"unitLabel"`
	// Stat 统计方式，取值来自 metrics.Stat（counter / gauge / ratio / quantile / score / index）
	Stat metrics.Stat `json:"stat"`
	// Title 指标展示名，按请求语言本地化
	Title string `json:"title"`
	// Definition 指标定义：说明分子分母与口径，按请求语言本地化
	Definition string `json:"definition"`
	// Formula 语言无关的符号公式
	Formula string `json:"formula"`
	// ThresholdSource 判定阈值来源，取值来自 metrics.ThresholdSource
	ThresholdSource metrics.ThresholdSource `json:"thresholdSource"`
	// Resolution 直方图分桶边界，仅 L1 分布指标非空
	Resolution string `json:"resolution"`
	// SampleRequirement 样本量门槛，低于门槛时指标只展示不解读
	SampleRequirement int `json:"sampleRequirement"`
	// Comparable 是否可在三个识别域之间横向比较
	Comparable bool `json:"comparable"`
	// Nullable 取值是否允许缺失
	Nullable bool `json:"nullable"`
}

// FormulaVariableOut 定义符号公式中的一个变量或函数记号及其本地化说明。
type FormulaVariableOut struct {
	// Symbol 公式中出现的记号（变量或函数名）
	Symbol string `json:"symbol"`
	// Label 记号含义，按请求语言本地化
	Label string `json:"label"`
}

// MetricCatalogOut 定义指标目录集合。
type MetricCatalogOut struct {
	// Items 指标条目，按 L1 → L2 → L3 排列
	Items []MetricCatalogItemOut `json:"items"`
	// FormulaVariables 符号公式字典：公式中每个记号的本地化说明
	FormulaVariables []FormulaVariableOut `json:"formulaVariables"`
}

// MetricCatalogGet 返回识别指标目录：按识别域过滤注册表条目，并把展示名与定义
// 按请求语言本地化。注册表是唯一口径来源，本接口不额外增删条目。
func MetricCatalogGet(c *gin.Context, _ views.Deps) {
	// 请求体可选：不传域时返回全部指标；格式非法或枚举越界仍按 400 返回
	var in MetricCatalogIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil && !errors.Is(err, io.EOF) {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	lang := middlewares.GetLanguage(c)
	specs := metrics.SpecsByDomain(in.Domain)
	items := make([]MetricCatalogItemOut, 0, len(specs))
	for _, spec := range specs {
		items = append(items, MetricCatalogItemOut{
			Key:               models.IdentificationMetricKey(spec.Key),
			Layer:             spec.Layer,
			Domains:           append([]models.IdentificationDomain(nil), spec.Domains...),
			Unit:              spec.Unit,
			UnitLabel:         translate.EnumLabel(lang, "metricUnit", string(spec.Unit)),
			Stat:              spec.Stat,
			Title:             translate.L(lang, metrics.TitleKey(string(spec.Key)), nil),
			Definition:        translate.L(lang, metrics.DefinitionKey(string(spec.Key)), nil),
			Formula:           spec.Formula,
			ThresholdSource:   spec.ThresholdSource,
			Resolution:        spec.Resolution,
			SampleRequirement: spec.SampleRequirement,
			Comparable:        spec.Comparable,
			Nullable:          spec.Nullable,
		})
	}
	response.SimpleOK.AbortWithGinW(c, MetricCatalogOut{
		Items:            items,
		FormulaVariables: formulaVariableOuts(metrics.FormulaVariables(), lang),
	})
}

// formulaVariableOuts 把符号公式字典转换为按请求语言本地化的出参。
func formulaVariableOuts(variables []metrics.FormulaVariable, lang *base.Language) []FormulaVariableOut {
	out := make([]FormulaVariableOut, 0, len(variables))
	for _, variable := range variables {
		out = append(out, FormulaVariableOut{
			Symbol: variable.Symbol,
			Label:  translate.L(lang, variable.LabelKey, nil),
		})
	}
	return out
}
