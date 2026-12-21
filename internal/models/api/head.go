package api

import (
	"time"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// HttpApiMetaHead 是 API 元信息在 PostgreSQL 中的 head 快照记录。
// head 只保存最新一份完整快照，是停机恢复时元信息的权威来源。
// 与 ClickHouse 历史批次模型 HttpApiMeta 列语义一致，仅存储类型不同。
type HttpApiMetaHead struct {
	// Batch 写入批号，标识同一次写入的数据批次
	Batch uint32 `gorm:"type:integer"`
	// Tenant 该 API 所属租户
	Tenant string `gorm:"type:varchar(64);uniqueIndex:uq_http_api_meta_head_tenant_protocol_id"`
	// Protocol 该 API 所属协议标识（http1 / http2）；与租户、id 组成唯一索引，
	// 使同一路径模板在两种协议下各有一条元信息
	Protocol models.Protocol `gorm:"type:varchar(16);uniqueIndex:uq_http_api_meta_head_tenant_protocol_id"`
	// ID 接口的唯一标识（UUID）；与租户、协议组成唯一索引，供标签统计按 id 点查元信息
	ID serializer.HexUUID `gorm:"type:uuid;uniqueIndex:uq_http_api_meta_head_tenant_protocol_id"`
	// Method HTTP 请求方法（如 GET、POST）
	Method models.HTTPMethod `gorm:"type:varchar(16)"`
	// Api 接口路径
	Api string `gorm:"type:text"`
	// Hits 命中次数
	Hits int64 `gorm:"type:bigint"`
	// StatusCodes 响应的状态码列表（JSON 数组）
	StatusCodes []int64 `gorm:"type:jsonb;serializer:json"`
	// CreateTime 记录首次创建时间
	CreateTime time.Time `gorm:"type:timestamptz"`
	// LastHitTime 最近一次命中时间
	LastHitTime time.Time `gorm:"type:timestamptz"`
}

// TableName 返回 HttpApiMetaHead 对应的数据库表名（PostgreSQL head 快照）。
func (m *HttpApiMetaHead) TableName() string {
	return "http_api_meta_head"
}

// HttpApiNodeHead 是 API 树节点在 PostgreSQL 中的 head 快照记录。
// head 只保存最新一份完整树，是停机恢复时重建 API 树的唯一权威来源。
// Variants 以 BYTEA 保存变体位图的原始字节（可能包含 0x00，不能用 TEXT）；
// Childs* 统计值以十进制大整数字符串保存（直接子节点数量以 BIGINT 保存）。
type HttpApiNodeHead struct {
	// Batch 写入批号，标识同一次写入的数据批次
	Batch uint32 `gorm:"type:integer"`
	// Tenant 节点所属租户：根节点为空字符串，租户节点及其后代为租户名
	Tenant string `gorm:"type:varchar(64)"`
	// ID 节点的唯一标识（UUID）
	ID serializer.HexUUID `gorm:"type:uuid"`
	// Parent 父节点的唯一标识（UUID）
	Parent serializer.HexUUID `gorm:"type:uuid"`
	// Sequence 前序遍历序号，用于按序还原树结构
	Sequence uint32 `gorm:"type:integer"`
	// NType 节点类型，取值来自枚举类 apiNodeType
	NType models.NodeType `gorm:"type:bigint"`
	// VType 节点值的类型，取值来自枚举类 apiValueType
	VType models.ValueType `gorm:"type:bigint"`
	// Key 节点键名（路径分段）
	Key string `gorm:"type:text"`
	// Depth 节点在树中的深度
	Depth int64 `gorm:"type:bigint"`
	// ChildsCount 直接子节点的数量；快照写入时按内存树计算并固化，
	// 为 0 即叶子节点
	ChildsCount int64 `gorm:"type:bigint"`
	// Hits 节点命中次数
	Hits int64 `gorm:"type:bigint"`
	// Variants 该节点的变体位图原始字节
	Variants []byte `gorm:"type:bytea"`
	// CreateTime 节点首次创建时间
	CreateTime time.Time `gorm:"type:timestamptz"`
	// LastHitTime 节点最近一次命中时间
	LastHitTime time.Time `gorm:"type:timestamptz"`
	// ChildsPopularityN 子节点热度统计的样本数
	ChildsPopularityN string `gorm:"type:text"`
	// ChildsPopularityLineSum 子节点热度统计的线性和
	ChildsPopularityLineSum string `gorm:"type:text"`
	// ChildsPopularitySquareSum 子节点热度统计的平方和
	ChildsPopularitySquareSum string `gorm:"type:text"`
	// ChildsDispersionN 子节点离散度统计的样本数
	ChildsDispersionN string `gorm:"type:text"`
	// ChildsDispersionLineSum 子节点离散度统计的线性和
	ChildsDispersionLineSum string `gorm:"type:text"`
	// ChildsDispersionSquareSum 子节点离散度统计的平方和
	ChildsDispersionSquareSum string `gorm:"type:text"`
	// ChildsConcentrationN 子节点集中度统计的样本数
	ChildsConcentrationN string `gorm:"type:text"`
	// ChildsConcentrationLineSum 子节点集中度统计的线性和
	ChildsConcentrationLineSum string `gorm:"type:text"`
	// ChildsConcentrationSquareSum 子节点集中度统计的平方和
	ChildsConcentrationSquareSum string `gorm:"type:text"`
}

// TableName 返回 HttpApiNodeHead 对应的数据库表名（PostgreSQL head 快照）。
func (m *HttpApiNodeHead) TableName() string {
	return "http_api_nodes_head"
}

// HttpApiMetaHeadStaging 是 HttpApiMetaHead 的写入缓冲区，结构与 head 完全一致。
// 学习流程先清空本表并写入完整快照，再与 head 交换表名，读者永远看不到写了一半的快照。
// 该类型用于 migrate check 的结构声明，运行期写入复用 HttpApiMetaHead 记录。
type HttpApiMetaHeadStaging struct {
	HttpApiMetaHead
}

// TableName 返回 HttpApiMetaHeadStaging 对应的数据库表名（head 写入缓冲区）。
func (m *HttpApiMetaHeadStaging) TableName() string {
	return "http_api_meta_head_staging"
}

// HttpApiNodeHeadStaging 是 HttpApiNodeHead 的写入缓冲区，结构与 head 完全一致。
// 学习流程先清空本表并写入完整树，再与 head 交换表名，读者永远看不到写了一半的树。
// 该类型用于 migrate check 的结构声明，运行期写入复用 HttpApiNodeHead 记录。
type HttpApiNodeHeadStaging struct {
	HttpApiNodeHead
}

// TableName 返回 HttpApiNodeHeadStaging 对应的数据库表名（head 写入缓冲区）。
func (m *HttpApiNodeHeadStaging) TableName() string {
	return "http_api_nodes_head_staging"
}
