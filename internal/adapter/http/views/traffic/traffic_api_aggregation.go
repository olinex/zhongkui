package traffic

import (
	// 标准库
	"fmt"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"github.com/kelindar/bitmap"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/ml"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// ApiMetaListOut 定义 API 元信息列表的输出项结构。
// 独立扁平结构体，字段与 search.toml 的 ApiMetaListGet.selectFields 投影白名单一一对应，
// 保证 GORM 可从 tenant / protocol / method / api / hits / status_codes / batch / create_time /
// last_hit_time 列直接扫描；BaseTotalOut 承接 COUNT(*) OVER() 的总数。
type ApiMetaListOut struct {
	utils.BaseTotalOut
	// ID 元信息全局唯一标识
	ID serializer.HexUUID `json:"id"`
	// Tenant 元信息所属租户
	Tenant string `json:"tenant"`
	// Protocol 元信息所属协议标识（http1 / http2），协议是 API 身份的一部分；
	// 取值来自枚举类 apiProtocol
	Protocol models.Protocol `json:"protocol"`
	// Method HTTP 请求方法（如 GET、POST），取值来自枚举类 httpMethod
	Method models.HTTPMethod `json:"method"`
	// Api API 路径模板（含端点），不含协议标识
	Api string `json:"api"`
	// Hits 命中次数
	Hits int64 `json:"hits"`
	// StatusCodes 响应的状态码列表（JSON 数组）
	StatusCodes datatypes.JSON `json:"statusCodes" form:"kind=json"`
	// Batch 写入批号
	Batch uint32 `json:"batch"`
	// CreateTime 记录首次创建时间
	CreateTime time.Time `json:"createTime"`
	// LastHitTime 最近一次命中时间
	LastHitTime time.Time `json:"lastHitTime"`
}

// ApiMetaListGet 处理 API 元信息列表查询请求。
// 数据源为 core 库的 http_api_meta_head（head 快照），支持分页、排序与过滤。
// 租户是唯一数据隔离依据：只取自 X-Tenant 中间件，与搜索条件恒为 AND，
// 请求体中的任何筛选参数都无法覆盖该约束。
func ApiMetaListGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 初始化搜索输入参数，设置默认值
	var in views.ApiMetaListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证 JSON 请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 基础查询固定附加租户过滤，搜索条件在其之上 AND 追加
	db := deps.Core.Database(c).Model(&api.HttpApiMetaHead{}).Where("tenant = ?", tenant)
	var items []*ApiMetaListOut
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **ApiMetaListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// apiSummaryActiveWindowHours 是汇总中「活跃 API」的统计窗口（小时）。
// 活跃口径：http_api_meta_head.last_hit_time 不早于「当前 UTC 时间减 N 小时」即视为近期仍有命中，
// 计入 activeApis；更早命中的 API 视为沉寂，只计入总数与命中总量，不计入活跃数。
const apiSummaryActiveWindowHours = 24

// ApiMetaSummaryOut 定义 API 聚合页面级汇总的输出结构。
// 统计口径与列表接口一致：只统计当前租户在 core 库 head 快照中的 API 元信息。
type ApiMetaSummaryOut struct {
	// TotalApis API 总数
	TotalApis int64 `json:"totalApis"`
	// TotalHits 全部 API 的命中总次数
	TotalHits int64 `json:"totalHits"`
	// AvgHits 平均每条 API 的命中次数，无数据时为 0
	AvgHits float64 `json:"avgHits"`
	// MaxHits 单条 API 的最大命中次数
	MaxHits int64 `json:"maxHits"`
	// MethodCount 出现过的 HTTP 方法数量（去重）
	MethodCount int64 `json:"methodCount"`
	// ActiveApis 最近 ActiveWindowHours 小时内有命中的 API 数量
	ActiveApis int64 `json:"activeApis"`
	// ActiveWindowHours 活跃统计窗口（小时）
	ActiveWindowHours int `json:"activeWindowHours"`
}

// apiMetaSummaryRow 是 API 元信息汇总查询的单行聚合结果。
type apiMetaSummaryRow struct {
	// TotalApis API 总数（COUNT(*)）
	TotalApis int64 `gorm:"column:total_apis"`
	// TotalHits 命中总次数（SUM(hits)）
	TotalHits int64 `gorm:"column:total_hits"`
	// AvgHits 平均命中次数（AVG(hits)）
	AvgHits float64 `gorm:"column:avg_hits"`
	// MaxHits 最大命中次数（MAX(hits)）
	MaxHits int64 `gorm:"column:max_hits"`
	// MethodCount HTTP 方法数量（COUNT(DISTINCT method)）
	MethodCount int64 `gorm:"column:method_count"`
	// ActiveApis 活跃窗口内有命中的 API 数量（COUNT(*) FILTER (WHERE last_hit_time >= 截止时间)）
	ActiveApis int64 `gorm:"column:active_apis"`
}

// ApiMetaSummaryGet 处理 API 聚合页面级汇总查询，供前端头部汇总卡片使用，无需请求体。
// 只发一条 PostgreSQL 聚合查询：总数、命中总量、均值、最大值、方法数与活跃数在同一行返回。
// 租户条件固定附加在 WHERE 中，请求方无法覆盖；无数据时聚合仍返回一行，各计数为 0。
func ApiMetaSummaryGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 活跃窗口截止时间按 UTC 计算，避免受服务器本地时区影响
	activeSince := time.Now().UTC().Add(-apiSummaryActiveWindowHours * time.Hour)

	// 表名来自模型声明，其余条件全部走占位符绑定
	query := fmt.Sprintf(`
SELECT
  COUNT(*) AS total_apis,
  COALESCE(SUM(hits), 0) AS total_hits,
  COALESCE(AVG(hits), 0) AS avg_hits,
  COALESCE(MAX(hits), 0) AS max_hits,
  COUNT(DISTINCT method) AS method_count,
  COUNT(*) FILTER (WHERE last_hit_time >= ?) AS active_apis
FROM %s
WHERE tenant = ?`, (&api.HttpApiMetaHead{}).TableName())

	var row apiMetaSummaryRow
	if err := deps.Core.Database(c).Raw(query, activeSince, tenant).Scan(&row).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	response.SimpleOK.AbortWithGinW(c, ApiMetaSummaryOut{
		TotalApis:         row.TotalApis,
		TotalHits:         row.TotalHits,
		AvgHits:           row.AvgHits,
		MaxHits:           row.MaxHits,
		MethodCount:       row.MethodCount,
		ActiveApis:        row.ActiveApis,
		ActiveWindowHours: apiSummaryActiveWindowHours,
	})
}

