// 本文件把持久消息与交互重建为历史快照：按存储顺序遍历消息行单独建组、把工具结果回填到发起
// 时的调用、按锚点内联已作答与待处理交互以保持实时顺序、补齐终态与用量，最后去重挂起调用。
package turns

import (
	"strings"

	"github.com/cloudwego/eino/adk"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
)

// buildAssistantSnapshots 把持久消息与交互重建为历史快照。userIndexStart 为页首提问之前已存在的
// 用户提问数：分页回放据此让 userMessageIndex 保持会话全局序号，而不是从 1 重新计数。running
// 表示末条提问仍由本进程的在途回合生成：为 false 时，任何没有助手产出（或助手组没有终局阶段）
// 的提问都视为上一次进程生命周期里中断的回合，显式补一条失败终态的助手快照。
func buildAssistantSnapshots[M adk.MessageType](
	stored []*modelsai.AgentMessage,
	interactions []contract.Interaction,
	pendingCalls map[uint][]contract.PendingCall,
	compressBySeq map[uint64]*contract.CompressState,
	userIndexStart int,
	running bool,
) []contract.MessageSnapshot {
	replayer := newHistoryReplayer[M](stored, interactions, pendingCalls, compressBySeq, userIndexStart)
	for _, row := range stored {
		replayer.appendRow(row)
	}
	replayer.appendOrphanInteractions()
	return replayer.snapshots(running)
}

// historyReplayer 汇总一次历史重建的过程状态：分组序列、当前所在组与交互锚点记账；消息类型参数
// 由重建入口传入，供按角色解码的消息渲染使用。
type historyReplayer[M adk.MessageType] struct {
	// pendingCalls 按锚点消息索引等待客户端执行 / 审批的调用。
	pendingCalls map[uint][]contract.PendingCall
	// compressBySeq 按消息序号索引上下文摘要状态。
	compressBySeq map[uint64]*contract.CompressState
	// interactions 是待回放的交互全集，用于兜底处理未随消息行落位的交互。
	interactions []contract.Interaction
	// byAnchor 把交互按其锚点消息归组。
	byAnchor map[uint][]contract.Interaction
	// present 是现存消息 ID 集合。
	present map[uint]struct{}
	// used 记录已被消费的交互锚点，保证同一锚点的交互只回放一次。
	used map[uint]struct{}
	// groups 是输出分组序列，顺序即快照顺序。
	groups []*assistantHistoryGroup
	// current 是正在接收助手 / 工具行的分组。
	current *assistantHistoryGroup
	// userIndex 是已累计的用户消息序号。
	userIndex int
}

// newHistoryReplayer 索引交互锚点、现存消息与压缩状态后返回重建器；userIndexStart 为页首提问之前
// 已存在的用户提问数，保证分页回放的 userMessageIndex 仍是会话全局序号。
func newHistoryReplayer[M adk.MessageType](
	stored []*modelsai.AgentMessage,
	interactions []contract.Interaction,
	pendingCalls map[uint][]contract.PendingCall,
	compressBySeq map[uint64]*contract.CompressState,
	userIndexStart int,
) *historyReplayer[M] {
	replayer := &historyReplayer[M]{
		pendingCalls:  pendingCalls,
		compressBySeq: compressBySeq,
		interactions:  interactions,
		byAnchor:      make(map[uint][]contract.Interaction),
		present:       make(map[uint]struct{}, len(stored)),
		used:          make(map[uint]struct{}),
		userIndex:     userIndexStart,
	}
	// 交互按锚点消息归组：随该消息所在行之后追加，保持与实时流一致的块顺序
	// （多轮问卷 / 审批不被统一堆到消息末尾）。
	for _, interaction := range interactions {
		if interaction.Status == contract.InteractionCancelled || interaction.MessageID == 0 {
			continue
		}
		replayer.byAnchor[interaction.MessageID] = append(replayer.byAnchor[interaction.MessageID], interaction)
	}
	// present 现存消息 ID 集合：锚点已不存在的交互（典型为回退截断后残留的旧数据）不再回放，
	// 否则会被挂到残留轮次或合成一条空回答，凭空复现已删除的卡片（如「推荐的下一步」）。
	for _, row := range stored {
		if row != nil && row.ID != 0 {
			replayer.present[row.ID] = struct{}{}
		}
	}
	return replayer
}

// appendRow 按角色把一个持久消息行并入分组：用户 / 系统行各自起新组，助手与工具行并入当前
// 助手组，随后就地内联锚定在该行之后的交互。
func (r *historyReplayer[M]) appendRow(row *modelsai.AgentMessage) {
	if row == nil {
		return
	}
	msg, ok := decodeStoredMessage[M](row)
	if !ok {
		return
	}
	switch row.Role {
	case models.MessageRoleUser:
		r.appendUserRow(row, msg)
		return
	case models.MessageRoleSystem:
		r.appendSystemRow(row, msg)
		return
	}

	if r.current == nil {
		r.current = newAssistantHistoryGroup()
		r.groups = append(r.groups, r.current)
	}
	r.appendAssistantRow(row, msg)
	r.appendAnchoredInteractions(r.current, row.ID)
}

