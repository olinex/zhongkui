// 本文件承载 L3 定性判定服务的运行口径：抽样条数、批大小、上下文上限与可解读样本门槛
// 全部属于判定成本与读数口径，由调度任务的载荷静态声明并随任务传入，本包不持有任何缺省值，
// 保证同一窗口的重算结果可复现（与 L2 聚合的统计口径同一处理方式）。
package feedbackloop

// JudgeParams 是单次定性判定的运行口径，由调用方从任务载荷解析后传入。
// 全部取值必须为正整数，缺省值与取值范围由任务载荷的 default / binding 标签声明。
type JudgeParams struct {
	// SampleSize 单指标单租户的主样本抽样条数（有标签请求 / 无标签请求 / 事件 / API 归属）。
	SampleSize int
	// BatchSize 单次模型调用的样本条数上限：一次 Generate 最多判定这么多条样本。
	BatchSize int
	// MinSamples 指标可解读的最小有效样本量：低于该值时快照状态为 insufficient_data。
	MinSamples int
	// MaxTenants 单次任务最多抽样的租户数：按窗口内 L1 受检量降序取前若干，控制模型调用成本。
	MaxTenants int
	// ContextSampleSize 规则 / 标签对 / API 元信息等上下文型样本集的抽样条数。
	ContextSampleSize int
	// RuleContextLimit 漏判候选提示词里附带的启用标签规则最大条数。
	RuleContextLimit int
	// APIContextLimit 漏判候选提示词里附带的 API 元信息最大条数。
	APIContextLimit int
	// RegoLimit 规则源码进提示词时的截断长度：完整 Rego 过长且对判定意图帮助有限。
	RegoLimit int
	// TagRulesLimit 标签来源 JSON 进提示词时的截断长度。
	TagRulesLimit int
	// HitLimit 单条事件命中明细进提示词时的最大条数。
	HitLimit int
}

// SetModelLabel 设置定性判定所用对话模型的展示标识，写入快照 detail 供追溯。
func (s *JudgeService) SetModelLabel(label string) {
	if s == nil {
		return
	}
	s.modelLabel = label
}