// ApiTreeChildrenIn 定义 API 树子节点查询的入参。
// ParentID 缺省或为空表示查询当前租户子树的首层节点（租户节点的直接子节点，即端点层）。
type ApiTreeChildrenIn struct {
	// ParentID 目标父节点 ID，可省略
	ParentID serializer.HexUUID `json:"parentID"`
}

// ApiTreeFeatureStatOut 描述单个子节点统计特征的人类可读摘要。
// 快照只保存样本数、线性和与平方和，直接展示不可读；
// 此处按均值 = 线性和 / 样本数、标准差 = sqrt(平方和 / 样本数 - 均值²) 换算。
type ApiTreeFeatureStatOut struct {
	// N 参与统计的后代节点数
	N int64 `json:"n"`
	// Mean 特征均值
	Mean float64 `json:"mean"`
	// Std 特征标准差
	Std float64 `json:"std"`
}

// ApiTreeNodeStatsOut 汇总节点的子节点统计特征。
// 热度按 depth * hits 聚合、值多样性按 depth * 变体数聚合，二者都覆盖全部后代节点，
// 用于 API 归并时的相似度计算；类型分布（dispersion）是类型哈希，对用户无直观语义，故不对外暴露。
type ApiTreeNodeStatsOut struct {
	// Popularity 子节点热度（depth * hits 聚合）
	Popularity ApiTreeFeatureStatOut `json:"popularity"`
	// Concentration 子节点值多样性（depth * 变体数聚合）
	Concentration ApiTreeFeatureStatOut `json:"concentration"`
}

