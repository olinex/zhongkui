// 本文件声明报告模块的类型与契约：任务类型与执行参数、领域错误哨兵、计划输入的载体结构、运行记录
// 清理契约（单批上限、对象与会话删除接口与清理结果），以及运行期调用 Web API 的端点契约。
package report

import (
	"context"
	"encoding/json"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// defaultCleanupPerPlanLimit 是清理流程单次为每个计划处理的运行记录默认上限。
const defaultCleanupPerPlanLimit = 200

// 报告计划的调度参数常量。
const (
	// TaskHandler 报告计划实际投递的 asynq 任务类型，取值统一由 domain/jobs 声明
	TaskHandler = jobs.PeriodicReportPlanRun
)

// 报告生成任务的执行参数常量。
const (
	// RunQueue 报告生成任务投递的队列名称
	RunQueue = "default"
	// RunTimeout 单次报告生成任务的执行超时时间
	RunTimeout = 30 * time.Minute
	// RunMaxRetry 单次报告生成任务的最大重试次数
	RunMaxRetry = 0
	// RunRetention 报告生成任务在 asynq 中的保留时长
	RunRetention = 168 * time.Hour
)

// 报告领域层的错误哨兵，供上层 errors.Is 判断。
var (
	// ErrPlanNotFound 报告计划不存在或不属于给定租户
	ErrPlanNotFound = errors.New("periodic-report: plan not found")
	// ErrRunNotFound 报告运行记录不存在或不属于给定租户
	ErrRunNotFound = errors.New("periodic-report: run not found")
	// ErrSkillNotEligible 技能不满足周期执行资格（非自定义、停用、不可周期执行、固定参数缺少
	// 合法时间窗口或输入字段缺少唯一 nowTime）
	ErrSkillNotEligible = errors.New("periodic-report: skill is not eligible for periodic report")
	// ErrScheduleInvalid cron 表达式无法解析
	ErrScheduleInvalid = errors.New("periodic-report: invalid cron schedule")
	// ErrInputMissing 技能必填输入缺失
	ErrInputMissing = errors.New("periodic-report: missing required skill input")
	// ErrInputInvalid 计划偏置输入不合法：键不在技能固定参数与输入字段范围内、覆盖 nowTime 或值
	// 的 JSON 类型与技能字段不一致
	ErrInputInvalid = errors.New("periodic-report: invalid skill input value")
	// ErrNextRunAtChanged 分发器推进 next_run_at 的 CAS 未命中（已被其它实例推进）
	ErrNextRunAtChanged = errors.New("periodic-report: next run time has changed")
)

// PlanInput 是创建或更新报告计划时的输入内容，字段的必填、长度与格式约束由视图层 binding
// 统一负责，本类型只承载已校验的值。
type PlanInput struct {
	// Name 报告计划名称
	Name string
	// Description 报告计划说明
	Description string
	// SkillID 计划使用的技能 ID（agent_skills.id）
	SkillID uint
	// CronSpec 计划执行的 cron 表达式
	CronSpec string
	// InputValues 技能输入字段的实参（键为字段名），值保留原始 JSON 类型（数字/布尔/字符串/
	// 对象/数组），既可作为输入字段偏置，也可覆盖同名固定参数
	InputValues map[string]json.RawMessage
	// RetentionDays 报告保留天数，由调用方（视图层或命令层）完成默认值填充与范围校验后传入
	RetentionDays int
	// ExpiresAt 计划失效时间，nil 表示长期有效
	ExpiresAt *time.Time
}

// ObjectRemover 抽象报告对象存储的删除能力，生产实现为 *s3.ObjectCache。
type ObjectRemover interface {
	// Remove 删除指定对象键对应的报告对象；cryptoKey 须与写入时一致。
	Remove(ctx context.Context, objectKey string, cryptoKey []byte) error
}

// SessionRemover 抽象报告运行会话的删除能力，生产实现为 *session.Store。报告每次运行使用
// 独立会话，运行记录按保留天数清理时须一并删除其会话，避免会话与消息无限累积。
type SessionRemover interface {
	// DeleteSession 删除指定租户与属主下的会话及其从属数据。
	DeleteSession(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID) error
}

// CleanupResult 是一次清理流程的累计结果。
type CleanupResult struct {
	// ExpiredPlans 被自动停用的到期计划数
	ExpiredPlans int
	// RemovedObjects 被删除的报告对象数
	RemovedObjects int
	// RemovedRuns 被软删除的运行记录数
	RemovedRuns int
}

// Endpoint 描述报告运行期调用 Web API 所需的内部端点参数。
//
// 无人值守的报告生成需要以计划属主的访问密钥签名调用 Web API；调用地址与租户请求头名来自
// HTTP 层配置（api.internalBaseURL / api.tenant.headerName）。这两个值以端点契约的形式传入：
// 领域与消费侧只依赖本结构，由装配层从 HTTP 层配置提取后注入，不 import HTTP 层的配置包。
type Endpoint struct {
	// BaseURL 是 Web API 的内部基地址（含协议与端口），自动调用据此拼接路径。
	BaseURL string
	// TenantHeader 是租户请求头名；无人值守调用必须携带该头并取计划租户，
	// 否则服务端回落 default，导致 RBAC 拒绝或跨租户读写。
	TenantHeader string
}
