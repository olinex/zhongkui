package traffic

import (
	// 标准库
	"context"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// tagAPIDimension 以 API 元信息作为标签聚合维度；维度值为「请求方法 + 空格 + API 路径模板」。
	tagAPIDimension = string(tag.DimensionAPI)
)

// ApiMetaTagStatsIn 定义 API 元信息标签统计查询的入参：一次请求同时取回标签词云与时序热力图。
// 元信息由 ID 唯一确定，服务端据此解析请求方法与 API 路径模板，不接受客户端自报值。
type ApiMetaTagStatsIn struct {
	// ID API 元信息唯一标识，对应 http_api_meta_head.id
	ID serializer.HexUUID `json:"id"`
	// TimestampFrom 统计起始时间（含）
	TimestampFrom time.Time `json:"timestampFrom" binding:"required"`
	// TimestampTo 统计结束时间（含）：必须晚于起始时间，且跨度不超过 tag_summings 的保留窗口 30 天
	TimestampTo time.Time `json:"timestampTo" binding:"required,gtfield=TimestampFrom,maxTimeSpan=TimestampFrom 720h"`
	// Tag 热力图聚焦的标签；为空表示汇总全部标签。词云始终返回 TopN，不受该字段影响
	Tag string `json:"tag"`
	// Limit 词云返回的标签数量上限（TopN），取值 1~200
	Limit int `json:"limit" binding:"required,min=1,max=200"`
}

// ApiMetaTagStatsOut 定义 API 元信息标签统计查询的输出结构：词云与时序热力图一次返回。
type ApiMetaTagStatsOut struct {
	// Cloud 标签词云
	Cloud TagCloudOut `json:"cloud"`
	// Heatmap 标签时序热力图
	Heatmap TagHeatmapOut `json:"heatmap"`
}

// resolveTagItem 按租户 + 元信息 ID 解析标签聚合维度值。
// tag_summings 的 api 维度值形如 "GET /api.example.com:443/users/<int>"，
// 与 http_transports.api 同源；这里统一由服务端拼接，避免客户端伪造或格式漂移。
func resolveTagItem(ctx context.Context, db *database.DB, tenant string, id serializer.HexUUID) (string, error) {
	var row struct {
		Method string
		Api    string
	}
	err := db.WithContext(ctx).
		Table((&api.HttpApiMetaHead{}).TableName()).
		Select("method", "api").
		Where("tenant = ? AND id = ?", tenant, id).
		Take(&row).Error
	if err != nil {
		return "", err
	}
	return row.Method + " " + row.Api, nil
}

// ApiMetaTagStatsGet 处理 API 元信息标签统计查询：词云与时序热力图由同一次扫描产出。
// 数据源为 raw 库 tag_summings：dimension='api'、item 由元信息解析；标签经 ARRAY JOIN 展开后
// 按「时间桶 × 标签」聚合（扫描与组装见 traffic_tag.go），词云对标签跨桶求和、热力图对桶跨标签求和，
// 两侧口径统一为标签命中次数。时间桶由跨度自适应选择；只返回确有命中的桶，稠密网格由前端按展示需要补 0。
func ApiMetaTagStatsGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	var in ApiMetaTagStatsIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	item, err := resolveTagItem(c, deps.Core.Database(c), tenant, in.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 桶大小只来自 tagBucketMinutes 的固定枚举，其余条件全部走占位符
	bucket, rows, err := scanTagBuckets(deps.Raw.Database(c), tenant, tagAPIDimension, item, in.TimestampFrom, in.TimestampTo)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 一次聚合结果分别汇总两个维度：标签跨桶求和即词云，桶跨标签求和即热力图
	stats := buildTagStats(rows, in.Tag, in.Limit, bucket)
	response.SimpleOK.AbortWithGinW(c, ApiMetaTagStatsOut{
		Cloud:   stats.Cloud,
		Heatmap: stats.Heatmap,
	})
}