// ApiTreeNodeOut 定义 API 树节点的输出结构。
// 仅暴露前端渲染所需字段；childsCount 是快照固化的直接子节点数量，
// 前端据此判断是否展示展开入口，并可展示下级规模，避免为空节点渲染无意义的展开按钮。
type ApiTreeNodeOut struct {
	// ID 节点唯一标识
	ID serializer.HexUUID `json:"id"`
	// Parent 父节点唯一标识
	Parent serializer.HexUUID `json:"parent"`
	// NType 节点类型，取值来自枚举类 apiNodeType
	NType models.NodeType `json:"nType"`
	// VType 节点值的类型，取值来自枚举类 apiValueType
	VType models.ValueType `json:"vType"`
	// Key 节点键名（路径分段）
	Key string `json:"key"`
	// Depth 节点在树中的深度
	Depth int64 `json:"depth"`
	// Hits 节点命中次数
	Hits int64 `json:"hits"`
	// Variants 节点出现过的不同取值数量（变体位图置位数），固定值节点为 0
	Variants int64 `json:"variants"`
	// VariantDispersion 变体离散度 = 变体数 / 命中次数，固定值节点为 0；
	// 名称集合节点一次命中可引入多个名称，可大于 1
	VariantDispersion float64 `json:"variantDispersion"`
	// CreateTime 节点首次创建时间
	CreateTime time.Time `json:"createTime"`
	// LastHitTime 节点最近一次命中时间
	LastHitTime time.Time `json:"lastHitTime"`
	// ChildsCount 直接子节点的数量，为 0 即叶子节点
	ChildsCount int64 `json:"childsCount"`
	// Stats 子节点统计特征的可读摘要；无后代节点或原始统计值损坏时为 nil
	Stats *ApiTreeNodeStatsOut `json:"stats,omitempty"`
}

// ApiTreeChildrenOut 定义 API 树子节点查询的输出结构。
type ApiTreeChildrenOut struct {
	// Children 直接子节点列表，按 sequence 升序
	Children []*ApiTreeNodeOut `json:"children"`
}

// variantStats 计算节点自身的变体离散度。
// 变体数取变体位图的置位数（约等于该节点出现过的不同取值个数），
// 离散度 = 变体数 / 命中次数：越接近 1 表示取值越分散（每次命中都不同），
// 越接近 0 表示取值高度重复；名称集合节点一次命中可引入多个名称，离散度可大于 1。
// 固定值节点的取值恒定，不参与统计。
func variantStats(row *api.HttpApiNodeHead) (variants int64, dispersion float64) {
	if row.VType == models.ValueTypeFix || row.Hits <= 0 || len(row.Variants) == 0 {
		return 0, 0
	}
	variants = int64(bitmap.FromBytes(row.Variants).Count())
	dispersion = float64(variants) / float64(row.Hits)
	return variants, dispersion
}

// apiTreeFeatureStat 将快照中的聚类特征（样本数 / 线性和 / 平方和的十进制大整数字符串）
// 还原为可读的样本数、均值与标准差；任一值非法时返回零值，保证节点仍可展示。
func apiTreeFeatureStat(n, lineSum, squareSum string) ApiTreeFeatureStatOut {
	feature := ml.NewBrichClusterFeature()
	if _, ok := feature.N.SetString(n, 10); !ok {
		return ApiTreeFeatureStatOut{}
	}
	if _, ok := feature.LineSum.SetString(lineSum, 10); !ok {
		return ApiTreeFeatureStatOut{}
	}
	if _, ok := feature.SquareSum.SetString(squareSum, 10); !ok {
		return ApiTreeFeatureStatOut{}
	}
	mean, _ := feature.Centroid().Float64()
	std, _ := feature.Radius().Float64()
	return ApiTreeFeatureStatOut{N: feature.N.Int64(), Mean: mean, Std: std}
}

