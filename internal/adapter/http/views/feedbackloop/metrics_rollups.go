package feedbackloop

import (
	// 标准库
	"encoding/json"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// MetricRollupOut 定义指标快照列表中的一行：字段与 core.IdentificationMetricRollup 的 JSON 标签
// 保持一致，并补充按请求语言本地化的指标展示名与定义。
type MetricRollupOut struct {
	utils.BaseTotalOut
	// ID 快照主键
	ID uint `json:"id"`
	// TenantName 快照归属租户，空串表示平台级
	TenantName string `json:"tenantName"`
	// Domain 识别域（tag / risk / api）
	Domain models.IdentificationDomain `json:"domain"`
	// Layer 指标分层（base / trend / qualitative）
	Layer string `json:"layer"`
	// MetricKey 指标键，取值来自识别指标注册表
	MetricKey string `json:"metricKey"`
	// Title 指标展示名，按请求语言本地化
	Title string `json:"title"`
	// Definition 指标定义（分子分母与口径），按请求语言本地化
	Definition string `json:"definition"`
	// WindowStart 聚合窗口起点（含）
	WindowStart time.Time `json:"windowStart"`
	// WindowEnd 聚合窗口终点（不含）
	WindowEnd time.Time `json:"windowEnd"`
	// Value 指标主值，NULL 表示该窗口无数据
	Value *float64 `json:"value"`
	// P10 分位口径 P10，非分位指标为 NULL
	P10 *float64 `json:"p10"`
	// P50 分位口径 P50（中位），非分位指标为 NULL
	P50 *float64 `json:"p50"`
	// P90 分位口径 P90，非分位指标为 NULL
	P90 *float64 `json:"p90"`
	// Numerator 比率型指标的分子
	Numerator *float64 `json:"numerator"`
	// Denominator 比率型指标的分母
	Denominator *float64 `json:"denominator"`
	// SampleSize 参与本次聚合的样本量
	SampleSize int64 `json:"sampleSize"`
	// StrataCount 参与聚合的分层数
	StrataCount int `json:"strataCount"`
	// Status 快照状态（ok / insufficient_data / unavailable）
	Status string `json:"status"`
	// DeltaRatio 相邻窗口变化率
	DeltaRatio *float64 `json:"deltaRatio"`
	// RollingMean7d 最近 7 天滚动均值
	RollingMean7d *float64 `json:"rollingMean7d"`
	// Slope7d 最近 7 天按天最小二乘斜率
	Slope7d *float64 `json:"slope7d"`
	// Zscore28d 相对 28 日基线的 z 分数
	Zscore28d *float64 `json:"zscore28d"`
	// Detail 指标附加信息（Wilson 区间、按原因的跳过计数等），无附加信息为空对象
	Detail map[string]any `json:"detail"`
	// GeneratedAt 快照生成时间
	GeneratedAt time.Time `json:"generatedAt"`
}

// metricRollupListRow 是指标快照列表的单行扫描容器：模型行 + total 窗口列，
// 使 COUNT(*) OVER() 统计的总数与当前页行数据在同一查询中返回。
// Detail 为 JSONB 原始字节，需经 newMetricRollupOut 解码为视图层对象，故不能直接扫描进 MetricRollupOut。
type metricRollupListRow struct {
	core.IdentificationMetricRollup
	Total uint `gorm:"column:total"`
}

// newMetricRollupOut 把快照模型映射为视图出参：展示名与定义按请求语言从指标注册表取文案，
// detail 由持久化的 JSONB 解码为对象，解码失败退化为空对象。
func newMetricRollupOut(record *core.IdentificationMetricRollup, lang *base.Language) MetricRollupOut {
	return MetricRollupOut{
		ID:            record.ID,
		TenantName:    record.TenantName,
		Domain:        record.Domain,
		Layer:         string(record.Layer),
		MetricKey:     string(record.MetricKey),
		Title:         translate.L(lang, metrics.TitleKey(string(record.MetricKey)), nil),
		Definition:    translate.L(lang, metrics.DefinitionKey(string(record.MetricKey)), nil),
		WindowStart:   record.WindowStart,
		WindowEnd:     record.WindowEnd,
		Value:         record.Value,
		P10:           record.P10,
		P50:           record.P50,
		P90:           record.P90,
		Numerator:     record.Numerator,
		Denominator:   record.Denominator,
		SampleSize:    record.SampleSize,
		StrataCount:   record.StrataCount,
		Status:        string(record.Status),
		DeltaRatio:    record.DeltaRatio,
		RollingMean7d: record.RollingMean7d,
		Slope7d:       record.Slope7d,
		Zscore28d:     record.Zscore28d,
		Detail:        decodeRollupDetail(record.Detail),
		GeneratedAt:   record.GeneratedAt,
	}
}

// decodeRollupDetail 把持久化的 JSONB 附加信息解码为视图层对象；空值或非法 JSON 返回空对象。
func decodeRollupDetail(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var detail map[string]any
	if err := json.Unmarshal(raw, &detail); err != nil || detail == nil {
		return map[string]any{}
	}
	return detail
}

// MetricRollupListGet 处理 L2 / L3 指标快照列表查询：过滤 / 排序 / 分页 / 字段投影统一经
// search 组件（search.toml 生成的 MetricRollupListGetSearchIn）完成。
// 普通租户只返回自身租户与平台级的快照；系统租户不传 filterBy.tenant 时跨租户总览，
// 传了则精确匹配。窗口区间过滤经 filterBy.windowStart / filterBy.windowEnd 的区间动作表达。
func MetricRollupListGet(c *gin.Context, deps views.Deps) {
	// 初始化搜索输入参数：分页等默认值由 Pagination 的 default 标签统一设置
	var in views.MetricRollupListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证 JSON 请求体（filterBy.domain / layer / metricKey 由枚举类限定取值）
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 租户是唯一数据隔离依据：只取自 X-Tenant 中间件，filterBy.tenant 无法放宽该约束
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 安全条件固定在 builder 上：普通租户可见自身与平台级快照（risk 域的检测与指标是平台级，
	// 若只按本租户精确过滤会导致 risk 看板永远为空），系统租户可跨租户总览
	db := deps.Core.Database(c).Model(&core.IdentificationMetricRollup{})
	if tenant != base.SystemTenant {
		db = db.Where("(tenant_name = ? OR tenant_name = '')", tenant)
	}

	// 单查询同时返回当前页数据与总数（SELECT 恒含 COUNT(*) OVER() AS total）
	var rows []metricRollupListRow
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 总数由首行的 total 窗口列提供（空页为 0）
	var total uint
	if len(rows) > 0 {
		total = rows[0].Total
	}

	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）；
	// 展示名与定义由 newMetricRollupOut 按指标注册表与请求语言回填
	lang := middlewares.GetLanguage(c)
	projected := utils.ProjectSearchItems(rows, &in, func(row *metricRollupListRow) any {
		return newMetricRollupOut(&row.IdentificationMetricRollup, lang)
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}
