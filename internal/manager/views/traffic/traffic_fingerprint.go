package traffic

import (
	// 标准库
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
)

// FingerprintTagStatsIn 定义指纹签名标签统计查询的入参：一次请求同时取回标签词云与时序热力图。
// 签名串由前端从列表行带入，服务端按 租户 + 维度 + 签名 等值过滤，租户条件不可覆盖。
type FingerprintTagStatsIn struct {
	// Dimension 指纹签名维度，仅允许 fpTcpClientSig（客户端）与 fpTcpServerSig（服务端）
	Dimension string `json:"dimension" binding:"required,oneof=fpTcpClientSig fpTcpServerSig"`
	// Item 指纹签名串，对应 tag_summings.item，长度上限 1024
	Item string `json:"item" binding:"required,max=1024"`
	// Model 统计的模型范围（tagengine 注册的目标模型类型键），缺省由 default 标签回落 HttpTransport（h1）；
	// 取值由 tagRuleModel 枚举类约束，未注册模型在绑定阶段直接 400
	Model string `json:"model" binding:"omitempty,enum=tagRuleModel" default:"zhongkuisec.com/zhongkui/internal/models/network.HttpTransport"`
	// TimestampFrom 统计起始时间（含）
	TimestampFrom time.Time `json:"timestampFrom" binding:"required"`
	// TimestampTo 统计结束时间（含）：必须晚于起始时间，且跨度不超过 tag_summings 的保留窗口 30 天
	TimestampTo time.Time `json:"timestampTo" binding:"required,gtfield=TimestampFrom,maxTimeSpan=TimestampFrom 720h"`
	// Tag 热力图聚焦的标签；为空表示汇总全部标签。词云始终返回 TopN，不受该字段影响
	Tag string `json:"tag"`
	// Limit 词云返回的标签数量上限（TopN），取值 1~200
	Limit int `json:"limit" binding:"required,min=1,max=200"`
}

// FingerprintTagStatsOut 定义指纹签名标签统计查询的输出结构：词云与时序热力图一次返回，
// 结构与 API 元信息标签统计同构（共用 traffic_tag.go 的标签统计输出），
// 统计对象由「元信息解析出的 API」换成「指纹签名」。
type FingerprintTagStatsOut struct {
	// Cloud 标签词云
	Cloud TagCloudOut `json:"cloud"`
	// Heatmap 标签时序热力图
	Heatmap TagHeatmapOut `json:"heatmap"`
}

// FingerprintTagStatsGet 处理指纹签名标签统计查询：词云与时序热力图由同一次扫描产出。
// 数据源为 raw 库 tag_summings：dimension 取请求维度、item 取签名串、model 取请求模型范围
// （缺省 HttpTransport，即 h1）；标签经 ARRAY JOIN 展开后
// 按「时间桶 × 标签」聚合（扫描与组装见 traffic_tag.go，与 API 元信息标签统计共用），
// 词云对标签跨桶求和、热力图对桶跨标签求和，两侧口径统一为标签命中次数。
// 该接口保留分钟级标签明细（dimension_summings 不含标签），因此仍受 tag_summings 30 天保留窗口限制。
func FingerprintTagStatsGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	var in FingerprintTagStatsIn
	// 先应用 default 标签（如 model 缺省 h1），再绑定请求体
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 模型范围：未传时已由 default 标签回落 h1，未注册模型已在绑定阶段被 enum 校验拒绝
	model := in.Model

	// 维度白名单由绑定校验负责：Dimension 的 oneof 约束已在绑定阶段拒绝非法取值
	bucket, rows, err := scanTagBuckets(
		deps.Raw.Database(c), tenant, model, in.Dimension, in.Item, in.TimestampFrom, in.TimestampTo,
	)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	stats := buildTagStats(rows, in.Tag, in.Limit, bucket)
	response.SimpleOK.AbortWithGinW(c, FingerprintTagStatsOut{
		Cloud:   stats.Cloud,
		Heatmap: stats.Heatmap,
	})
}
