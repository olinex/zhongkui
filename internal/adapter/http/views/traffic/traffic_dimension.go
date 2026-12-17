package traffic

import (
	// 标准库
	"fmt"
	"sort"
	"strings"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// dimensionSummaryRetentionDays 通用维度汇总表 dimension_summings 的保留窗口（天），
// 与 001_init.sql 中 dimension_summings 的 TTL 保持一致；查询侧显式按该窗口过滤，
// 避免 TTL 异步删除期间读到已过期的桶。
const dimensionSummaryRetentionDays = 180

// dimensionSummarySince 返回维度汇总查询的起始日（UTC，按天对齐）。
func dimensionSummarySince() time.Time {
	return time.Now().UTC().AddDate(0, 0, -dimensionSummaryRetentionDays)
}

// DimensionListOut 定义通用维度聚合列表的输出项结构。
// 字段与 search.toml 的 DimensionListGet.selectFields 投影白名单一一对应，
// 列名取自 dimension_summings 按「模型 + 维度值」分组的派生表别名
// （item / protocol / hits / first_seen / last_seen）；BaseTotalOut 承接列表总数。
type DimensionListOut struct {
	utils.BaseTotalOut
	// Item 维度取值（如指纹签名串、API 方法 + 路径模板）
	Item string `json:"item" gorm:"column:item"`
	// Protocol 维度值所属协议（http1 / http2）：同一维度值在不同协议下是两行独立统计；
	// 取值来自枚举类 apiProtocol
	Protocol models.Protocol `json:"protocol" gorm:"column:protocol"`
	// Hits 命中次数（SUM(hits)）
	Hits int64 `json:"hits" gorm:"column:hits"`
	// FirstSeen 首次命中时间（MIN(first_minute)）
	FirstSeen time.Time `json:"firstSeen" gorm:"column:first_seen"`
	// LastSeen 最近命中时间（MAX(last_minute)）
	LastSeen time.Time `json:"lastSeen" gorm:"column:last_seen"`
}

// dimensionProtocolModels 返回协议过滤对应的可打标模型键集合：
// 未指定协议时覆盖 h1 + h2 两种传输模型；显式指定时由 resolveProtocolTagModel 一一映射。
func dimensionProtocolModels(protocol models.Protocol) []models.TaggableModelKey {
	if protocol == "" {
		return []models.TaggableModelKey{models.TaggableModelKeyHttpTransport, models.TaggableModelKeyHttp2Transport}
	}
	return []models.TaggableModelKey{resolveProtocolTagModel(protocol)}
}

// DimensionListGet 处理通用维度聚合列表查询请求。
// 数据源为 raw 库 dimension_summings（由 tag_summings 按 租户 + 模型 + 维度 + 维度值 + 天 预聚合，
// 保留 180 天）：先按 租户 + 模型集合 + 维度 + 保留窗口 过滤并依「模型 + 维度值」分组聚合出
// 命中次数与首末命中时间，再把模型映射为 protocol（http1 / http2）供输出与筛选；
// 同一维度值在两种协议下是两行独立统计。
// 外层以该派生表为数据源复用统一搜索条件（过滤 / 关键词 / 排序 / 分页）与字段投影。
// 维度取值须为已注册维度，由必选过滤字段 FilterBy.Dimension 给出（绑定阶段 enum 校验）；
// 协议由可选过滤字段 FilterBy.Protocol 给出，缺省同时统计两种协议。
// 租户是唯一数据隔离依据：只取自 X-Tenant 中间件，与搜索条件恒为 AND，
// 请求体中的任何筛选参数都无法覆盖或放宽该约束。
func DimensionListGet(c *gin.Context, deps views.Deps) {
	// 初始化通用维度列表搜索参数：dimension 为必选过滤字段，默认值（分页等）在此统一设置
	var in views.DimensionListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证 JSON 请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 租户是唯一数据隔离依据：只取自 X-Tenant 中间件，请求体中的同名字段被忽略
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 维度由必选过滤字段给出（FilterBy.Dimension，绑定阶段已用 tagEventDimension 枚举限定）
	dimension := in.FilterBy.Dimension.Value

	// 协议可选：未传时覆盖 h1 + h2 两种传输模型，显式传值时只统计对应协议
	protocol := ""
	if in.FilterBy.Protocol != nil {
		protocol = in.FilterBy.Protocol.Value
	}
	modelKeys := dimensionProtocolModels(models.Protocol(protocol))

	// 子查询：在 180 天保留窗口内按 租户 + 模型集合 + 维度 过滤后依「模型 + 维度值」分组，
	// 聚合命中次数与首末命中时间；维度先于聚合过滤，避免对其余维度做无用分组。
	// model 仅用于分组与协议推导，protocol 以派生列输出供外层筛选 / 投影使用。
	// 协议派生列单独作为一条投影表达式，其枚举常量取值经 ? 绑定渲染（GORM 的 Select 只有
	// 携带占位符时才走表达式分支，故其余无参投影列与它拼成同一条投影后一并渲染）。
	raw := deps.Raw.Database(c)
	selectColumns := []string{
		"model",
		"dimension",
		"item",
		"if(model = ?, ?, ?) AS protocol",
		"SUM(hits) AS hits",
		"MIN(first_minute) AS first_seen",
		"MAX(last_minute) AS last_seen",
	}
	sub := raw.Table((&tag.DimensionSumming{}).TableName()).
		Select(strings.Join(selectColumns, ", "),
			models.TaggableModelKeyHttp2Transport, models.ProtocolHTTP2, models.ProtocolHTTP1).
		Where("tenant = ? AND model IN ? AND dimension = ? AND day >= ?",
			tenant, modelKeys, dimension, dimensionSummarySince()).
		Group("model, dimension, item")

	// 外层以聚合派生表为数据源：过滤 / 关键词 / 排序 / 分页与字段投影均作用于派生表列
	outer := raw.Table("(?) AS dim", sub)

	// 先以轻量 count 统计维度值总数：ClickHouse 只需扫描聚合子查询的过滤列与 granule 标记，
	// 避免窗口函数在 LIMIT 前物化全部命中分组
	var total int64
	if countQuery, err := utils.BuildSearchCondQuery(outer, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := countQuery.Count(&total).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 再查询当前页数据：排序与分页在派生表上执行，只物化当前页维度值分组
	var rows []DimensionListOut
	if dataQuery, err := utils.BuildSearchDataQuery(outer, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := dataQuery.Find(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	projected := utils.ProjectSearchItems(rows, &in, func(o *DimensionListOut) any {
		return o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(uint(total), projected))
}

// DimensionSummaryIn 定义通用维度汇总查询的入参。
// Dimensions 为空表示汇总全部已注册维度；指定时由绑定阶段的 tagEventDimension 枚举类限定，
// unique 拒绝重复项，最多 64 项。
type DimensionSummaryIn struct {
	// Dimensions 需要汇总的维度列表（如 fpTcpClientSig / fpTcpServerSig / api）；
	// 取值来自枚举类 tagEventDimension
	Dimensions []models.Dimension `json:"dimensions" binding:"max=64,unique,dive,enum=tagEventDimension"`
	// Protocol 统计的协议范围（http1 / http2）；为空表示同时统计两种协议；
	// 取值来自枚举类 apiProtocol
	Protocol models.Protocol `json:"protocol" binding:"omitempty,enum=apiProtocol"`
}

// DimensionSummaryItemOut 定义单个维度的汇总计数。
type DimensionSummaryItemOut struct {
	// Dimension 维度类型，取值来自枚举类 tagEventDimension
	Dimension models.Dimension `json:"dimension"`
	// Items 该维度下按「协议 + 维度值」去重后的数量（uniqExact(model, item)）
	Items int64 `json:"items"`
	// Hits 该维度下的命中次数（SUM(hits)）
	Hits int64 `json:"hits"`
}

// DimensionSummaryOut 定义通用维度汇总的输出结构：按维度返回维度值数量与命中次数。
type DimensionSummaryOut struct {
	// Items 各维度的汇总项，按维度取值升序；无数据的维度不返回
	Items []DimensionSummaryItemOut `json:"items"`
}

// dimensionSummaryRow 通用维度汇总查询的单行结果：维度、去重维度值数量与命中次数。
type dimensionSummaryRow struct {
	// Dimension 维度类型
	Dimension models.Dimension `gorm:"column:dimension"`
	// Items 该维度下按「协议 + 维度值」去重后的数量
	Items int64 `gorm:"column:items"`
	// Hits 该维度下的命中次数
	Hits int64 `gorm:"column:hits"`
}

// DimensionSummaryGet 处理通用维度汇总查询。
// 只发一条对 dimension_summings 的按维度分组聚合：维度值数用 uniqExact(model, item) 按「协议 + 维度值」
// 去重计数（同一签名在两种协议下各计一次）、命中次数为 SUM(hits)，并固定附加当前租户、
// 可选协议范围（缺省同时统计 h1 + h2）与 180 天保留窗口条件。
// 未指定 dimensions 时汇总全部已注册维度；无数据时返回空列表，不视为错误。
func DimensionSummaryGet(c *gin.Context, deps views.Deps) {
	var in DimensionSummaryIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 协议范围：未传时覆盖 h1 + h2 两种传输模型，显式传值时只统计对应协议
	modelKeys := dimensionProtocolModels(in.Protocol)

	// 维度已由绑定阶段的 tagEventDimension 枚举校验；未指定时取全部已注册维度
	dimensions := make([]string, 0, len(in.Dimensions))
	for _, dimension := range in.Dimensions {
		dimensions = append(dimensions, string(dimension))
	}
	if len(dimensions) == 0 {
		for _, dimension := range tagengine.AllDimensions() {
			dimensions = append(dimensions, string(dimension))
		}
	}
	if len(dimensions) == 0 {
		response.SimpleOK.AbortWithGinW(c, DimensionSummaryOut{Items: []DimensionSummaryItemOut{}})
		return
	}

	// 表名取自模型；维度与协议集合均已校验，其余条件全部走占位符绑定
	dimensionPlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(dimensions)), ",")
	modelPlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(modelKeys)), ",")
	query := fmt.Sprintf(`
SELECT dimension, uniqExact(model, item) AS items, SUM(hits) AS hits
FROM %s
WHERE tenant = ? AND model IN (%s) AND dimension IN (%s) AND day >= ?
GROUP BY dimension`, (&tag.DimensionSumming{}).TableName(), modelPlaceholders, dimensionPlaceholders)

	args := make([]any, 0, len(modelKeys)+len(dimensions)+2)
	args = append(args, tenant)
	for _, model := range modelKeys {
		args = append(args, model)
	}
	for _, dimension := range dimensions {
		args = append(args, dimension)
	}
	args = append(args, dimensionSummarySince())

	rows := make([]dimensionSummaryRow, 0)
	if err := deps.Raw.Database(c).Raw(query, args...).Scan(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 按维度取值升序输出，保证前端映射稳定
	sort.Slice(rows, func(i, j int) bool { return rows[i].Dimension < rows[j].Dimension })
	out := DimensionSummaryOut{Items: make([]DimensionSummaryItemOut, 0, len(rows))}
	for _, row := range rows {
		out.Items = append(out.Items, DimensionSummaryItemOut{
			Dimension: row.Dimension,
			Items:     row.Items,
			Hits:      row.Hits,
		})
	}
	response.SimpleOK.AbortWithGinW(c, out)
}