// apiTreeNodeStats 汇总快照行的子节点统计特征。
// 无后代节点（热度样本数为 0）时返回 nil，前端据此隐藏统计区块。
func apiTreeNodeStats(row *api.HttpApiNodeHead) *ApiTreeNodeStatsOut {
	popularity := apiTreeFeatureStat(row.ChildsPopularityN, row.ChildsPopularityLineSum, row.ChildsPopularitySquareSum)
	if popularity.N == 0 {
		return nil
	}
	return &ApiTreeNodeStatsOut{
		Popularity: popularity,
		Concentration: apiTreeFeatureStat(
			row.ChildsConcentrationN,
			row.ChildsConcentrationLineSum,
			row.ChildsConcentrationSquareSum,
		),
	}
}

// respondEmptyApiTreeChildren 返回空子节点列表。
// 当前租户在 head 快照中缺少租户节点，或目标父节点不在当前租户子树内时使用，
// 不视为错误，前端据此展示空状态。
func respondEmptyApiTreeChildren(c *gin.Context) {
	response.SimpleOK.AbortWithGinW(c, ApiTreeChildrenOut{Children: []*ApiTreeNodeOut{}})
}

// ApiTreeChildrenGet 处理 API 树子节点懒加载请求。
// 数据源为 core 库的 http_api_nodes_head（head 快照）。每行都带所属租户（tenant），
// 子节点查询直接以 tenant = 当前租户做等值过滤：跨租户 parentID 自然返回空列表，
// 无需沿 parent 链回溯。ParentID 为空时先定位当前租户的租户节点，以其 ID 作为首层父节点。
func ApiTreeChildrenGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	var in ApiTreeChildrenIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	table := (&api.HttpApiNodeHead{}).TableName()

	targetParent := in.ParentID
	// 仅首层加载需要租户节点 ID 作为 parent 条件；展开已有节点无需该查询
	if in.ParentID.IsNil() || in.ParentID.IsEmpty() {
		var tenantNode api.HttpApiNodeHead
		if err := db.Table(table).
			Where("n_type = ? AND key = ?", models.NodeTypeTenant, tenant).
			Take(&tenantNode).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				respondEmptyApiTreeChildren(c)
				return
			}
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		targetParent = tenantNode.ID
	}

	// 直接子节点：tenant 等值条件即租户隔离；n_type <> models.NodeTypeTenant 避免调用方传入 ROOT ID 时
	// 把租户节点当作子节点返回。childs_count 已在快照写入时固化，随行直接返回，
	// 无需 EXISTS 子查询或二次回填。按 sequence 升序，与前序遍历顺序一致。
	// 子节点统计列一并取出，用于在明细栏展示热度 / 值多样性的可读摘要
	var rows []api.HttpApiNodeHead
	if err := db.Table(table).
		Select(
			"id", "parent", "n_type", "v_type", "key", "depth", "childs_count", "hits", "variants", "create_time", "last_hit_time",
			"childs_popularity_n", "childs_popularity_line_sum", "childs_popularity_square_sum",
			"childs_concentration_n", "childs_concentration_line_sum", "childs_concentration_square_sum",
		).
		Where("tenant = ? AND parent = ? AND n_type <> ?", tenant, targetParent, models.NodeTypeTenant).
		Order("sequence ASC").
		Find(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if len(rows) == 0 {
		respondEmptyApiTreeChildren(c)
		return
	}

	children := make([]*ApiTreeNodeOut, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		variants, dispersion := variantStats(row)
		children = append(children, &ApiTreeNodeOut{
			ID:                row.ID,
			Parent:            row.Parent,
			NType:             row.NType,
			VType:             row.VType,
			Key:               row.Key,
			Depth:             row.Depth,
			Hits:              row.Hits,
			Variants:          variants,
			VariantDispersion: dispersion,
			CreateTime:        row.CreateTime,
			LastHitTime:       row.LastHitTime,
			ChildsCount:       row.ChildsCount,
			Stats:             apiTreeNodeStats(row),
		})
	}
	response.SimpleOK.AbortWithGinW(c, ApiTreeChildrenOut{Children: children})
}
