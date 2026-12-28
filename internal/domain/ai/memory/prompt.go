// Package memory 是 Agent 的长期记忆与上下文压缩域：记忆写入（规范化、精确去重、语义合并）、
// 向量 + 关键词两路召回、滚动摘要、流式上下文压缩与会话主题生成。
//
// 隔离维度固定为「租户 + 属主用户 + Agent 类型 + 来源会话」，跨用户或跨会话互不检索；无会话
// 运行既不读也不写。压缩只折叠上下文前缀，不删除消息，并在同一事务内追加压缩检查点。
package memory

import (
	"context"
	"strings"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// 本文件集中声明滚动摘要与长期记忆抽取的提示词模板：消息清单由模板循环渲染，单条正文只作为
// 变量注入，不在调用处拼接字符串。

// memoryTranscriptTemplate 是「role: content」消息清单模板，供摘要与记忆抽取复用。
const memoryTranscriptTemplate = `{{range .Messages}}{{.Role}}: {{.Content}}
{{end}}`

// memorySummaryPromptTemplate 是滚动摘要请求的用户消息模板：先给出既有摘要（无则标注（无）），
// 再逐条列出被挤出消息。
const memorySummaryPromptTemplate = `既有摘要：
{{if .Existing}}{{.Existing}}{{else}}（无）{{end}}

需并入摘要的新消息：
{{range .Messages}}{{.Role}}: {{.Content}}
{{end}}`

// summarySystemPromptTemplate 是滚动摘要系统提示的组装模板：管理员可编辑正文在前，代码侧的
// 输出格式控制段追加在后。
const summarySystemPromptTemplate = `{{.Base}}

## 输出格式
- 只输出更新后的摘要正文，不加「摘要：」这类前缀，不加引号，不使用标题或代码块。
- 单段连续文本即可；需要分点时用短横线列表，每条一句。
- 不解释处理过程，不复述被折叠的原文，不输出未在对话中出现的事实。`

// topicSystemPromptTemplate 是会话主题系统提示的组装模板：管理员可编辑正文在前，代码侧的
// 输出格式控制段追加在后。
const topicSystemPromptTemplate = `{{.Base}}

## 输出格式
- 只输出一行标题文本，不加引号、前缀与行尾标点，不换行，不使用代码块。
- 标题须具体并忠于首个提问的事实，不要泛化成「一次对话」这类空泛表述。`

// extractSystemPromptTemplate 是记忆抽取系统提示的组装模板：管理员可编辑正文在前，代码侧的
// 示例段、冲突处理段与输出前自检段追加在后。
const extractSystemPromptTemplate = `{{.Base}}

## 示例
{{.FewShot}}

{{.ConflictHint}}

{{.SelfCheck}}`

// extractFewShot 是记忆抽取的示例段：同时示意有记忆与无记忆两种输出形态。
const extractFewShot = `示例：
{"memories":[{"kind":"preference","title":"输出语言","content":"用户要求所有回答使用中文"},{"kind":"decision","title":"标签方案","content":"该租户决定先按端口维度建标签规则再补协议维度"}]}
无值得记忆的内容时：
{"memories":[]}`

// extractConflictHint 是记忆抽取的冲突处理段：矛盾事实只保留较新陈述，避免写入自相矛盾的记忆。
const extractConflictHint = `冲突处理：
- 对话中前后事实互相矛盾时，保留较新的陈述，并在正文中注明此前存在不同说法；
- 不要把互相矛盾的两种说法各写一条记忆，避免后续检索到自相矛盾的内容。`

// extractSelfCheckHint 是记忆抽取的输出前自检段。
const extractSelfCheckHint = `输出前自检（任一项不满足则先修正再输出）：
- 是否为唯一一个 JSON 对象，且只含 memories 字段；
- 每条 kind 是否只取 fact、preference、decision、artifact 之一；
- 每条 content 是否自包含、脱离原对话也能被理解；
- 是否没有解释文字、代码围栏或思考过程。`

// extractRetryPromptTemplate 是记忆抽取结果不合法时回传给模型的重试消息模板：附上本次原始校验
// 错误与字段契约，要求重新输出完整 JSON，而不是由代码修补模型输出。
const extractRetryPromptTemplate = `上一条记忆抽取结果不合法：{{.Cause}}
请重新输出完整的 JSON（形如 {"memories":[{"kind":"fact","title":"...","content":"..."}]}），不要解释：
- 每条必须包含非空 content，kind 只取 fact、preference、decision、artifact 之一；
- 事实、偏好、决定与成果各自成条，不要合并成一条泛泛的总结；
- 没有值得记忆的内容时输出 {"memories":[]}。`

// promptMessage 是提示词模板中的单条消息数据。
type promptMessage struct {
	// Role 消息角色（user / assistant 等）
	Role string
	// Content 按 perMessageByteLimit 截断后的正文
	Content string
}

// buildSummaryPrompt 按模板构造滚动摘要请求的用户消息：先给出既有摘要（无则标注（无）），再逐条
// 列出被挤出消息（role: content，单条按 perMessageByteLimit 截断，控制 prompt 体积）。
func buildSummaryPrompt(ctx context.Context, existing string, evicted []*ai.AgentMessage, perMessageByteLimit int) (*schema.Message, error) {
	return renderUserMessage(ctx, memorySummaryPromptTemplate, map[string]any{
		"Existing": strings.TrimSpace(existing),
		"Messages": promptMessages(evicted, perMessageByteLimit),
	})
}

// buildMessageTranscript 按模板把消息逐条渲染为 "role: content" 的文本块，单条正文按
// perMessageByteLimit 字节截断（UTF-8 边界安全），供摘要与记忆抽取提示词复用。
func buildMessageTranscript(ctx context.Context, messages []*ai.AgentMessage, perMessageByteLimit int) (*schema.Message, error) {
	return renderUserMessage(ctx, memoryTranscriptTemplate, map[string]any{
		"Messages": promptMessages(messages, perMessageByteLimit),
	})
}

// renderUserMessage 按 GoTemplate 渲染单条 user 消息。
func renderUserMessage(ctx context.Context, tpl string, vars map[string]any) (*schema.Message, error) {
	messages, err := schema.UserMessage(tpl).Format(ctx, vars, schema.GoTemplate)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return messages[0], nil
}

// renderSystemMessage 按 GoTemplate 渲染单条 system 消息。
func renderSystemMessage(ctx context.Context, tpl string, vars map[string]any) (*schema.Message, error) {
	messages, err := schema.SystemMessage(tpl).Format(ctx, vars, schema.GoTemplate)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return messages[0], nil
}

// summarySystemPrompt 渲染滚动摘要的系统提示：管理员可编辑正文 + 输出格式控制段。
func summarySystemPrompt(ctx context.Context, params *config.Params) (*schema.Message, error) {
	return renderSystemMessage(ctx, summarySystemPromptTemplate, map[string]any{
		"Base": string(params.Get().Memory.SummarySystemPrompt),
	})
}

// topicSystemPrompt 渲染会话主题的系统提示：管理员可编辑正文 + 输出格式控制段。
func topicSystemPrompt(ctx context.Context, params *config.Params) (*schema.Message, error) {
	return renderSystemMessage(ctx, topicSystemPromptTemplate, map[string]any{
		"Base": string(params.Get().Session.TopicSystemPrompt),
	})
}

// extractSystemPrompt 渲染记忆抽取的系统提示：管理员可编辑正文 + 示例段 + 冲突处理段 +
// 输出前自检段。
func extractSystemPrompt(ctx context.Context, params *config.Params) (*schema.Message, error) {
	return renderSystemMessage(ctx, extractSystemPromptTemplate, map[string]any{
		"Base":         string(params.Get().Memory.ExtractSystemPrompt),
		"FewShot":      extractFewShot,
		"ConflictHint": extractConflictHint,
		"SelfCheck":    extractSelfCheckHint,
	})
}

// buildExtractRetryPrompt 构造记忆抽取的重试消息：附上本次校验错误，要求重新输出完整 JSON。
func buildExtractRetryPrompt(ctx context.Context, cause string) (*schema.Message, error) {
	return renderUserMessage(ctx, extractRetryPromptTemplate, map[string]any{"Cause": cause})
}

// promptMessages 把持久化消息转换为提示词模板数据：跳过 nil，正文去首尾空白后按字节截断。
func promptMessages(messages []*ai.AgentMessage, perMessageByteLimit int) []promptMessage {
	out := make([]promptMessage, 0, len(messages))
	for _, message := range messages {
		if message == nil {
			continue
		}
		out = append(out, promptMessage{
			Role:    string(message.Role),
			Content: contract.TruncateBytes(strings.TrimSpace(string(message.Content.Value())), perMessageByteLimit),
		})
	}
	return out
}

// messageTranscriptBytes 返回消息清单模板产物的字节数（role + ": " + content + "\n"），
// 供压缩后占用估算使用；与模板同源，避免为了量长度而构造提示词字符串。
func messageTranscriptBytes(messages []*ai.AgentMessage, perMessageByteLimit int) int {
	total := 0
	for _, message := range promptMessages(messages, perMessageByteLimit) {
		total += len(message.Role) + len(": ") + len(message.Content) + len("\n")
	}
	return total
}
