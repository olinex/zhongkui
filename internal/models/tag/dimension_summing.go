// 本文件定义通用维度按天汇总模型，对应 ClickHouse 中的 dimension_summings 表。
package tag

import (
	"time"
	"zhongkuisec.com/zhongkui/internal/models"
)

// DimensionSumming 表示按天聚合的通用维度汇总模型，对应 ClickHouse 的 AggregatingMergeTree 表。
// 数据源为 tag_summings：按 租户 + 模型 + 维度 + 维度值 + 天 聚合命中次数与首末命中时间，
// 覆盖全部维度（当前为指纹签名与 API，未来新增维度无需改表），保留 180 天。
// 该模型不包含标签明细与原始记录 ID，只服务列表 / 汇总类只读查询，避免读取分钟级明细大表。
type DimensionSumming struct {
	// Tenant 租户，多租户隔离字段
	Tenant string `gorm:"column:tenant;type:LowCardinality(String)" json:"tenant"`
	// Model 可打标模型键，取值来自 models.TaggableModelKey 子集
	Model models.TaggableModelKey `gorm:"column:model;type:String" json:"model"`
	// Dimension 维度类型（如 fpTcpClientSig / fpTcpServerSig / api）
	Dimension models.Dimension `gorm:"column:dimension;type:String" json:"dimension"`
	// Item 维度取值（如指纹签名串、API 路径模板）
	Item string `gorm:"column:item;type:String" json:"item"`
	// Day 按天对齐的聚合桶
	Day time.Time `gorm:"column:day;type:Date" json:"day"`
	// Hits 当天该维度值的命中次数之和
	Hits uint64 `gorm:"column:hits;type:SimpleAggregateFunction(sum, UInt64)" json:"hits"`
	// FirstMinute 当天该维度值的首次命中时间（分钟精度）
	FirstMinute time.Time `gorm:"column:first_minute;type:SimpleAggregateFunction(min, DateTime64(6, 'UTC'))" json:"firstMinute"`
	// LastMinute 当天该维度值的最近命中时间（分钟精度）
	LastMinute time.Time `gorm:"column:last_minute;type:SimpleAggregateFunction(max, DateTime64(6, 'UTC'))" json:"lastMinute"`
}

// TableName 返回 DimensionSumming 对应的数据库表名。
func (m *DimensionSumming) TableName() string {
	return "dimension_summings"
}