// appendUserRow 把一条用户消息行落为独立分组，并累计用户轮次序号。
func (r *historyReplayer[M]) appendUserRow(row *modelsai.AgentMessage, msg M) {
	r.userIndex++
	r.current = nil
	r.groups = append(r.groups, &assistantHistoryGroup{
		snapshot: contract.MessageSnapshot{
			ID:               row.ID,
			Role:             string(row.Role),
			Content:          messaging.Text(msg),
			CreatedAt:        &row.CreatedAt,
			UserMessageIndex: r.userIndex,
			// 技能锚定在用户消息上：历史回放与实时气泡据此展示本轮技能，
			// 同一会话的不同轮次各自携带各自选用的技能。
			SkillID:   modelsai.SkillIDFromColumn(row.SkillID),
			SkillName: row.SkillName,
			// 用户消息不承载回合阶段：以 none 显式表达，而非留零值。
			Phase: models.AgentRunPhaseNone,
		},
	})
}

// appendSystemRow 把一条系统消息行落为独立分组。
func (r *historyReplayer[M]) appendSystemRow(row *modelsai.AgentMessage, msg M) {
	r.current = nil
	r.groups = append(r.groups, &assistantHistoryGroup{
		snapshot: contract.MessageSnapshot{
			ID:        row.ID,
			Role:      string(row.Role),
			Content:   messaging.Text(msg),
			CreatedAt: &row.CreatedAt,
			// 系统消息不承载回合阶段：以 none 显式表达，而非留零值。
			Phase: models.AgentRunPhaseNone,
		},
	})
}

// appendAssistantRow 把助手 / 工具行的终态并入当前组：先取用量与阶段，再按工具结果回填调用；
// 不含工具结果的行另追加思考、正文与工具调用块。
func (r *historyReplayer[M]) appendAssistantRow(row *modelsai.AgentMessage, msg M) {
	group := r.current
	group.persisted = true
	group.snapshot.ID = row.ID
	group.snapshot.CreatedAt = &row.CreatedAt
	// 用量取本轮最后一个有计量的助手行（挂起 + 续跑时只保留续跑终态，避免跨运行重复累加，
	// 使历史与实时 turn.completed 一致）。
	if row.TotalTokens > 0 || row.PromptTokens > 0 || row.CompletionTokens > 0 {
		group.snapshot.PromptTokens = row.PromptTokens
		group.snapshot.CompletionTokens = row.CompletionTokens
		group.snapshot.TotalTokens = row.TotalTokens
	}
	if row.ElapsedMs > 0 {
		group.snapshot.ElapsedMs = row.ElapsedMs
	}
	if row.Phase != models.AgentRunPhaseNone {
		group.snapshot.Phase = row.Phase
	}
	if citations := decodeMessageCitations(row); len(citations) > 0 {
		group.snapshot.Citations = citations
	}
	if state := r.compressBySeq[row.Seq]; state != nil {
		group.snapshot.Compress = state
	}

	results := messaging.ToolResults(msg)
	if len(results) > 0 {
		for _, result := range results {
			group.completeToolCall(result.ID, result.Name, result.Content)
		}
		return
	}
	if reasoning := messaging.ReasoningText(msg); reasoning != "" {
		group.appendBlock(contract.BlockKindReasoning, contract.ReasoningBlockPayload{Text: reasoning})
	}
	body := messaging.Text(msg)
	if strings.TrimSpace(body) != "" {
		group.appendBlock(contract.BlockKindContent, contract.ContentBlockPayload{Text: body})
		group.appendContent(body)
	}
	group.appendToolCalls(messaging.ToolCalls(msg))
}

// appendAnchoredInteractions 把锚定在该行之后的交互首次回放为块，并为待处理交互挂上该锚点的
// 挂起调用；同一锚点只消费一次。
func (r *historyReplayer[M]) appendAnchoredInteractions(group *assistantHistoryGroup, anchor uint) {
	if _, ok := r.used[anchor]; ok {
		return
	}
	list := r.byAnchor[anchor]
	if len(list) == 0 {
		return
	}
	r.used[anchor] = struct{}{}
	for _, interaction := range list {
		addHistoryInteraction(group, interaction)
		if interaction.Status == contract.InteractionPending {
			pending := pendingCallSnapshots(r.pendingCalls[anchor], anchor)
			group.snapshot.PendingCalls = append(group.snapshot.PendingCalls, pending...)
		}
	}
}

