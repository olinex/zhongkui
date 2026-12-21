// Package messaging 为 ADK 使用的两种 eino 消息表示提供通用辅助函数：
// *schema.Message（Chat Completions）和 *schema.AgenticMessage（Response API）。本包有意不依赖
// 业务包，以便 agent 与 turns 共享。
package messaging

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// APIModeOf 返回 M 所对应的模型接口形态：*schema.AgenticMessage 走 responses，
// 其余（*schema.Message）走 chat。取值直接复用 llm.APIMode，本包不另行声明。
func APIModeOf[M adk.MessageType]() llm.APIMode {
	var zero M
	switch any(zero).(type) {
	case *schema.AgenticMessage:
		return llm.APIModeResponses
	default:
		return llm.APIModeChat
	}
}

// ToolOutput 包含通用的函数工具输出字段（与 contract.ToolResult 的客户端工具回执语义不同）。
type ToolOutput struct {
	// ID 对应的工具调用 ID。
	ID string
	// Name 工具名。
	Name string
	// Content 工具结果文本。
	Content string
}

// ToolCall 包含跨表示和流式分片使用的通用函数工具
// 调用字段。
type ToolCall struct {
	// ID 工具调用 ID。
	ID string
	// Name 函数名。
	Name string
	// Args 参数 JSON 文本。
	Args string
	// Index 调用在流式分片中的序号。
	Index int
}

// NewUser 为 M 构造一条用户消息。
func NewUser[M adk.MessageType](text string) M {
	if APIModeOf[M]() == llm.APIModeResponses {
		return any(schema.UserAgenticMessage(text)).(M)
	}
	return any(schema.UserMessage(text)).(M)
}

// NewSystem 为 M 构造一条系统消息。
func NewSystem[M adk.MessageType](text string) M {
	if APIModeOf[M]() == llm.APIModeResponses {
		return any(schema.SystemAgenticMessage(text)).(M)
	}
	return any(schema.SystemMessage(text)).(M)
}

// NewAssistant 构造一条 assistant 消息，可附带函数
// 工具调用。
func NewAssistant[M adk.MessageType](text string, calls []ToolCall) M {
	if APIModeOf[M]() == llm.APIModeResponses {
		blocks := make([]*schema.ContentBlock, 0, len(calls)+1)
		if text != "" {
			blocks = append(blocks, normalizeAgenticContentBlock(schema.NewContentBlock(&schema.AssistantGenText{Text: text})))
		}
		for _, call := range calls {
			blocks = append(blocks, normalizeAgenticContentBlock(schema.NewContentBlock(&schema.FunctionToolCall{
				CallID:    call.ID,
				Name:      call.Name,
				Arguments: call.Args,
			})))
		}
		return any(&schema.AgenticMessage{
			Role:          schema.AgenticRoleTypeAssistant,
			ContentBlocks: blocks,
		}).(M)
	}

	schemaCalls := make([]schema.ToolCall, 0, len(calls))
	for _, call := range calls {
		idx := call.Index
		schemaCalls = append(schemaCalls, schema.ToolCall{
			ID:       call.ID,
			Index:    &idx,
			Function: schema.FunctionCall{Name: call.Name, Arguments: call.Args},
		})
	}
	return any(schema.AssistantMessage(text, schemaCalls)).(M)
}

// ReplaceAssistantText 返回把 assistant 生成正文替换为 text 的消息副本：思考、工具调用、
// 多模态分片与块元数据原样保留。用于剥离模型输出中仅供机器读取的段落后再持久化。
// msg 为 nil 或未知表示时原样返回。
func ReplaceAssistantText[M adk.MessageType](msg M, text string) M {
	switch m := any(msg).(type) {
	case *schema.Message:
		if m == nil {
			return msg
		}
		out := *m
		out.Content = text
		return any(&out).(M)
	case *schema.AgenticMessage:
		if m == nil {
			return msg
		}
		out := *m
		blocks := make([]*schema.ContentBlock, 0, len(m.ContentBlocks)+1)
		replaced := false
		for _, block := range m.ContentBlocks {
			if block == nil {
				continue
			}
			if block.Type != schema.ContentBlockTypeAssistantGenText {
				blocks = append(blocks, block)
				continue
			}
			if replaced || text == "" {
				continue
			}
			copied := *block
			copied.AssistantGenText = &schema.AssistantGenText{Text: text}
			blocks = append(blocks, &copied)
			replaced = true
		}
		if !replaced && text != "" {
			blocks = append(blocks, schema.NewContentBlock(&schema.AssistantGenText{Text: text}))
		}
		out.ContentBlocks = blocks
		return any(&out).(M)
	default:
		return msg
	}
}

