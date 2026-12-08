// 本文件提供 tag_summings（标签命中聚合表）的公共查询能力与输出结构：
// API 元信息标签统计（traffic_api_tag_stats.go）与设备指纹标签统计（traffic_fingerprint.go）
// 都只统计某个「维度 + 维度值」在时间窗口内的标签分布与命中时序，差异仅在于如何确定维度值与入参结构，
// 故扫描、分桶与词云 / 热力图组装统一收敛于此，两个接口共用同一份口径。
package traffic

import (
	// 标准库
	"fmt"
	"sort"
	"time"

	// 项目内部
	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

const (
	// tagSummingsTable 标签命中聚合表：按 租户 + 分钟 + 模型 + 维度 + 维度值 + 标签组合 汇总命中次数。
	tagSummingsTable = "tag_summings"
	// tagSummingsModel 标签聚合的缺省模型键（HTTP/1.x 传输模型）：
	// 统计入参未传 model 时由结构体 default 标签回落该值，
	// dimension/list 的 filterBy.model 未传时同样以它作为统计范围；
	// 保持既有调用方（h1 页面与指纹页）行为不变。
	tagSummingsModel = "zhongkuisec.com/zhongkui/internal/models/network.HttpTransport"
	// tagSummingsModelHTTP2 明文 HTTP/2 流量对应的模型键：与 apithttp.ProtocolHTTP2 一一映射。
	tagSummingsModelHTTP2 = "zhongkuisec.com/zhongkui/internal/models/network.Http2Transport"
)

// resolveProtocolTagModel 按协议推导统计的目标模型类型键（tagengine 注册的目标模型类型键）。
// 协议与目标模型一一映射：http1 / 空协议 → HttpTransport，http2 → Http2Transport；
// 空协议按 http1 处理，保持既有调用方（不传协议）的行为不变。
// 协议取值的合法性由入参的 oneof 绑定校验保证，这里不再做拒绝分支。
func resolveProtocolTagModel(protocol string) string {
	if protocol == apithttp.ProtocolHTTP2 {
		return tagSummingsModelHTTP2
	}
	return tagSummingsModel
}

// TagCountOut 定义单个标签的命中次数。
type TagCountOut struct {
	// Tag 标签名
	Tag string `json:"tag"`
	// Count 该标签在统计窗口内的命中次数
	Count int64 `json:"count"`
}

// TagCloudOut 定义标签词云查询的结果。
type TagCloudOut struct {
	// Tags 标签及其命中次数，按命中次数降序，数量由入参 limit 决定（1~200）
	Tags []TagCountOut `json:"tags"`
}

// TagBucketOut 定义热力图单个时间桶的命中次数。
type TagBucketOut struct {
	// Start 时间桶起始时刻（UTC，按桶大小对齐）
	Start time.Time `json:"start"`
	// Count 该时间桶内的命中次数
	Count int64 `json:"count"`
}

// TagHeatmapOut 定义标签时序热力图查询的结果。
// 桶为稀疏序列：只返回窗口内确有命中的时间桶，未命中的桶由调用方按展示需要补 0。
// 未指定标签时按全部标签的命中次数求和，与词云各标签计数之和口径一致。
type TagHeatmapOut struct {
	// Tag 本次统计的标签；为空表示全部标签汇总
	Tag string `json:"tag"`
	// BucketMinutes 时间桶大小（分钟）：≤6h 为 5，≤24h 为 15，≤7d 为 60，其余为 240
	BucketMinutes int `json:"bucketMinutes"`
	// Total 统计窗口内的标签命中次数总和（指定标签时为该标签的命中次数）
	Total int64 `json:"total"`
	// Buckets 稀疏时间桶序列，只含命中的桶，按时间升序
	Buckets []TagBucketOut `json:"buckets"`
}

// TagStatsOut 定义标签统计查询的输出结构：词云与时序热力图一次返回。
type TagStatsOut struct {
	// Cloud 标签词云
	Cloud TagCloudOut `json:"cloud"`
	// Heatmap 标签时序热力图
	Heatmap TagHeatmapOut `json:"heatmap"`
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

// scanTagBuckets 按「租户 + 模型 + 维度 + 维度值 + 时间窗口」扫描标签聚合表，
// 返回本次统计使用的时间桶大小与「时间桶 × 标签」命中行。
// model 为 tagengine 注册的目标模型类型键（h1 / h2），由调用方按协议推导（见 resolveProtocolTagModel）后传入，
// 使两种协议的标签统计互不混入。
// 标签经 ARRAY JOIN 展开后按「时间桶 × 标签」聚合：词云对标签跨桶求和，
// 热力图对桶跨标签求和，两侧共用同一份扫描结果，保证口径一致。
// 桶大小只来自 tagBucketMinutes 的固定枚举，其余条件全部走占位符绑定。
func scanTagBuckets(db *database.DB, tenant, model, dimension, item string, from, to time.Time) (int, []tagBucketTagRow, error) {
	bucket := tagBucketMinutes(from, to)
	query := fmt.Sprintf(`
SELECT toStartOfInterval(minute, INTERVAL %d MINUTE) AS bucket, tag, SUM(cnt) AS total
FROM %s
ARRAY JOIN tags AS tag
WHERE tenant = ? AND model = ? AND dimension = ? AND item = ?
  AND minute >= ? AND minute <= ?
GROUP BY bucket, tag`, bucket, tagSummingsTable)

	rows := make([]tagBucketTagRow, 0)
	if err := db.Raw(query,
		tenant, model, dimension, item,
		database.ToUTCDatetime64(from, 6),
		database.ToUTCDatetime64(to, 6),
	).Scan(&rows).Error; err != nil {
		return 0, nil, err
	}
	return bucket, rows, nil
}

// buildTagStats 把「时间桶 × 标签」命中行组装为标签词云与时序热力图。
// 词云按命中次数降序（同次数按标签名升序）并截取 TopN；热力图在指定标签时只统计该标签，
// 为空时汇总全部标签，其总量与词云各标签计数之和口径一致。
// 时间桶只返回确有命中的稀疏序列，稠密网格由前端按展示需要补 0。
func buildTagStats(rows []tagBucketTagRow, tag string, limit, bucket int) TagStatsOut {
	cloudCount := make(map[string]int64, len(rows))
	bucketCount := make(map[int64]*TagBucketOut, len(rows))
	var total int64
	for _, row := range rows {
		cloudCount[row.Tag] += row.Total
		if tag != "" && tag != row.Tag {
			continue
		}
		start := row.Bucket.UTC()
		cell, exists := bucketCount[start.Unix()]
		if !exists {
			cell = &TagBucketOut{Start: start}
			bucketCount[start.Unix()] = cell
		}
		cell.Count += row.Total
		total += row.Total
	}

	tags := make([]TagCountOut, 0, len(cloudCount))
	for name, count := range cloudCount {
		tags = append(tags, TagCountOut{Tag: name, Count: count})
	}
	// 命中次数降序；同次数按标签名升序，保证同一次查询的结果稳定
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Count != tags[j].Count {
			return tags[i].Count > tags[j].Count
		}
		return tags[i].Tag < tags[j].Tag
	})
	if len(tags) > limit {
		tags = tags[:limit]
	}

	buckets := make([]TagBucketOut, 0, len(bucketCount))
	for _, cell := range bucketCount {
		buckets = append(buckets, *cell)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Start.Before(buckets[j].Start) })

	return TagStatsOut{
		Cloud: TagCloudOut{Tags: tags},
		Heatmap: TagHeatmapOut{
			Tag:           tag,
			BucketMinutes: bucket,
			Total:         total,
			Buckets:       buckets,
		},
	}
}