// appendOrphanInteractions 兜底回放未随消息行落位的交互，统一挂到末尾助手组；没有助手组时
// 新建一组。锚点已被消费、指定锚点但该消息已不存在（如回退截断）的交互直接跳过——其所属
// 轮次已删除，挂到残留轮次只会复现已作废的卡片；空锚点（MessageID=0）的交互仍会回放。
func (r *historyReplayer[M]) appendOrphanInteractions() {
	for _, interaction := range r.interactions {
		if interaction.Status == contract.InteractionCancelled {
			continue
		}
		if !r.claimAnchor(interaction.MessageID) {
			continue
		}
		group := r.orphanGroup(interaction)
		addHistoryInteraction(group, interaction)
		if interaction.Status == contract.InteractionPending && interaction.MessageID != 0 {
			pending := pendingCallSnapshots(r.pendingCalls[interaction.MessageID], interaction.MessageID)
			group.snapshot.PendingCalls = append(group.snapshot.PendingCalls, pending...)
		}
	}
}

// claimAnchor 判定交互锚点是否仍可回放并登记消费：空锚点始终可回放且不登记，非空锚点要求
// 未被消费且对应消息仍存在。
func (r *historyReplayer[M]) claimAnchor(anchor uint) bool {
	if anchor == 0 {
		return true
	}
	if _, ok := r.used[anchor]; ok {
		return false
	}
	if _, ok := r.present[anchor]; !ok {
		return false
	}
	r.used[anchor] = struct{}{}
	return true
}

// orphanGroup 返回承接兜底交互的分组：优先复用末尾助手组，否则新建一组；组上尚无消息 ID 时
// 用交互锚点补齐。
func (r *historyReplayer[M]) orphanGroup(interaction contract.Interaction) *assistantHistoryGroup {
	group := lastAssistantGroup(r.groups)
	if group == nil {
		group = newAssistantHistoryGroup()
		r.groups = append(r.groups, group)
	}
	if group.snapshot.ID == 0 {
		group.snapshot.ID = interaction.MessageID
	}
	return group
}

// pendingCallSnapshots 把锚点上的挂起调用包装为带消息 ID 的快照项。
func pendingCallSnapshots(calls []contract.PendingCall, anchor uint) []contract.PendingCallSnapshot {
	if len(calls) == 0 {
		return nil
	}
	out := make([]contract.PendingCallSnapshot, 0, len(calls))
	for _, call := range calls {
		out = append(out, contract.PendingCallSnapshot{
			PendingCall: call,
			MessageID:   anchor,
		})
	}
	return out
}

// snapshots 收口每个分组：挂上块、用正文纯文本兜底快照 content、去重挂起调用，按分组顺序输出。
// 输出前补齐中断回合的显式终态，使刷新 / 重启后界面不依赖新提问才能恢复一致。
func (r *historyReplayer[M]) snapshots(running bool) []contract.MessageSnapshot {
	groups := r.markInterrupted(running)
	out := make([]contract.MessageSnapshot, 0, len(groups))
	for _, group := range groups {
		group.snapshot.Blocks = group.blocks
		if len(group.content) > 0 {
			group.snapshot.Content = strings.Join(group.content, "\n\n")
		}
		group.snapshot.PendingCalls = dedupePendingCalls(group.snapshot.PendingCalls)
		out = append(out, group.snapshot)
	}
	return out
}

// markInterrupted 把未收敛的回合标记为失败终态，并在未获回答的提问之后补一条合成的助手快照：
//   - 助手组没有终局阶段（none 或 running）：上一次进程在落库前中断，按 failed 展示；
//   - 用户提问之后没有助手组（下一条仍是用户 / 系统行，或已是末条且本进程无在途回合）：
//     该轮提问从未得到回答，补一条仅承载 failed 阶段的助手快照，由前端展示「上一次回答已中断」；
//     末条提问仍由本进程在途回合生成时（running=true）不补，避免把正在生成的回合误标为中断。
//
// 合成的助手快照不携带消息 ID 与正文，只用于提示渲染；它不会落库，也不进入模型历史。
func (r *historyReplayer[M]) markInterrupted(running bool) []*assistantHistoryGroup {
	groups := make([]*assistantHistoryGroup, 0, len(r.groups))
	for i, group := range r.groups {
		last := i == len(r.groups)-1
		if group.snapshot.Role != "user" && group.snapshot.Role != "system" {
			// 只处理确有持久消息行的分组：仅由兜底交互合成的挂起卡片组不按回合计，否则会把
			// 「等待审批 / 等待作答」误标成上一次回答已中断。
			if group.persisted && !(last && running) {
				if group.snapshot.Phase == models.AgentRunPhaseNone || group.snapshot.Phase == models.AgentRunPhaseRunning {
					group.snapshot.Phase = models.AgentRunPhaseFailed
				}
			}
		}
		groups = append(groups, group)
		if group.snapshot.Role != "user" {
			continue
		}
		answered := i+1 < len(r.groups) && r.groups[i+1].snapshot.Role == "assistant"
		if answered || (last && running) {
			continue
		}
		groups = append(groups, &assistantHistoryGroup{
			snapshot: contract.MessageSnapshot{Role: "assistant", Phase: models.AgentRunPhaseFailed},
		})
	}
	return groups
}