// NewToolResult 为 M 构造一条工具结果消息。
func NewToolResult[M adk.MessageType](id, name, content string) M {
	if APIModeOf[M]() == llm.APIModeResponses {
		var blocks []*schema.FunctionToolResultContentBlock
		if content != "" {
			blocks = []*schema.FunctionToolResultContentBlock{{
				Type: schema.FunctionToolResultContentBlockTypeText,
				Text: &schema.UserInputText{Text: content},
			}}
		}
		return any(&schema.AgenticMessage{
			Role: schema.AgenticRoleTypeUser,
			ContentBlocks: []*schema.ContentBlock{
				schema.NewContentBlock(&schema.FunctionToolResult{
					CallID:  id,
					Name:    name,
					Content: blocks,
				}),
			},
		}).(M)
	}
	return any(schema.ToolMessage(content, id, schema.WithToolName(name))).(M)
}

// DecodeForModel 把持久化的原生消息负载解码为 M。存储的类型
// 可能与 M 不同（例如某个槽位的 api_mode 变更后）；消息会经由
// 文本/工具调用/工具结果字段转换，从而让历史在
// 跨表示时仍可用。
func DecodeForModel[M adk.MessageType](payload []byte, stored llm.APIMode) (M, error) {
	switch stored {
	case llm.APIModeChat:
		var msg schema.Message
		if err := json.Unmarshal(payload, &msg); err != nil {
			var zero M
			return zero, errors.WithStack(err)
		}
		return convertChatTo[M](&msg)
	case llm.APIModeResponses:
		var msg schema.AgenticMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			var zero M
			return zero, errors.WithStack(err)
		}
		return convertAgenticTo[M](&msg)
	default:
		var zero M
		return zero, errors.Newf("messaging: unknown stored message kind %q", stored)
	}
}

func convertChatTo[M adk.MessageType](msg *schema.Message) (M, error) {
	if msg == nil {
		var zero M
		return zero, errors.New("messaging: nil chat message")
	}
	if APIModeOf[M]() == llm.APIModeChat {
		return any(msg).(M), nil
	}

	out := &schema.AgenticMessage{Extra: cloneMap(msg.Extra)}
	switch msg.Role {
	case schema.System:
		out.Role = schema.AgenticRoleTypeSystem
		out.ContentBlocks = []*schema.ContentBlock{schema.NewContentBlock(&schema.UserInputText{Text: messageText(msg)})}
	case schema.User:
		out.Role = schema.AgenticRoleTypeUser
		out.ContentBlocks = []*schema.ContentBlock{schema.NewContentBlock(&schema.UserInputText{Text: messageText(msg)})}
	case schema.Tool:
		out.Role = schema.AgenticRoleTypeUser
		out.ContentBlocks = []*schema.ContentBlock{schema.NewContentBlock(&schema.FunctionToolResult{
			CallID: msg.ToolCallID,
			Name:   msg.ToolName,
			Content: []*schema.FunctionToolResultContentBlock{{
				Type: schema.FunctionToolResultContentBlockTypeText,
				Text: &schema.UserInputText{Text: messageText(msg)},
			}},
		})}
	default:
		out.Role = schema.AgenticRoleTypeAssistant
		if text := messageAssistantText(msg); text != "" {
			out.ContentBlocks = append(out.ContentBlocks, schema.NewContentBlock(&schema.AssistantGenText{Text: text}))
		}
		if msg.ReasoningContent != "" {
			out.ContentBlocks = append([]*schema.ContentBlock{schema.NewContentBlock(&schema.Reasoning{Text: msg.ReasoningContent})}, out.ContentBlocks...)
		}
		for _, tc := range msg.ToolCalls {
			out.ContentBlocks = append(out.ContentBlocks, schema.NewContentBlock(&schema.FunctionToolCall{
				CallID:    tc.ID,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			}))
		}
	}
	return any(out).(M), nil
}

func convertAgenticTo[M adk.MessageType](msg *schema.AgenticMessage) (M, error) {
	if msg == nil {
		var zero M
		return zero, errors.New("messaging: nil agentic message")
	}
	if APIModeOf[M]() == llm.APIModeResponses {
		return any(normalizeAgenticMessage(msg)).(M), nil
	}

	switch msg.Role {
	case schema.AgenticRoleTypeSystem:
		return any(schema.SystemMessage(agenticText(msg))).(M), nil
	case schema.AgenticRoleTypeUser:
		if results := ToolResults(any(msg).(*schema.AgenticMessage)); len(results) > 0 {
			first := results[0]
			return any(schema.ToolMessage(first.Content, first.ID, schema.WithToolName(first.Name))).(M), nil
		}
		return any(schema.UserMessage(agenticText(msg))).(M), nil
	default:
		calls := ToolCalls(any(msg).(*schema.AgenticMessage))
		schemaCalls := make([]schema.ToolCall, 0, len(calls))
		for _, call := range calls {
			idx := call.Index
			schemaCalls = append(schemaCalls, schema.ToolCall{
				ID:       call.ID,
				Index:    &idx,
				Function: schema.FunctionCall{Name: call.Name, Arguments: call.Args},
			})
		}
		out := schema.AssistantMessage(AssistantText(any(msg).(*schema.AgenticMessage)), schemaCalls)
		out.ReasoningContent = ReasoningText(any(msg).(*schema.AgenticMessage))
		return any(out).(M), nil
	}
}

