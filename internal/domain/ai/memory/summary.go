// 本文件承载会话主题与上下文占用的纯函数：据首个用户问题生成会话短主题的兜底、从模型响应取用量，
// 以及压缩后上下文占用的即时估算（EstimatedCompactedTokens 及其按模型用量、按字节折算两条路径）。

package memory

import (
	"math"
	"strings"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models/ai"
)

// responseUsage 从一条模型响应帧（非流式整帧或流式任一帧）取回 token 用量：响应元信息缺失或
// 未携带用量时返回 nil。
func responseUsage(msg *schema.Message) *schema.TokenUsage {
	if msg == nil || msg.ResponseMeta == nil {
		return nil
	}
	return msg.ResponseMeta.Usage
}

// SessionTopicFallback 是会话主题生成失败时的兜底：把首个用户问题按 SessionTopicByteLimit 截断
// 作为主题，保证会话在任何情况下都有一个可辨识的标题。
func SessionTopicFallback(query string) string {
	return contract.TruncateBytes(strings.TrimSpace(query), SessionTopicByteLimit)
}

// EstimatedCompactedTokens 估算一次压缩后会话的上下文占用：优先取摘要模型用量算出的估值
// （见 EstimatedTokensAfter），用量缺失或该估值不合理时回落为按字节折算的估值（见
// EstimatedTokensByBytes），使压缩完成即刻总有可展示的占用估算。bytesPerToken 为「字节 → token」
// 折算比（由 byteRatio 按真实用量校准，非正数时取默认经验比）。两者都无解时返回 0，
// 调用方据此不携带 TokensAfter，回落为等待真实测量回填。
func EstimatedCompactedTokens(before int, usage *schema.TokenUsage, evicted []*ai.AgentMessage, summary string, perMessageByteLimit int, bytesPerToken float64) int {
	if after := EstimatedTokensAfter(before, usage); after > 0 {
		return after
	}
	return EstimatedTokensByBytes(before, evicted, summary, perMessageByteLimit, bytesPerToken)
}

// EstimatedTokensByBytes 在没有可用的摘要模型用量时按字节折算压缩后占用：压缩前占用加上「新摘要 −
// 被折叠内容」的字节差（按 bytesPerToken 折算成 token；非正数时取默认经验比）。被折叠内容的字节数
// 取 buildMessageTranscript 的产物长度——即摘要提示词中真正呈现的那份文本（单条按 perMessageByteLimit
// 截断），与实际入参口径一致。新摘要替换的是「旧摘要 + 被折叠内容」，此处只减被折叠内容，故该估值
// 偏保守（偏高）。压缩前占用为 0（无基线）或折算结果不构成缩减（≤0 或 ≥压缩前占用）时返回 0，
// 不给出无意义的估值。
func EstimatedTokensByBytes(before int, evicted []*ai.AgentMessage, summary string, perMessageByteLimit int, bytesPerToken float64) int {
	if before <= 0 {
		return 0
	}
	ratio := bytesPerToken
	if ratio <= 0 {
		ratio = approxBytesPerToken
	}
	folded := messageTranscriptBytes(evicted, perMessageByteLimit)
	after := before + int(math.Round(float64(len(summary)-folded)/ratio))
	if after <= 0 || after >= before {
		return 0
	}
	return after
}

// EstimatedTokensAfter 依据摘要调用的真实用量估算压缩后的上下文占用：压缩前占用减去交给摘要
// 模型的 prompt tokens（即被折叠内容在提示词中的占用），再加上 completion tokens（新摘要自身）。
// 该值只是估算——摘要提示词的系统提示与逐条截断都会引入偏差——故仅用于压缩完成后立即展示；
// 后续生成由供应商测得的真实 prompt tokens 到达后由前端校准为精确值。
//
// 估算只在输入可信且结果合理时给出，否则返回 0（调用方据此改用字节折算的估值，见
// EstimatedCompactedTokens）：压缩前占用必须为正——为 0 时本就没有可用的基线（如会话最近一条助手
// 消息被取消 / 失败，从未记下用量），此时公式会因「新摘要 completion 大于摘要 prompt」而得出比压缩前
// 更大的无意义正值；且估算结果必须为正、必须严格小于压缩前占用——压缩不可能抬高占用，凡不满足者一律
// 视为估算失效。
func EstimatedTokensAfter(before int, usage *schema.TokenUsage) int {
	if usage == nil || before <= 0 {
		return 0
	}
	after := before - usage.PromptTokens + usage.CompletionTokens
	if after <= 0 || after >= before {
		return 0
	}
	return after
}