// addHistoryInteraction 把一条已作答 / 待处理交互追加为块。
func addHistoryInteraction(group *assistantHistoryGroup, interaction contract.Interaction) {
	switch interaction.Kind {
	case contract.InteractionApproval:
		payload, ok := approvalBlockFromInteraction(interaction)
		if !ok {
			return
		}
		group.appendBlock(contract.BlockKindApproval, payload)
	case contract.InteractionQuestionnaire:
		payload, ok := questionnaireBlockFromInteraction(interaction)
		if !ok {
			return
		}
		group.appendBlock(contract.BlockKindQuestionnaire, payload)
	case contract.InteractionNextSteps:
		payload, ok := interaction.Payload.(contract.NextStepsPayload)
		if !ok || len(payload.Steps) == 0 || group.nextSteps {
			return
		}
		group.appendBlock(contract.BlockKindNextSteps, contract.NextStepsBlockPayload{Steps: payload.Steps})
	}
}

// approvalBlockFromInteraction 把审批交互的持久化负载渲染为审批块载荷：调用清单与已提交的决策
// 合并到同一条记录。载荷为空或类型不符时返回 ok=false。
func approvalBlockFromInteraction(interaction contract.Interaction) (contract.ApprovalBlockPayload, bool) {
	payload, ok := interaction.Payload.(contract.ApprovalPayload)
	if !ok || len(payload.Calls) == 0 {
		return contract.ApprovalBlockPayload{}, false
	}
	decisions := make(map[string]contract.ApprovalDecision, len(payload.Decisions))
	for _, decision := range payload.Decisions {
		decisions[decision.CallID] = decision
	}
	records := make([]contract.ApprovalCallRecord, 0, len(payload.Calls))
	callIDs := make([]string, 0, len(payload.Calls))
	for _, call := range payload.Calls {
		record := contract.ApprovalCallRecord{
			CallID:           call.CallID,
			ToolName:         call.ToolName,
			Arguments:        call.Arguments,
			AuditLevel:       call.AuditLevel,
			ApprovalRequired: call.ApprovalRequired,
			ExecOwner:        call.ExecOwner,
		}
		if decision, ok := decisions[call.CallID]; ok {
			approved := decision.Approved
			record.Decision = &approved
			record.Result = decision.Result
			record.Error = decision.Error
		}
		if call.CallID != "" {
			callIDs = append(callIDs, call.CallID)
		}
		records = append(records, record)
	}
	return contract.ApprovalBlockPayload{Calls: records, CallIDs: callIDs}, true
}

// questionnaireBlockFromInteraction 把问卷交互的持久化负载渲染为问卷块载荷：已作答与是否仍待作答
// 由交互状态决定。载荷为空或类型不符时返回 ok=false。
func questionnaireBlockFromInteraction(interaction contract.Interaction) (contract.QuestionnaireBlockPayload, bool) {
	payload, ok := interaction.Payload.(contract.QuestionnairePayload)
	if !ok || len(payload.Questions) == 0 {
		return contract.QuestionnaireBlockPayload{}, false
	}
	answers := make([]contract.QuestionnaireAnswer, 0, len(payload.Answers))
	for _, answer := range payload.Answers {
		answers = append(answers, contract.QuestionnaireAnswer{
			QuestionID: answer.QuestionID,
			Answered:   answer.Answered,
			Answer:     answer.Answer,
			Custom:     answer.Custom,
		})
	}
	return contract.QuestionnaireBlockPayload{
		Questions:    payload.Questions,
		Answers:      answers,
		Awaiting:     interaction.Status == contract.InteractionPending,
		InterruptIDs: payload.InterruptIDs,
	}, true
}

// dedupePendingCalls 按 callID 去重：同一锚点可能同时挂审批与问卷交互，两者共用同一挂起现场。
func dedupePendingCalls(calls []contract.PendingCallSnapshot) []contract.PendingCallSnapshot {
	if len(calls) == 0 {
		return nil
	}
	out := make([]contract.PendingCallSnapshot, 0, len(calls))
	seen := make(map[string]struct{}, len(calls))
	for _, call := range calls {
		if call.CallID == "" {
			out = append(out, call)
			continue
		}
		if _, ok := seen[call.CallID]; ok {
			continue
		}
		seen[call.CallID] = struct{}{}
		out = append(out, call)
	}
	return out
}
