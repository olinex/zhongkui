// 本文件定义了基于 ClickHouse SummingMergeTree 引擎的标签聚合模型，
// 通过物化视图自动从网络传输数据中聚合风险标签统计信息。
package tag

import (
	"time"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TagSumming 表示标签聚合统计模型，对应 ClickHouse 中的 SummingMergeTree 表
// 该模型用于按分钟粒度聚合风险标签的命中次数，支持风险趋势分析和实时监控。
//
// 聚合维度:
//   - tenant: 租户，多租户隔离的首要分组维度
//   - minute: 按分钟对齐的时间窗口
//   - model:  目标模型类型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
//     标识标签由哪个模型的识别规则产出，与 TagRule.Model 取值一致
//   - dimension: 标签维度类型（如 "fpTcpClientSig"、"fpTcpServerSig"、"api"、"clientId"、"userId"）
//   - item:      标签维度类型对应的具体值（如指纹签名串、用户标识值）
//   - client_id / user_id: 命中记录的客户端 / 用户标识，供按标识细分统计（未细分时仅作为透传列）
//   - tags:   风险标签组合（去重排序后的标签数组）
//
// 聚合指标:
//   - cnt: 命中次数，SummingMergeTree 引擎会自动对相同主键的记录求和
//
// 表引擎特性:
//   - 使用 SummingMergeTree 引擎，自动合并相同排序键的行并累加数值列
//   - 按天分区，30 天保留窗口下活跃分区数有界，避免小时分区带来的 part 膨胀
//   - 设置 30 天 TTL，超期数据自动清理
//   - 使用 DoubleDelta 编码压缩时间列，ZSTD(3) 压缩其他列
type TagSumming struct {
	network.TagsMeta
	// Tenant 租户，多租户隔离字段，聚合时按租户分组
	Tenant string `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"tenant"`
	// Minute 聚合时间窗口的起始时间（分钟对齐），使用 DateTime64(6) 精度
	Minute time.Time `gorm:"type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"minute"`
	// Model 可打标模型键，标识标签由哪个模型的识别规则产出（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值来自 models.TaggableModelKey 子集
	Model models.TaggableModelKey `gorm:"type:String CODEC(ZSTD(3))" json:"model"`
	// Dimension 标签维度类型，标识标签命中的维度（如 "fpTcpClientSig"、"fpTcpServerSig"、"api"、
	// "clientId"、"userId"）
	Dimension models.Dimension `gorm:"type:String CODEC(ZSTD(3))" json:"dimension"`
	// Item 标签维度类型对应的具体值（如具体的指纹签名串、标识值）
	Item string `gorm:"type:String CODEC(ZSTD(3))" json:"item"`
	// ClientID 命中记录的客户端标识（anonymous 或提取值），
	// 供标签事件条件按客户端标识细分统计；聚合键的一部分
	ClientID string `gorm:"column:client_id;type:String CODEC(ZSTD(3))" json:"clientId"`
	// UserID 命中记录的用户标识（anonymous 或提取值），
	// 供标签事件条件按用户标识细分统计；聚合键的一部分
	UserID string `gorm:"column:user_id;type:String CODEC(ZSTD(3))" json:"userId"`
	// Cnt 命中次数，SummingMergeTree 引擎会自动对相同排序键的 cnt 值求和
	Cnt uint `gorm:"type:UInt32" json:"cnt"`
	// IDs 该聚合分组对应的原始记录 ID 列表（如 http_transports.id）。
	// 由物化视图 groupArray(id) 收集，SummingMergeTree 合并相同排序键行时拼接数组，
	// 恒满足 length(ids) == cnt；借此在聚合层保留与原始记录的追溯关系。
	IDs serializer.HexUUIDs `gorm:"type:Array(UUID)" json:"ids"`
}

// TableName 返回 TagSumming 对应的数据库表名。
func (m *TagSumming) TableName() string {
	return "tag_summings"
}
