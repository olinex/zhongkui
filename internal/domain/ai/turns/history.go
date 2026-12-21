package turns

// 本文件定义历史重建的分组容器与定位辅助：assistantHistoryGroup 聚合一轮回答期间的助手 / 工具
// 消息，其方法负责追加块与正文、登记工具调用并按调用 ID 回填结果；同文件还提供末尾助手组定位、
// 消息引用解析与时间格式化。重建流程本身见 history_snapshot.go。

import (
	"encoding/json"
	"strings"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
)

// toolBlockLocation 定位一个调用在 tool_calls 块中的位置。
type toolBlockLocation struct {
	// block 块在消息 blocks 中的下标。
	block int
	// call 调用在块 calls 中的下标。
	call int
}

// assistantHistoryGroup 聚合一轮回答期间的全部助手 / 工具消息。
type assistantHistoryGroup struct {
	snapshot  MessageSnapshot
	blocks    []Block
	blockSeq  int
	round     int
	content   []string
	toolIndex map[string]toolBlockLocation
	nextSteps bool
	// persisted 表示该组至少并入了一条可解码的持久消息行；仅由兜底交互合成的空组（如无原生载荷
	// 的挂起锚点）保持为 false，历史重建据此避免把挂起卡片误判为未收敛回合。
	persisted bool
}

func newAssistantHistoryGroup() *assistantHistoryGroup {
	return &assistantHistoryGroup{
		snapshot:  MessageSnapshot{Role: "assistant", Phase: models.AgentRunPhaseNone},
		toolIndex: make(map[string]toolBlockLocation),
	}
}

// appendBlock 追加一块并返回块下标。
func (g *assistantHistoryGroup) appendBlock(kind BlockKind, payload any) int {
	g.blockSeq++
	g.blocks = append(g.blocks, Block{Seq: g.blockSeq, Kind: kind, Payload: payload})
	if kind == BlockKindNextSteps {
		g.nextSteps = true
	}
	return len(g.blocks) - 1
}

// appendContent 记录一条助手正文，供快照 content 纯文本兜底使用。
func (g *assistantHistoryGroup) appendContent(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	g.content = append(g.content, text)
}

// appendToolCalls 把一条消息内的工具调用追加为一个 tool_calls 块：同批调用共用一个块，
// 已存在的 callID 原位更新，避免续跑 / 重复行产生重影。
func (g *assistantHistoryGroup) appendToolCalls(calls []messaging.ToolCall) {
	if len(calls) == 0 {
		return
	}
	g.round++
	round := g.round
	records := make([]ToolCallRecord, 0, len(calls))
	blockIdx := -1
	for _, call := range calls {
		if call.Name == "" {
			continue
		}
		if loc, ok := g.toolIndex[call.ID]; ok && call.ID != "" {
			payload := g.blocks[loc.block].Payload.(ToolCallsBlockPayload)
			payload.Calls[loc.call].ToolName = call.Name
			payload.Calls[loc.call].Arguments = call.Args
			g.blocks[loc.block].Payload = payload
			continue
		}
		record := ToolCallRecord{
			CallID:    call.ID,
			ToolName:  call.Name,
			Arguments: call.Args,
			ExecOwner: contract.ToolExecOwnerBackend,
			Round:     round,
			Status:    ToolCallStatusStart,
		}
		if blockIdx < 0 {
			records = append(records, record)
			blockIdx = g.appendBlock(BlockKindToolCalls, ToolCallsBlockPayload{Calls: records})
			continue
		}
		payload := g.blocks[blockIdx].Payload.(ToolCallsBlockPayload)
		payload.Calls = append(payload.Calls, record)
		g.blocks[blockIdx].Payload = payload
	}
	// 登记块内每条调用的位置。
	if blockIdx >= 0 {
		payload := g.blocks[blockIdx].Payload.(ToolCallsBlockPayload)
		for i, record := range payload.Calls {
			if record.CallID != "" {
				g.toolIndex[record.CallID] = toolBlockLocation{block: blockIdx, call: i}
			}
		}
	}
}

// completeToolCall 把工具结果回填到发起时的调用记录；找不到时新建一个已完成块。
func (g *assistantHistoryGroup) completeToolCall(id, name, content string) {
	if id == "" {
		return
	}
	if loc, ok := g.toolIndex[id]; ok {
		payload := g.blocks[loc.block].Payload.(ToolCallsBlockPayload)
		record := payload.Calls[loc.call]
		record.Status = ToolCallStatusDone
		record.Result = content
		if name != "" {
			record.ToolName = name
		}
		payload.Calls[loc.call] = record
		g.blocks[loc.block].Payload = payload
		return
	}
	g.round++
	record := ToolCallRecord{
		CallID:    id,
		ToolName:  name,
		ExecOwner: contract.ToolExecOwnerBackend,
		Round:     g.round,
		Status:    ToolCallStatusDone,
		Result:    content,
	}
	block := g.appendBlock(BlockKindToolCalls, ToolCallsBlockPayload{Calls: []ToolCallRecord{record}})
	g.toolIndex[id] = toolBlockLocation{block: block, call: 0}
}

// lastAssistantGroup 返回末尾的助手分组；没有助手分组时返回 nil。
func lastAssistantGroup(groups []*assistantHistoryGroup) *assistantHistoryGroup {
	for i := len(groups) - 1; i >= 0; i-- {
		if groups[i].snapshot.Role == "assistant" {
			return groups[i]
		}
	}
	return nil
}

// decodeMessageCitations 解析消息行上的知识引用；无引用或解析失败时返回 nil。
func decodeMessageCitations(row *modelsai.AgentMessage) []retrieval.RetrievalResult {
	if row == nil || row.CitationsJSON == nil {
		return nil
	}
	raw := row.CitationsJSON.Value()
	if len(raw) == 0 {
		return nil
	}
	var citations []retrieval.RetrievalResult
	if err := json.Unmarshal(raw, &citations); err != nil {
		return nil
	}
	return citations
}

// formatMessageTime 把消息创建时间格式化为 UTC RFC3339；零值返回空串。
func formatMessageTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
