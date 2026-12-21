// 本文件承载交互回退的现场与重做标识：重做检查点 ID 的构造、回退所需的重做选项结构，以及把会话
// 回退到指定交互处所需的定位、锚点校验与清理辅助。
package session

import (
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// redoCheckpointPrefix 是交互回退用的 checkpoint 快照键前缀：完整键为
// "redo:<会话ID>:<交互ID>"。挂起时把当时的图现场另存一份快照，使审批 / 问卷被作答后仍能回退到该次
// 挂起重新作答；快照与交互同寿命（交互删除时一并清理）。
const redoCheckpointPrefix = "redo:"

// RedoCheckpointID 返回某条交互（审批 / 问卷）的 checkpoint 快照键。
func RedoCheckpointID(sessionID, interactionID uint) string {
	return fmt.Sprintf("%s%d:%d", redoCheckpointPrefix, sessionID, interactionID)
}

// RedoCheckpointPrefix 返回某会话全部交互回退快照键的公共前缀，供会话删除时按前缀清理。
func RedoCheckpointPrefix(sessionID uint) string {
	return fmt.Sprintf("%s%d:", redoCheckpointPrefix, sessionID)
}

// InteractionRewind 是一次交互回退写入挂起现场所需的参数。
type InteractionRewind struct {
	// Calls 该交互的待执行调用清单（审批调用 / ask_user 调用，原样回填运行现场，供续跑按 callID 与
	// 中断 ID 映射 ResumeParams.Targets）
	Calls []contract.PendingCall
	// PayloadJSON 重置后的交互载荷（审批保留调用清单并清空决策；问卷保留题目并清空作答、置回待回答）
	PayloadJSON []byte
	// Slot 续跑使用的模型档位
	Slot models.Slot
	// CheckpointID 续跑使用的 checkpoint 键（已由调用方写入挂起时的图现场快照）
	CheckpointID string
}

// rewindTargetInteraction 在事务内按交互 ID 定位回退目标并校验归属与会话，且限定类型为审批 / 问卷：
// 交互不存在、归属不符或类型不符时返回 contract.ErrInteractionNotFound。
func rewindTargetInteraction(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, interactionID uint) (*ai.AgentInteraction, error) {
	var target ai.AgentInteraction
	err := tx.Where("id = ? AND session_id = ? AND user_union_id = ?", interactionID, sessionID, userUnionID).
		First(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrInteractionNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if target.Kind != models.InteractionKindApproval && target.Kind != models.InteractionKindQuestionnaire {
		return nil, contract.ErrInteractionNotFound
	}
	return &target, nil
}

// rewindAnchorMessage 在事务内加载目标交互的锚点消息（重建现场时引用其 ID 与载荷），限定会话与属主
// 用户；锚点消息缺失时返回 contract.ErrMessageNotFound。
func rewindAnchorMessage(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, target *ai.AgentInteraction) (*ai.AgentMessage, error) {
	var anchor ai.AgentMessage
	err := tx.Where("id = ? AND session_id = ? AND user_union_id = ?", target.MessageID, sessionID, userUnionID).
		First(&anchor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrMessageNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &anchor, nil
}

// ensureAnchorNotSummarized 校验回退点未被滚动摘要覆盖：摘要中可能已折叠该交互之后的回答，删消息会
// 造成上下文口径不一致，故锚点序号不大于摘要覆盖序号时返回 contract.ErrInteractionRewindUnavailable。
// 会话不存在（含归属不符）时返回 contract.ErrSessionNotFound。
func ensureAnchorNotSummarized(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, anchor *ai.AgentMessage) error {
	var session ai.AgentSession
	if err := tx.Select("id", "summary_upto_seq").Where("id = ? AND user_union_id = ?", sessionID, userUnionID).
		First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return contract.ErrSessionNotFound
		}
		return errors.WithStack(err)
	}
	if uint64(session.SummaryUptoSeq) >= anchor.Seq {
		return contract.ErrInteractionRewindUnavailable
	}
	return nil
}

// purgeAfterRewindAnchor 清空锚点之后的历史并作废更晚的挂起现场：pending 运行置为已消费（其锚点位于
// 被删区间，已无从续跑），删除锚点之后的全部消息（上次作答后续跑产生的工具结果与最终回答），删除更晚
// 的交互及其 checkpoint 快照（快照键由交互 ID 派生，随交互一起作废）。
func purgeAfterRewindAnchor(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, target *ai.AgentInteraction, anchor *ai.AgentMessage) error {
	if err := tx.Model(&ai.AgentRun{}).
		Where("session_id = ? AND user_union_id = ? AND status = ?", sessionID, userUnionID, models.AgentRunStatusPending).
		Update("status", models.AgentRunStatusConsumed).Error; err != nil {
		return errors.WithStack(err)
	}
	if err := tx.Where("session_id = ? AND user_union_id = ? AND seq > ?", sessionID, userUnionID, anchor.Seq).
		Delete(&ai.AgentMessage{}).Error; err != nil {
		return errors.WithStack(err)
	}
	var laterIDs []uint
	if err := tx.Model(&ai.AgentInteraction{}).
		Where("session_id = ? AND user_union_id = ? AND seq > ?", sessionID, userUnionID, target.Seq).
		Pluck("id", &laterIDs).Error; err != nil {
		return errors.WithStack(err)
	}
	if len(laterIDs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(laterIDs))
	for _, id := range laterIDs {
		keys = append(keys, RedoCheckpointID(sessionID, id))
	}
	if err := tx.Where("checkpoint_id IN ?", keys).Delete(&ai.AgentCheckpoint{}).Error; err != nil {
		return errors.WithStack(err)
	}
	if err := tx.Where("id IN ?", laterIDs).Delete(&ai.AgentInteraction{}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// resetRewoundInteraction 把目标交互重置为待处理并替换其载荷（审批保留调用清单并清空决策；问卷保留
// 题目并清空作答）；目标自身的 checkpoint 快照保留，使重复回退仍然可用。
func resetRewoundInteraction(tx *gorm.DB, target *ai.AgentInteraction, payloadJSON []byte) error {
	if err := tx.Model(&ai.AgentInteraction{}).Where("id = ?", target.ID).
		Select("status", "payload").
		Updates(&ai.AgentInteraction{
			Status:  models.InteractionStatusPending,
			Payload: serializer.NewCrypto(payloadJSON),
		}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// purgeCompactionsFromAnchor 作废锚点及其之后的压缩检查点；回退点未被摘要覆盖时这些记录本不存在，
// 属防御性清理。
func purgeCompactionsFromAnchor(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, anchor *ai.AgentMessage) error {
	if err := tx.Where("session_id = ? AND user_union_id = ? AND upto_seq >= ?", sessionID, userUnionID, anchor.Seq).
		Delete(&ai.AgentSessionCompaction{}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// rebuildRewoundRun 重建挂起现场：待执行调用序列化后加密落库，档位、checkpoint 键与锚点消息原样回填，
// 引用沿用锚点行的载荷；随后把会话的挂起中断 ID 置为调用清单中的根中断 ID（去重、保持原序），续跑按
// 该 ID 映射 ResumeParams.Targets。
func rebuildRewoundRun(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, target *ai.AgentInteraction, anchor *ai.AgentMessage, rewind InteractionRewind) error {
	pendingJSON, err := json.Marshal(rewind.Calls)
	if err != nil {
		return errors.WithStack(err)
	}
	run := &ai.AgentRun{
		TenantName:       target.TenantName,
		UserUnionID:      userUnionID,
		SessionID:        sessionID,
		Status:           models.AgentRunStatusPending,
		Slot:             rewind.Slot,
		PendingCallsJSON: serializer.NewCrypto(pendingJSON),
		CitationsJSON:    anchor.CitationsJSON,
		AnchorMessageID:  anchor.ID,
		CheckpointID:     rewind.CheckpointID,
	}
	if err := tx.Create(run).Error; err != nil {
		return errors.WithStack(err)
	}
	if err := tx.Model(&ai.AgentSession{}).Where("id = ? AND user_union_id = ?", sessionID, userUnionID).
		Update("pending_interrupt_id", strings.Join(interruptIDsOf(rewind.Calls), ",")).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// interruptIDsOf 返回调用清单中非空的根中断 ID（去重、保持原序）。
func interruptIDsOf(calls []contract.PendingCall) []string {
	ids := make([]string, 0, len(calls))
	seen := make(map[string]struct{}, len(calls))
	for _, call := range calls {
		if call.InterruptID == "" {
			continue
		}
		if _, ok := seen[call.InterruptID]; ok {
			continue
		}
		seen[call.InterruptID] = struct{}{}
		ids = append(ids, call.InterruptID)
	}
	return ids
}
