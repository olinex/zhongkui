package turns

// 本文件构造历史快照流的装配辅助 renderAssistantFor：按用户提问轮次计算页窗口，读取该页消息、
// 交互与压缩检查点重建快照，并建立快照发射器。

import (
	"context"

	"github.com/cloudwego/eino/adk"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	sessionstore "zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// renderWindow 是一次历史回放覆盖的提问轮次区间（从 1 起、闭区间）；Start 为 0 表示空页。
type renderWindow struct {
	// Start 本页首轮提问序号
	Start int
	// End 本页末轮提问序号
	End int
	// Total 会话用户提问总数
	Total int
}

// hasEarlier 报告是否存在比本页更早的提问轮次。
func (w renderWindow) hasEarlier() bool {
	return w.Start > 1
}

// hasLater 报告是否存在比本页更晚的提问轮次；空页（Start=End=0）在会话仍有提问时视为有更晚的页。
func (w renderWindow) hasLater() bool {
	return w.Total > 0 && (w.End == 0 || w.End < w.Total)
}

// planRenderWindow 按统一分页参数（page / pageSize）计算页窗口（纯函数，便于单测）：
// 页码从 1 起、1 表示最近一页，页码越大越早；越界页收敛到最后一页；pageSize <= 0 表示全量。
func planRenderWindow(total, page, pageSize int) renderWindow {
	window := renderWindow{Total: total}
	if total <= 0 {
		return window
	}
	if pageSize <= 0 {
		window.Start, window.End = 1, total
		return window
	}
	lastPage := (total + pageSize - 1) / pageSize
	windowPage := max(page, 1)
	if windowPage > lastPage {
		windowPage = lastPage
	}
	window.End = total - (windowPage-1)*pageSize
	window.Start = max(window.End-pageSize+1, 1)
	return window
}

// renderAssistantFor 构造指定原生消息表示下的历史快照流。Go 方法不支持类型参数，故以包级泛型函数
// 接收 Manager 参数。
func renderAssistantFor[M adk.MessageType](m *Manager, ctx context.Context, sess *modelsai.AgentSession, in RenderInput) (*Stream, error) {
	anchors, err := m.deps.Sessions.ListUserMessageAnchors(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	window := planRenderWindow(len(anchors), in.Page, in.PageSize)
	stored, err := loadRenderMessages(m, ctx, sess, anchors, window)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 只有包含会话末轮的页才属于「当前进行中的历史」：它追加在途回合缓冲，并由本进程是否有
	// 在途回合参与未收敛回合的中断判定；更早的页是纯历史。
	tail := window.Total == 0 || window.End >= window.Total

	anchorsInPage := make([]uint, 0, len(stored))
	var fromSeq, toSeq uint64
	for _, row := range stored {
		if row == nil {
			continue
		}
		if row.ID != 0 {
			anchorsInPage = append(anchorsInPage, row.ID)
		}
		if fromSeq == 0 || row.Seq < fromSeq {
			fromSeq = row.Seq
		}
		if row.Seq > toSeq {
			toSeq = row.Seq
		}
	}

	rows, err := m.deps.Sessions.ListInteractionsByAnchors(ctx, sess.ID, sess.UserUnionID, anchorsInPage, tail)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	interactions := make([]contract.Interaction, 0, len(rows))
	pendingAnchors := make(map[uint]struct{})
	for _, row := range rows {
		interaction, ok := decodeInteraction(row)
		if !ok || interaction.Status == contract.InteractionCancelled {
			continue
		}
		interactions = append(interactions, interaction)
		if interaction.Status == contract.InteractionPending && interaction.MessageID != 0 {
			pendingAnchors[interaction.MessageID] = struct{}{}
		}
	}

	// 待处理交互携带的挂起调用：按锚点消息取回挂起现场（含根中断 ID），供前端直接提交续跑。
	// 仅末页需要；更早的页不应出现待处理交互，也不为它读挂起运行。
	pendingCalls := make(map[uint][]contract.PendingCall, len(pendingAnchors))
	if tail {
		for anchor := range pendingAnchors {
			run, runErr := m.deps.Sessions.LatestRunByAnchor(ctx, sess.ID, sess.UserUnionID, anchor)
			if runErr != nil || run == nil || run.Status != models.AgentRunStatusPending {
				continue
			}
			pendingCalls[anchor] = decodePendingCalls(run)
		}
	}

	compressBySeq := make(map[uint64]*contract.CompressState)
	if fromSeq > 0 {
		if checkpoints, cpErr := m.deps.Sessions.ListCompactionsInRange(ctx, sess.ID, sess.UserUnionID, fromSeq, toSeq); cpErr == nil {
			// 摘要全文单独取（ListCompactions 刻意不解密摘要）：压缩块在历史回放中收起展示，用户点击
			// 展开时需要有完整内容，故与检查点一并装入展示态。
			summaries, sumErr := m.deps.Sessions.ListCompactionSummariesInRange(ctx, sess.ID, sess.UserUnionID, fromSeq, toSeq)
			if sumErr != nil {
				// 摘要全文取不到不阻断历史回放：压缩块仍按检查点渲染，仅缺展开内容。
				if m.deps.Logger != nil {
					m.deps.Logger.Ctx(ctx).Warnf("turns: load compaction summaries failed: %v", sumErr)
				}
				summaries = nil
			}
			for _, cp := range checkpoints {
				if cp == nil {
					continue
				}
				compressBySeq[cp.UptoSeq] = &contract.CompressState{
					Phase:        contract.CompressPhaseDone,
					Reason:       cp.Reason,
					TokensBefore: cp.TokensBefore,
					// 无真实测量时阈值判定用的是窗口估算，标识随检查点回放，供界面标注
					TokensBeforeEstimated: cp.TokensBeforeEstimated,
					FoldedCount:           cp.FoldedCount,
					TokensAfter:           cp.TokensAfter,
					CreatedAt:             &cp.CreatedAt,
					Summary:               summaries[cp.UptoSeq],
				}
			}
		}
	}

	// 本进程仍持有的在途轮次流：有它才说明末条提问正在生成，历史区不能把该回合补成「已中断」；
	// 快照之后也要追加这份缓冲，使刷新与实时终态一致（快照事件不携带 id，不推进客户端游标）。
	live := m.liveStream(sess.ID)
	running := tail && live != nil
	userIndexStart := 0
	if window.Start > 0 {
		userIndexStart = window.Start - 1
	}
	snapshots := buildAssistantSnapshots[M](stored, interactions, pendingCalls, compressBySeq, userIndexStart, running)

	// 块水位线取「快照已回放的块」与「本进程在途流已分配的块」的较大者：续跑与冷续跑都从该值
	// 之后继续编号，不会与已回放的块冲突。
	watermark := snapshotBlockWatermark(snapshots)
	if tail && live != nil && live.BlockSeq() > watermark {
		watermark = live.BlockSeq()
	}

	emitter := NewSnapshotEmitter(sess.ID)
	items := make([]*contract.Event, 0, len(snapshots)+3)
	begin := emitter.SnapshotBegin(contract.SnapshotBeginPayload{
		Mode:                  "history",
		BlockWatermark:        watermark,
		FirstUserMessageIndex: window.Start,
		LastUserMessageIndex:  window.End,
		UserMessageCount:      window.Total,
		HasEarlier:            window.hasEarlier(),
		HasLater:              window.hasLater(),
	})
	items = append(items, &begin)
	for _, snapshot := range snapshots {
		event := emitter.SnapshotMessage(snapshot)
		items = append(items, &event)
	}
	end := emitter.SnapshotEnd()
	items = append(items, &end)

	if tail && live != nil {
		for _, item := range live.Items(-1) {
			if item != nil {
				items = append(items, item)
			}
		}
	}

	return &Stream{
		SessionID: sess.ID,
		Replay:    items,
		Events:    closedEvents(),
		Close:     func() {},
	}, nil
}

// loadRenderMessages 读取页窗口覆盖的消息行：上界为下一页首轮提问的 seq（不含），末页无上界；
// 会话没有任何提问时保持全量读取，避免丢失仅由系统消息构成的会话。
func loadRenderMessages(m *Manager, ctx context.Context, sess *modelsai.AgentSession, anchors []sessionstore.UserMessageAnchor, window renderWindow) ([]*modelsai.AgentMessage, error) {
	if window.Total == 0 {
		return m.deps.Sessions.ListMessagesAfter(ctx, sess.ID, sess.TenantName, sess.UserUnionID, 0)
	}
	if window.Start <= 0 || window.End <= 0 {
		return nil, nil
	}
	fromSeq := anchors[window.Start-1].Seq
	if window.End < len(anchors) {
		return m.deps.Sessions.ListMessagesBefore(ctx, sess.ID, sess.TenantName, sess.UserUnionID, uint(anchors[window.End].Seq), uint(fromSeq-1))
	}
	return m.deps.Sessions.ListMessagesAfter(ctx, sess.ID, sess.TenantName, sess.UserUnionID, uint(fromSeq-1))
}

// snapshotBlockWatermark 返回快照中全部助手消息已分配的最大块序号。
func snapshotBlockWatermark(snapshots []contract.MessageSnapshot) int {
	watermark := 0
	for _, snapshot := range snapshots {
		for _, block := range snapshot.Blocks {
			if block.Seq > watermark {
				watermark = block.Seq
			}
		}
	}
	return watermark
}
