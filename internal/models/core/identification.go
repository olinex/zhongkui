// Package core 提供平台核心领域的持久化模型。本文件定义识别反馈闭环的两张表模型：
// 反馈（IdentificationFeedback）与指标窗口快照（IdentificationMetricRollup），
// 分别对应「人工 / 自动复核结论 → 周期聚合指标快照」的两个阶段。
//
// 两张表逐行携带 tenant_name：空字符串表示平台级数据（全局快照学习等无租户归属的识别结果），
// 非空表示该行只属于该租户，读写路径均以该列强制隔离。
// 建表语句见 internal/migrations/core/001_init.sql。
package core

import (
	// 标准库
	"time"

	// 第三方
	"gorm.io/datatypes"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// IdentificationFeedback 表示一条识别反馈：某操作人对某个识别主体的一次复核结论。
// 反馈同时记录两组主体：相关主体是识别结果所在的数据记录（传输 / 标签事件记录 / API 元信息），
// 目标主体是被评估的规则或元信息（标签规则 / 标签事件规则 / API 元信息）。
// 反馈按（租户, 域, 相关主体标识, 目标主体标识, 操作人账号 UUID）唯一，重复提交覆盖判定、来源与原因，
// 避免同一复核被重复计入反馈量；域与判定取值由 internal/domain/feedbackloop 的 Domain* / Verdict* 常量约束。
type IdentificationFeedback struct {
	database.BaseModel

	// TenantName 反馈归属租户，空字符串表示平台级识别结果的复核
	TenantName string `json:"tenantName" gorm:"column:tenant_name;type:VARCHAR(32)"`
	// Domain 识别域（tag / risk / api）
	Domain models.IdentificationDomain `json:"domain" gorm:"column:domain;type:VARCHAR(16)"`
	// Verdict 复核结论（correct / wrong）
	Verdict models.IdentificationVerdict `json:"verdict" gorm:"column:verdict;type:VARCHAR(16)"`
	// Source 反馈来源（manual 人工 / auto 自动），空输入按 manual 落库
	Source models.IdentificationFeedbackSource `json:"source" gorm:"column:source;type:VARCHAR(16)"`
	// RelatedModel 相关主体记录模型键（标签域为传输记录模型、风险域为标签事件记录模型），
	// API 域为 none（不按模型区分）。
	// 类型 IdentificationRelatedModelKey 及其全部预定义取值声明在 models 父包，本层按常量引用，不自行拼写模型键。
	RelatedModel models.IdentificationRelatedModelKey `json:"relatedModel" gorm:"column:related_model;type:VARCHAR(128)"`
	// RelatedID 相关主体标识（流量 UID / 事件 ID / API 标识），即识别结果所在的数据记录
	RelatedID string `json:"relatedID" gorm:"column:related_id;type:VARCHAR(64)"`
	// RelatedRef 相关主体的人可读描述，用于列表展示与人工核对
	RelatedRef string `json:"relatedRef" gorm:"column:related_ref;type:VARCHAR(256)"`
	// TargetModel 目标主体模型键：标签域为标签规则（tag.TagRule）、风险域为标签事件规则
	// （tag.TagEventRule）、API 域为 API 元信息（api.HttpApiMeta）；取值空间为识别反馈目标主体子集
	// （models.IdentificationTargetModelKey），与规则作用的数据模型（可打标模型）无关。
	TargetModel models.IdentificationTargetModelKey `json:"targetModel" gorm:"column:target_model;type:VARCHAR(128)"`
	// TargetID 目标主体标识（标签规则 ID / 标签事件规则 ID / API 标识）
	TargetID string `json:"targetID" gorm:"column:target_id;type:VARCHAR(64)"`
	// TargetRef 目标主体的人可读描述，用于列表展示与人工核对
	TargetRef string `json:"targetRef" gorm:"column:target_ref;type:VARCHAR(256)"`
	// Context 域内上下文（JSON 对象），承载仅在单个识别域有意义的字段，如 api 域的 protocol
	Context datatypes.JSON `json:"context" gorm:"column:context;type:JSONB;not null;default:'{}'"`
	// Reason 判定原因，由提交人填写
	Reason string `json:"reason" gorm:"column:reason;type:VARCHAR(512)"`
	// OperatorUnionID 提交反馈的操作人账号 UUID（users.union_id）
	OperatorUnionID serializer.HexUUID `json:"operatorUnionID" gorm:"column:operator_union_id;type:UUID;not null"`
	// Operator 提交反馈的操作人，按 OperatorUnionID 关联 users（只读关联，列表经 Preload 读取昵称）
	Operator *User `json:"-" gorm:"foreignKey:OperatorUnionID;references:UnionID"`
}

// TableName 返回 IdentificationFeedback 对应的数据库表名。
func (m *IdentificationFeedback) TableName() string {
	return "identification_feedbacks"
}

// IdentificationMetricRollup 表示一个聚合窗口内某租户某识别域某个指标的一行快照：
// 由 L1 埋点（raw 库 otel_metric_points）、识别反馈与规则配置（core 库）按窗口聚合而成，
// 是 L2 趋势层的唯一落库形态。
//
// 同一（租户, 域, 层, 指标, 窗口）重复聚合时按唯一索引 upsert 覆盖指标值，
// 因此快照是幂等的当前结论而非追加日志。Value 承载指标主值（比率 / 分位 / 索引 / 计数），
// P10 / P50 / P90 承载分位口径，Numerator / Denominator 保留参与计算的原始量；
// 可空数值列在无数据时为 NULL（Go 侧用指针区分「0」与「无数据」）。
type IdentificationMetricRollup struct {
	database.BaseModel

	// TenantName 快照归属租户，空字符串表示平台级
	TenantName string `json:"tenantName" gorm:"column:tenant_name;type:VARCHAR(32)"`
	// Domain 识别域（tag / risk / api）
	Domain models.IdentificationDomain `json:"domain" gorm:"column:domain;type:VARCHAR(16)"`
	// Layer 指标分层，取值来自枚举类 identificationMetricLayer（base / trend / qualitative）
	Layer models.IdentificationMetricLayer `json:"layer" gorm:"column:layer;type:VARCHAR(16)"`
	// MetricKey 指标键，取值来自枚举类 identificationMetricKey（由指标注册表派生）
	MetricKey models.IdentificationMetricKey `json:"metricKey" gorm:"column:metric_key;type:VARCHAR(128)"`
	// WindowStart 聚合窗口起点（含），UTC
	WindowStart time.Time `json:"windowStart" gorm:"column:window_start;type:TIMESTAMPTZ"`
	// WindowEnd 聚合窗口终点（不含），UTC
	WindowEnd time.Time `json:"windowEnd" gorm:"column:window_end;type:TIMESTAMPTZ"`
	// Value 指标主值（比率 / 分位 / 索引 / 计数），无数据源时为 NULL
	Value *float64 `json:"value" gorm:"column:value;type:DOUBLE PRECISION"`
	// P10 分位口径：层内分位跨层取中位后的 P10，非分位指标为 NULL
	P10 *float64 `json:"p10" gorm:"column:p10;type:DOUBLE PRECISION"`
	// P50 分位口径：层内分位跨层取中位后的 P50（中位），非分位指标为 NULL
	P50 *float64 `json:"p50" gorm:"column:p50;type:DOUBLE PRECISION"`
	// P90 分位口径：层内分位跨层取中位后的 P90，非分位指标为 NULL
	P90 *float64 `json:"p90" gorm:"column:p90;type:DOUBLE PRECISION"`
	// Numerator 比率型指标的分子（如命中量、正确反馈数），保留原始量供口径复核
	Numerator *float64 `json:"numerator" gorm:"column:numerator;type:DOUBLE PRECISION"`
	// Denominator 比率型指标的分母（如受检量、全部反馈数），保留原始量供口径复核
	Denominator *float64 `json:"denominator" gorm:"column:denominator;type:DOUBLE PRECISION"`
	// SampleSize 参与本次聚合的样本量
	SampleSize int64 `json:"sampleSize" gorm:"column:sample_size;type:BIGINT"`
	// StrataCount 参与聚合的分层数（模型 / 规则 / 协议），不分层指标为 1
	StrataCount int `json:"strataCount" gorm:"column:strata_count;type:INTEGER"`
	// Status 快照状态，取值来自枚举类 identificationMetricRollupStatus
	Status models.IdentificationMetricRollupStatus `json:"status" gorm:"column:status;type:VARCHAR(24)"`
	// DeltaRatio 相邻窗口变化率
	DeltaRatio *float64 `json:"deltaRatio" gorm:"column:delta_ratio;type:DOUBLE PRECISION"`
	// RollingMean7d 最近 7 天的滚动均值
	RollingMean7d *float64 `json:"rollingMean7d" gorm:"column:rolling_mean_7d;type:DOUBLE PRECISION"`
	// Slope7d 最近 7 天按天最小二乘斜率（每日变化量）
	Slope7d *float64 `json:"slope7d" gorm:"column:slope_7d;type:DOUBLE PRECISION"`
	// Zscore28d 相对 28 日基线（不含本窗口）的 z 分数
	Zscore28d *float64 `json:"zscore28d" gorm:"column:zscore_28d;type:DOUBLE PRECISION"`
	// Detail 指标附加信息（Wilson 区间、按原因的跳过计数等），无附加信息为 {}
	Detail datatypes.JSON `json:"detail" gorm:"column:detail;type:JSONB;not null;default:'{}'"`
	// GeneratedAt 快照生成时间，重复聚合同一窗口时刷新
	GeneratedAt time.Time `json:"generatedAt" gorm:"column:generated_at;type:TIMESTAMPTZ"`
}

// TableName 返回 IdentificationMetricRollup 对应的数据库表名。
func (m *IdentificationMetricRollup) TableName() string {
	return "identification_metric_rollups"
}