// IsNil 表示泛型消息值是否为 nil。
func IsNil[M adk.MessageType](msg M) bool {
	var zero M
	return any(msg) == any(zero)
}

// VariantRoleLabel 返回展示标签，且不会消费流。
func VariantRoleLabel[M adk.MessageType](mv *adk.TypedMessageVariant[M]) string {
	if mv == nil {
		return "Agent"
	}
	if APIModeOf[M]() == llm.APIModeResponses {
		switch mv.AgenticRole {
		case schema.AgenticRoleTypeUser:
			return "You"
		case schema.AgenticRoleTypeSystem:
			return "System"
		case schema.AgenticRoleTypeAssistant, "":
			return "Agent"
		default:
			return string(mv.AgenticRole)
		}
	}
	switch mv.Role {
	case schema.User:
		return "You"
	case schema.Assistant, "":
		return "Agent"
	case schema.Tool:
		return "Tool"
	case schema.System:
		return "System"
	default:
		return string(mv.Role)
	}
}

// VariantIsToolResult 表示消息变体是否携带工具输出。
func VariantIsToolResult[M adk.MessageType](mv *adk.TypedMessageVariant[M]) bool {
	if mv == nil {
		return false
	}
	if APIModeOf[M]() == llm.APIModeChat {
		if mv.Role == schema.Tool {
			return true
		}
		if !IsNil(mv.Message) {
			return len(ToolResults(mv.Message)) > 0
		}
		return false
	}
	if !IsNil(mv.Message) {
		return len(ToolResults(mv.Message)) > 0
	}
	return mv.AgenticRole == schema.AgenticRoleTypeUser
}

// DrainToolResult 消费工具结果变体，返回其文本和调用 ID。
func DrainToolResult[M adk.MessageType](mv *adk.TypedMessageVariant[M]) (content, id, name string) {
	if mv == nil {
		return "", "", ""
	}
	if mv.IsStreaming && mv.MessageStream != nil {
		var buf strings.Builder
		for {
			chunk, err := mv.MessageStream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				break
			}
			for _, result := range ToolResults(chunk) {
				if id == "" {
					id = result.ID
				}
				if name == "" {
					name = result.Name
				}
				buf.WriteString(result.Content)
			}
			if text := Text(chunk); text != "" && len(ToolResults(chunk)) == 0 {
				buf.WriteString(text)
			}
		}
		return buf.String(), id, name
	}
	if IsNil(mv.Message) {
		return "", "", ""
	}
	results := ToolResults(mv.Message)
	if len(results) == 0 {
		return Text(mv.Message), "", ""
	}
	for _, result := range results {
		if id == "" {
			id = result.ID
		}
		if name == "" {
			name = result.Name
		}
		content += result.Content
	}
	return content, id, name
}

// ConcatChunks 使用 eino schema 辅助函数合并流式消息分片。
func ConcatChunks[M adk.MessageType](chunks []M) (M, error) {
	var zero M
	if len(chunks) == 0 {
		return zero, errors.New("no chunks to concat")
	}
	if len(chunks) == 1 {
		return chunks[0], nil
	}

	if APIModeOf[M]() == llm.APIModeResponses {
		msgs := make([]*schema.AgenticMessage, 0, len(chunks))
		for _, chunk := range chunks {
			msg, ok := any(chunk).(*schema.AgenticMessage)
			if !ok || msg == nil {
				return zero, errors.Newf("unexpected agentic chunk type %T", chunk)
			}
			msgs = append(msgs, msg)
		}
		merged, err := schema.ConcatAgenticMessages(msgs)
		if err != nil {
			return zero, errors.WithStack(err)
		}
		return any(merged).(M), nil
	}

	msgs := make([]*schema.Message, 0, len(chunks))
	for _, chunk := range chunks {
		msg, ok := any(chunk).(*schema.Message)
		if !ok || msg == nil {
			return zero, errors.Newf("unexpected message chunk type %T", chunk)
		}
		msgs = append(msgs, msg)
	}
	merged, err := schema.ConcatMessages(msgs)
	if err != nil {
		return zero, errors.WithStack(err)
	}
	return any(merged).(M), nil
}

// UnmarshalMessage 把一行 JSON 消息反序列化为 M。
func UnmarshalMessage[M adk.MessageType](data []byte) (M, error) {
	if APIModeOf[M]() == llm.APIModeResponses {
		var msg schema.AgenticMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			var zero M
			return zero, errors.WithStack(err)
		}
		return NormalizeForSession(any(&msg).(M)), nil
	}
	var msg schema.Message
	err := json.Unmarshal(data, &msg)
	return any(&msg).(M), errors.WithStack(err)
}
