// 本文件承载会话存储的支撑辅助：消息序号分配、原生消息正文回填、摘要与压缩辅助、上下文用量扫描行；
// 存储本体与状态推导见 store.go。
package session

import (
	"database/sql"
	"time"

	"github.com/cloudwego/eino/schema"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// allocateMessageSeq 在 tx 内为某会话原子分配 count 个连续序号：以会话行的 message_seq 计数列
// 一次性自增并取回新的最大值；count 即本次分配到的最大序号（count=1 时即该条消息的 seq）。
// 会话不存在或不属于该租户 / 属主用户（id + tenant_name + user_union_id 不匹配）时返回
// contract.ErrSessionNotFound。
func allocateMessageSeq(tx *gorm.DB, sessionID uint, tenantName string, userUnionID serializer.HexUUID, count int64) (uint64, error) {
	var seq int64
	err := tx.Raw("UPDATE agent_sessions SET message_seq = message_seq + ? WHERE id = ? AND tenant_name = ? AND user_union_id = ? RETURNING message_seq", count, sessionID, tenantName, userUnionID).
		Row().Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, contract.ErrSessionNotFound
	}
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return uint64(seq), nil
}

// backfillContentFromPayload 在追加原生消息时补齐正文列：新运行时只写 Payload，而滚动摘要与消息
// 列表仍读 Content。Content 已显式提供时保持原值；Payload 缺失或解码失败时保持 Content 为空，绝不
// 因回填失败中断追加。
func backfillContentFromPayload(msg *ai.AgentMessage) {
	if msg == nil || msg.Content != nil || msg.Payload == nil {
		return
	}
	kind := llm.APIModeChat
	if msg.MessageKind != "" {
		if parsed, err := llm.ParseAPIMode(msg.MessageKind); err == nil {
			kind = parsed
		}
	}
	switch kind {
	case llm.APIModeResponses:
		native, err := messaging.DecodeForModel[*schema.AgenticMessage](msg.Payload.Value(), kind)
		if err != nil {
			return
		}
		msg.Content = serializer.NewCrypto([]byte(messaging.Text(native)))
	default:
		native, err := messaging.DecodeForModel[*schema.Message](msg.Payload.Value(), kind)
		if err != nil {
			return
		}
		msg.Content = serializer.NewCrypto([]byte(messaging.Text(native)))
	}
}

// latestCompactionBefore 在事务内返回会话中「upto_seq < beforeSeq」的最近一条压缩检查点（按 upto_seq
// 降序取首条），供回滚把上下文起点回退到该检查点；未找到时返回 contract.ErrMessageNotFound（语义即「无更早
// 检查点」，由调用方据此清空摘要）。
func latestCompactionBefore(tx *gorm.DB, sessionID uint, userUnionID serializer.HexUUID, beforeSeq uint64) (*ai.AgentSessionCompaction, error) {
	var checkpoint ai.AgentSessionCompaction
	err := tx.Where("session_id = ? AND user_union_id = ? AND upto_seq < ?", sessionID, userUnionID, beforeSeq).
		Order("upto_seq DESC").First(&checkpoint).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrMessageNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &checkpoint, nil
}

// contextUsageRow 是展示占用取舍的一侧取值：Tokens 为该侧给出的上下文占用，Happened 为该值的落库
// 时间（真实测量取助手消息创建时间，估算取压缩检查点创建时间）；零值表示该侧无可用值。
type contextUsageRow struct {
	// Tokens 该侧给出的上下文占用 token
	Tokens int
	// Happened 该值的落库时间，用于与另一侧取更晚者
	Happened time.Time
}
