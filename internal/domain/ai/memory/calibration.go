// 本文件维护「字节 → token」折算比的在线校准：摘要模型回传真实 completion tokens 时，按「摘要
// 字节数 / 该摘要的 token 数」更新折算比，供之后没有用量的压缩按字节折算压缩后占用。采样结果带
// 明确原因返回给调用方，用于指标分类与日志记录。

package memory

import "sync"

const (
	// byteRatioSampleMinBytes 参与校准的最小摘要字节数：样本过短时取整误差会把比值推偏
	byteRatioSampleMinBytes = 48
	// byteRatioMin 与 byteRatioMax 是校准结果（字节 / token）的取值下界与上界，越界样本直接丢弃，
	// 避免个别异常用量把折算比推到离谱区间
	byteRatioMin = 1.0
	byteRatioMax = 8.0
	// byteRatioSmoothing 是指数平滑中新样本的权重：首个样本直接采用，之后逐步靠拢，避免单次抖动
	byteRatioSmoothing = 0.3
)

// 采样结果原因的取值：同时作为指标 memory.summary.byte_ratio_samples_total 的 result 维度取值，
// 调用方据此区分「正常采纳」与各类丢弃原因（统计口径见调用方日志与指标）。
const (
	// byteRatioResultAdopted 样本被采纳为校准依据
	byteRatioResultAdopted = "adopted"
	// byteRatioResultTooShort 摘要过短，取整误差会推偏比值
	byteRatioResultTooShort = "tooShort"
	// byteRatioResultNoUsage 摘要模型没有回传 completion tokens
	byteRatioResultNoUsage = "noUsage"
	// byteRatioResultTruncated 摘要被 session.maxContextBytes 截断，字节数与 token 数不再对应
	byteRatioResultTruncated = "truncated"
	// byteRatioResultBelowMin 折算比低于下界（UTF-8 文本的 token 数不会超过字节数，通常意味着
	// 用量字段取成了 total tokens 或累计值）
	byteRatioResultBelowMin = "belowMin"
	// byteRatioResultAboveMax 折算比高于上界（通常意味着字节数与 token 数不是同一份文本，例如把
	// prompt 字节算进了摘要，或 completion tokens 被少报）
	byteRatioResultAboveMax = "aboveMax"
)

// byteRatioSample 是一次折算采样的结果：调用方据此记录指标与日志。Reason 恒为上述原因之一；
// Ratio 仅在样本可计算时为正（过短与无用量为 0）。
type byteRatioSample struct {
	// Adopted 样本是否被采纳为校准依据
	Adopted bool
	// Reason 采样结果原因（adopted / tooShort / noUsage / truncated / belowMin / aboveMax）
	Reason string
	// Ratio 本次样本的「字节 / token」比值（不可计算时为 0）
	Ratio float64
	// SampleBytes 本次样本的摘要字节数
	SampleBytes int
	// CompletionTokens 本次样本的 completion tokens
	CompletionTokens int
}

// byteRatio 维护「字节 → token」折算比的在线校准结果：默认取 approxBytesPerToken，摘要模型回传
// 真实 completion tokens 后按样本更新。只服务压缩后占用的即时估算（展示用），不做持久化——进程
// 重启后回到默认比，由后续摘要调用重新校准。并发安全。
type byteRatio struct {
	mu sync.Mutex
	// current 当前折算比（字节 / token）
	current float64
	// samples 已采纳的真实样本数
	samples int
}

// newByteRatio 返回以默认经验比初始化的折算器。
func newByteRatio() *byteRatio {
	return &byteRatio{current: approxBytesPerToken}
}

// bytesPerToken 返回当前折算比（字节 / token）。
func (r *byteRatio) bytesPerToken() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current
}

// samplesCount 返回已采纳的真实样本数：调用方据此判断校准结果的置信度。
func (r *byteRatio) samplesCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.samples
}

// observe 用一次真实用量校准折算比：sampleBytes 为摘要文本字节数，completionTokens 为摘要消耗的
// completion tokens，truncated 表示摘要已被 session.maxContextBytes 截断（此时字节数与 token 数
// 不再对应）。无论是否采纳都返回带原因的采样结果，供调用方分类记录指标与日志；过短、无用量与
// 越界的样本不改变已有校准结果。
func (r *byteRatio) observe(sampleBytes, completionTokens int, truncated bool) byteRatioSample {
	sample := byteRatioSample{SampleBytes: sampleBytes, CompletionTokens: completionTokens}
	switch {
	case truncated:
		sample.Reason = byteRatioResultTruncated
		return sample
	case sampleBytes < byteRatioSampleMinBytes:
		sample.Reason = byteRatioResultTooShort
		return sample
	case completionTokens <= 0:
		sample.Reason = byteRatioResultNoUsage
		return sample
	}
	ratio := float64(sampleBytes) / float64(completionTokens)
	sample.Ratio = ratio
	if ratio < byteRatioMin {
		sample.Reason = byteRatioResultBelowMin
		return sample
	}
	if ratio > byteRatioMax {
		sample.Reason = byteRatioResultAboveMax
		return sample
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.samples == 0 {
		r.current = ratio
	} else {
		r.current += (ratio - r.current) * byteRatioSmoothing
	}
	r.samples++
	sample.Adopted = true
	sample.Reason = byteRatioResultAdopted
	return sample
}
