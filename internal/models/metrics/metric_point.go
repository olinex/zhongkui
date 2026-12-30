// Package metrics 提供 OTLP 指标接收端的持久化模型。本文件定义指标明细表
// （otel_metric_points）的一行：OTLP 接收端解析出的一个数据点。
//
// 该表位于 raw 库（ClickHouse），只由 `zki run otel` 接收端写入、由管理端「指标序列」只读查询；
// 列类型必须与迁移声明逐列一致，否则 migrate check 会把模型与结构判为漂移。
package metrics

import (
	// 标准库
	"time"
)

// MetricPoint 表示指标明细表 otel_metric_points 的一行数据点。
type MetricPoint struct {
	// Tenant 指标所属租户，平台级指标为空串。
	Tenant string `gorm:"column:tenant;type:LowCardinality(String)"`
	// ServiceName 进程角色，如 web / worker / grpc / capture。
	ServiceName string `gorm:"column:service_name;type:LowCardinality(String)"`
	// Scope 产生指标的 instrumentation scope 名称。
	Scope string `gorm:"column:scope;type:LowCardinality(String)"`
	// MetricName 指标名。
	MetricName string `gorm:"column:metric_name;type:LowCardinality(String)"`
	// MetricType 指标类型，取值为 counter / gauge / histogram。
	MetricType string `gorm:"column:metric_type;type:LowCardinality(String)"`
	// Unit 指标单位。
	Unit string `gorm:"column:unit;type:LowCardinality(String)"`
	// Attributes 属性集合的 JSON 对象字符串。
	Attributes string `gorm:"column:attributes;type:String"`
	// Timestamp 数据点的记录时间。
	Timestamp time.Time `gorm:"column:timestamp;type:DateTime64(6, 'UTC')"`
	// Value counter / gauge 的值，histogram 取样本总和。
	Value float64 `gorm:"column:value;type:Float64"`
	// ValueCount histogram 的样本计数，非 histogram 为 0。
	ValueCount uint64 `gorm:"column:value_count;type:UInt64"`
	// ValueSum histogram 的样本总和，非 histogram 为 0。
	ValueSum float64 `gorm:"column:value_sum;type:Float64"`
	// BucketCounts histogram 各桶的计数，非 histogram 为空切片。
	// 必须显式声明 ClickHouse 数组列类型：gorm 无法从 Go 切片推断列类型，会退化为
	// 「关联关系」解析并报 unsupported data type，导致整表写入中断。
	BucketCounts []uint64 `gorm:"column:bucket_counts;type:Array(UInt64)"`
	// ExplicitBounds histogram 各桶的上界，非 histogram 为空切片。
	ExplicitBounds []float64 `gorm:"column:explicit_bounds;type:Array(Float64)"`
	// CreatedAt 记录写入时间。
	CreatedAt time.Time `gorm:"column:created_at;type:DateTime64(6, 'UTC')"`
}

// TableName 返回 MetricPoint 对应的数据库表名。
func (m *MetricPoint) TableName() string {
	return "otel_metric_points"
}
