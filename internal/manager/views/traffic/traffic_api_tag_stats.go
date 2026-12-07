package traffic

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// tagSummingsTable 标签命中聚合表：按 租户 + 分钟 + 模型 + 维度 + 维度值 + 标签组合 汇总命中次数。
	tagSummingsTable = "tag_summings"
	// tagSummingsModel 标签聚合的模型键：本接口只统计 HTTP 传输产生的标签。
	tagSummingsModel = "zhongkuisec.com/zhongkui/internal/models/network.HttpTransport"
	// tagAPIDimension 以 API 元信息作为标签聚合维度；维度值为「请求方法 + 空格 + API 路径模板」。
	tagAPIDimension = "api"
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

// ApiMetaTagCountOut 定义单个标签的命中次数。
type ApiMetaTagCountOut struct {
	// Tag 标签名
	Tag string `json:"tag"`
	// Count 该标签在统计窗口内的命中次数
	Count int64 `json:"count"`
}

// ApiMetaTagCloudOut 定义标签词云查询的结果。
type ApiMetaTagCloudOut struct {
	// Tags 标签及其命中次数，按命中次数降序，数量由入参 limit 决定（1~200）
	Tags []ApiMetaTagCountOut `json:"tags"`
}

// ApiMetaTagBucketOut 定义热力图单个时间桶的命中次数。
type ApiMetaTagBucketOut struct {
	// Start 时间桶起始时刻（UTC，按桶大小对齐）
	Start time.Time `json:"start"`
	// Count 该时间桶内的命中次数
	Count int64 `json:"count"`
}

// ApiMetaTagHeatmapOut 定义标签时序热力图查询的结果。
// 桶为稀疏序列：只返回窗口内确有命中的时间桶，未命中的桶由调用方按展示需要补 0。
// 未指定标签时按全部标签的命中次数求和，与词云各标签计数之和口径一致。
type ApiMetaTagHeatmapOut struct {
	// Tag 本次统计的标签；为空表示全部标签汇总
	Tag string `json:"tag"`
	// BucketMinutes 时间桶大小（分钟）：≤6h 为 5，≤24h 为 15，≤7d 为 60，其余为 240
	BucketMinutes int `json:"bucketMinutes"`
	// Total 统计窗口内的标签命中次数总和（指定标签时为该标签的命中次数）
	Total int64 `json:"total"`
	// Buckets 稀疏时间桶序列，只含命中的桶，按时间升序
	Buckets []ApiMetaTagBucketOut `json:"buckets"`
}

// ApiMetaTagStatsOut 定义 API 元信息标签统计查询的输出结构：词云与时序热力图一次返回。
type ApiMetaTagStatsOut struct {
	// Cloud 标签词云
	Cloud ApiMetaTagCloudOut `json:"cloud"`
	// Heatmap 标签时序热力图
	Heatmap ApiMetaTagHeatmapOut `json:"heatmap"`
}

// tagBucketTagRow 标签统计查询的单行结果：时间桶起点、标签与该标签在该桶内的命中次数。
type tagBucketTagRow struct {
	// Bucket 时间桶起点
	Bucket time.Time
	// Tag 标签名
	Tag string
	// Total 该标签在该桶内的命中次数
	Total int64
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

// tagBucketMinutes 按统计跨度选择时间桶大小：窗口越长桶越粗，避免热力图列数过多。
func tagBucketMinutes(from, to time.Time) int {
	switch span := to.Sub(from); {
	case span <= 6*time.Hour:
		return 5
	case span <= 24*time.Hour:
		return 15
	case span <= 7*24*time.Hour:
		return 60
	default:
		return 240
	}
}

// ApiMetaTagStatsGet 处理 API 元信息标签统计查询：词云与时序热力图由同一次扫描产出。
// 数据源为 raw 库 tag_summings：dimension='api'、item 由元信息解析；标签经 ARRAY JOIN 展开后
// 按「时间桶 × 标签」聚合，词云对标签跨桶求和、热力图对桶跨标签求和，两侧口径统一为标签命中次数。
// 时间桶由跨度自适应选择；只返回确有命中的桶，稠密网格由前端按展示需要补 0。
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
	bucket := tagBucketMinutes(in.TimestampFrom, in.TimestampTo)
	query := fmt.Sprintf(`
SELECT toStartOfInterval(minute, INTERVAL %d MINUTE) AS bucket, tag, SUM(cnt) AS total
FROM %s
ARRAY JOIN tags AS tag
WHERE tenant = ? AND model = ? AND dimension = ? AND item = ?
  AND minute >= ? AND minute <= ?
GROUP BY bucket, tag`, bucket, tagSummingsTable)

	rows := make([]tagBucketTagRow, 0)
	if err := deps.Raw.Database(c).Raw(query,
		tenant, tagSummingsModel, tagAPIDimension, item,
		database.ToUTCDatetime64(in.TimestampFrom, 6),
		database.ToUTCDatetime64(in.TimestampTo, 6),
	).Scan(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 一次聚合结果分别汇总两个维度：标签跨桶求和即词云，桶跨标签求和即热力图
	cloudCount := make(map[string]int64, len(rows))
	bucketCount := make(map[int64]*ApiMetaTagBucketOut, len(rows))
	var total int64
	for _, row := range rows {
		cloudCount[row.Tag] += row.Total
		if in.Tag != "" && in.Tag != row.Tag {
			continue
		}
		start := row.Bucket.UTC()
		cell, exists := bucketCount[start.Unix()]
		if !exists {
			cell = &ApiMetaTagBucketOut{Start: start}
			bucketCount[start.Unix()] = cell
		}
		cell.Count += row.Total
		total += row.Total
	}

	tags := make([]ApiMetaTagCountOut, 0, len(cloudCount))
	for tag, count := range cloudCount {
		tags = append(tags, ApiMetaTagCountOut{Tag: tag, Count: count})
	}
	// 命中次数降序；同次数按标签名升序，保证同一次查询的结果稳定
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Count != tags[j].Count {
			return tags[i].Count > tags[j].Count
		}
		return tags[i].Tag < tags[j].Tag
	})
	if len(tags) > in.Limit {
		tags = tags[:in.Limit]
	}

	buckets := make([]ApiMetaTagBucketOut, 0, len(bucketCount))
	for _, cell := range bucketCount {
		buckets = append(buckets, *cell)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Start.Before(buckets[j].Start) })

	response.SimpleOK.AbortWithGinW(c, ApiMetaTagStatsOut{
		Cloud: ApiMetaTagCloudOut{Tags: tags},
		Heatmap: ApiMetaTagHeatmapOut{
			Tag:           in.Tag,
			BucketMinutes: bucket,
			Total:         total,
			Buckets:       buckets,
		},
	})
}
