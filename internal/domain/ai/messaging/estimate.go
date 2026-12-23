// 本文件按消息粒度估算送入模型的 token 占用：上下文容量判定与组装后的容量校验共用同一口径，
// 避免两处各写一套估算规则。

package messaging

import (
	"github.com/cloudwego/eino/adk"

	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// EstimateTokens 估算一条消息在模型输入中占用的 token 数：正文、思考过程、工具调用的名称与参数
// 一并计入（这些都是随消息下发给模型的内容）。工具结果已包含在 Text 的文本里，不重复计数。
// 估算口径统一取 llm.EstimateTokens；nil 消息与未知类型返回 0。
func EstimateTokens[M adk.MessageType](msg M) int {
	total := llm.EstimateTokens(Text(msg))
	total += llm.EstimateTokens(ReasoningText(msg))
	for _, call := range ToolCalls(msg) {
		total += llm.EstimateTokens(call.Name)
		total += llm.EstimateTokens(call.Args)
	}
	return total
}

// EstimateMessagesTokens 估算一组消息的 token 合计，空切片返回 0。
func EstimateMessagesTokens[M adk.MessageType](msgs []M) int {
	total := 0
	for _, msg := range msgs {
		total += EstimateTokens(msg)
	}
	return total
}
