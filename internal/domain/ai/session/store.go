// Package session 是 Agent 会话聚合的持久化与状态推导层：会话、消息、原生消息载荷、交互卡片、
// 挂起运行与压缩检查点的读写，回滚与分叉，以及交互状态的唯一权威推导（StateOf 全函数与
// CanSend / CanCancel / CanRollback / CanCompact / CanRerunUserInput 五个守卫）。
//
// 消息读写一律以 session_id + tenant_name + user_union_id 三重限定，租户不符按不存在处理；
// 交互状态不落列，只由既有事实推导，禁止各调用点自行拼状态。
package session

import (
	"context"
	"database/sql"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Store 提供 Agent 会话（AgentSession）与消息（AgentMessage）的持久化 CRUD，
// 全部操作基于 GORM（database.DB，即 *gorm.DB）。会话删除时消息在同一事务内级联删除；
// 消息查询默认按会话内 seq 升序，与 LLM 对话顺序一致。
type Store struct {
	// db core 库连接（agent_sessions / agent_messages 读写）。
	db *database.DB
}

// NewStore 构造 Store；db 为空时返回英文错误。
func NewStore(db *database.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("session store: nil database")
	}
	return &Store{db: db}, nil
}

// CreateSession 创建一个新会话，初始状态为 active；slot 为该会话的缺省档位
// (flash/standard/advanced)，空表示生成时按 agent.defaultSlot 参数解析；agentKind 为会话所属
// Agent 类型，空取缺省 knowledge，非法取值直接返回英文错误且不落库。会话来由取普通助手会话。
func (s *Store) CreateSession(ctx context.Context, tenantName, title string, slot models.Slot, agentKind models.AgentKind, userUnionID serializer.HexUUID) (*ai.AgentSession, error) {
	return s.CreateSessionWithOrigin(ctx, tenantName, title, slot, agentKind, models.SessionOriginChat, userUnionID)
}

// CreateSessionWithOrigin 按指定会话来由创建会话；内部运行会话（如周期报告每次运行）以
// periodic_report 创建，从而不出现在 AI 助手会话列表中。
func (s *Store) CreateSessionWithOrigin(ctx context.Context, tenantName, title string, slot models.Slot, agentKind models.AgentKind, origin models.SessionOrigin, userUnionID serializer.HexUUID) (*ai.AgentSession, error) {
	if userUnionID.IsNil() {
		// user_union_id 为 users(union_id) 外键，零值不是合法属主。
		return nil, errors.New("session store: user id is required")
	}
	session := &ai.AgentSession{
		TenantName:  tenantName,
		UserUnionID: userUnionID,
		Title:       title,
		TargetModel: slot,
		Status:      models.SessionStatusActive,
		AgentKind:   agentKind,
		Origin:      origin,
	}
	if err := s.db.WithContext(ctx).Create(session).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return session, nil
}

// CreateChatSessionWithLimit 在会话数量上限内创建一个普通助手会话（origin=chat、status=active），
// 落库字段与 CreateSessionWithOrigin 一致。单事务内先以 FOR UPDATE 锁定属主用户行、把同一用户的
// 配额判定串行化，再统计该租户内该用户的活跃普通会话数：达到 maxSessions 时返回
// contract.ErrSessionQuotaExceeded，不落库；maxSessions <= 0 表示不设上限。归档会话、非 chat 来源的
// 内部运行会话（如周期报告）不计入活跃数，删除会话即释放名额。userUnionID 为空时返回英文错误且
// 不落库。
func (s *Store) CreateChatSessionWithLimit(ctx context.Context, tenantName, title string, slot models.Slot, agentKind models.AgentKind, userUnionID serializer.HexUUID, maxSessions int) (*ai.AgentSession, error) {
	if userUnionID.IsNil() {
		// user_union_id 为 users(union_id) 外键，零值不是合法属主。
		return nil, errors.New("session store: user id is required")
	}
	session := &ai.AgentSession{
		TenantName:  tenantName,
		UserUnionID: userUnionID,
		Title:       title,
		TargetModel: slot,
		Status:      models.SessionStatusActive,
		AgentKind:   agentKind,
		Origin:      models.SessionOriginChat,
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockUserRow(tx, userUnionID); err != nil {
			return err
		}
		if maxSessions > 0 {
			count, countErr := countActiveChatSessions(tx, tenantName, userUnionID)
			if countErr != nil {
				return countErr
			}
			if count >= int64(maxSessions) {
				return contract.ErrSessionQuotaExceeded
			}
		}
		if createErr := tx.Create(session).Error; createErr != nil {
			return errors.WithStack(createErr)
		}
		return nil
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return session, nil
}

// CountActiveChatSessions 统计给定租户内某用户的活跃普通会话数（origin=chat 且 status=active）：
// 归档会话与内部运行会话（如周期报告）不计入，与 ListSessions 的可见口径一致；供视图层在做配额
// 预检（生成主题前早拒）时读取。
func (s *Store) CountActiveChatSessions(ctx context.Context, tenantName string, userUnionID serializer.HexUUID) (int64, error) {
	return countActiveChatSessions(s.db.WithContext(ctx), tenantName, userUnionID)
}

// lockUserRow 在事务内以 FOR UPDATE 锁定属主用户行，使「配额计数 + 插入」按用户串行化，避免计数
// 校验通过后被并发创建超限（同一模式见访问密钥的 CreateWithLimit）。用户行缺失时按内部错误返回：
// user_union_id 是 users 的真外键，调用点必定已持有有效属主。
func lockUserRow(tx *gorm.DB, userUnionID serializer.HexUUID) error {
	var user core.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("union_id").
		Where("union_id = ?", userUnionID).
		First(&user).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// countActiveChatSessions 统计给定租户内某用户的活跃普通会话数（origin=chat 且 status=active）：
// 归档会话与内部运行会话不计入，与 ListSessions 的可见口径一致。
func countActiveChatSessions(tx *gorm.DB, tenantName string, userUnionID serializer.HexUUID) (int64, error) {
	var count int64
	if err := tx.Model(&ai.AgentSession{}).
		Where("tenant_name = ? AND user_union_id = ? AND origin = ? AND status = ?",
			tenantName, userUnionID, models.SessionOriginChat, models.SessionStatusActive).
		Count(&count).Error; err != nil {
		return 0, errors.WithStack(err)
	}
	return count, nil
}

// GetSession 按 ID 查询会话，并限定其属于给定租户与属主用户（跨用户隔离）；不存在时返回
// contract.ErrSessionNotFound。
func (s *Store) GetSession(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID) (*ai.AgentSession, error) {
	var session ai.AgentSession
	err := s.db.WithContext(ctx).
		Where("id = ? AND tenant_name = ? AND user_union_id = ?", id, tenantName, userUnionID).
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrSessionNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &session, nil
}

// ListSessions 列出租户下属于该用户、状态为 active 且会话来由为普通助手的会话，按更新时间
// 倒序（最近活跃在前）；limit/offset 非正数时不限定。归档（archived）等非 active 会话与内部
// 运行会话（如周期报告每次运行的会话）不出现在列表中。
func (s *Store) ListSessions(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, limit, offset int) ([]*ai.AgentSession, error) {
	q := s.db.WithContext(ctx).
		Where("tenant_name = ? AND user_union_id = ? AND status = ? AND origin = ?",
			tenantName, userUnionID, models.SessionStatusActive, models.SessionOriginChat).
		Order("updated_at DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if offset > 0 {
		q = q.Offset(offset)
	}
	var sessions []*ai.AgentSession
	if err := q.Find(&sessions).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return sessions, nil
}

// RenameSession 重命名会话标题，返回更新后的会话；会话不属于给定租户 / 属主用户时返回
// contract.ErrSessionNotFound。
func (s *Store) RenameSession(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID, title string) (*ai.AgentSession, error) {
	session, err := s.GetSession(ctx, id, tenantName, userUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if err := s.db.WithContext(ctx).Model(session).Update("title", title).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return session, nil
}

// UpdateSessionValve 更新会话的审核阀门（each/auto/none），返回更新后的会话；会话不存在时返回
// contract.ErrSessionNotFound。阀门取值合法性由调用方经绑定标签校验，本方法只负责落库。
func (s *Store) UpdateSessionValve(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID, valve models.ReviewValve) (*ai.AgentSession, error) {
	session, err := s.GetSession(ctx, id, tenantName, userUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if err := s.db.WithContext(ctx).Model(session).Update("review_valve", valve).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return session, nil
}

// SetSessionStatus 更新会话状态（如归档），返回更新后的会话；会话不属于给定租户 / 属主用户
// 时返回 contract.ErrSessionNotFound。
func (s *Store) SetSessionStatus(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID, status models.SessionStatus) (*ai.AgentSession, error) {
	session, err := s.GetSession(ctx, id, tenantName, userUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if err := s.db.WithContext(ctx).Model(session).Update("status", status).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return session, nil
}

// DeleteSession 在同一事务内以真实（硬）删除移除会话及其从属数据：会话行连同其消息、
// 持久化交互、压缩检查点、长期记忆与挂起运行现场一并整行删除。会话对各子表均为真 FK
// （ON DELETE CASCADE），但不依赖数据库是否强制外键（如 sqlite 默认关闭），仍显式清理：先删持久化
// 交互与消息、压缩检查点，再删长期记忆（agent_memories）与挂起运行现场（agent_runs），最后经
// Unscoped 硬删会话本身（消息/交互/检查点本就无 deleted_at 列为硬删；记忆与运行现场亦经 Unscoped
// 硬删）。
func (s *Store) DeleteSession(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID) error {
	scope := "session_id = ? AND tenant_name = ? AND user_union_id = ?"
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(scope, id, tenantName, userUnionID).Delete(&ai.AgentInteraction{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where(scope, id, tenantName, userUnionID).Delete(&ai.AgentMessage{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where(scope, id, tenantName, userUnionID).Delete(&ai.AgentSessionCompaction{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where(scope, id, tenantName, userUnionID).Unscoped().Delete(&ai.AgentMemory{}).Error; err != nil {
			return errors.WithStack(err)
		}
		// 挂起现场的图状态字节（agent_checkpoints）以 agent_runs.checkpoint_id 关联，且无外键；
		// 先按该会话运行现场的键清掉，避免会话删除后留下孤儿现场。审批回退快照（redo:<会话ID>:
		// <交互ID>）不挂在 agent_runs 上，按会话前缀一并清理。
		if err := tx.Exec(`DELETE FROM agent_checkpoints WHERE checkpoint_id IN (
			SELECT checkpoint_id FROM agent_runs
			WHERE session_id = ? AND tenant_name = ? AND user_union_id = ? AND checkpoint_id <> '')`,
			id, tenantName, userUnionID).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where("checkpoint_id LIKE ?", RedoCheckpointPrefix(id)+"%").
			Delete(&ai.AgentCheckpoint{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where(scope, id, tenantName, userUnionID).Unscoped().Delete(&ai.AgentRun{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where("id = ? AND tenant_name = ? AND user_union_id = ?", id, tenantName, userUnionID).Unscoped().Delete(&ai.AgentSession{}).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
}

// DB 返回底层数据库句柄，仅供测试与诊断读取原始行（加密列校验等）；生产链路不得使用。
func (s *Store) DB() *database.DB {
	return s.db
}

// TruncateMessagesFromUserMessage 截断会话消息：删除会话内第 userMessageIndex 条（从 1 起，仅按
// 用户消息计数、按 seq 升序定位）用户消息，以及该条之后的全部消息（含助手回复），供
// 「回退 / 删除到某一轮对话」使用。目标用户消息不存在（序号越界）时返回 contract.ErrMessageNotFound。
// 锚点落在被截断区间内的运行现场（agent_runs）一并置为已消费：其锚点消息已删除，现场无从续跑，
// 留着会让前端把已删除回合当作挂起现场。锚点落在被截断区间内的持久化交互（agent_interactions）
// 连同其 redo checkpoint 一并删除：交互卡片依附于助手消息，消息已删而卡片仍留在登记里时，历史回放
// 会把它挂到残留轮次或合成一条空回答，表现为已回退的「推荐的下一步」等卡片刷新后仍在。
// 单事务执行，避免截断中途留下不一致的会话内容。截断落在已压缩区间内（summary_upto_seq ≥ 被截断
// 起始 seq）时，按压缩检查点回退上下文起点：恢复「upto_seq < 起始 seq」的最近一个检查点的摘要与
// 游标，无可用检查点则清空摘要、summary_upto_seq 置 0（回到最开始）；并作废（删除）upto_seq ≥ 起始
// seq 的检查点。截断点尚未被摘要覆盖（summary_upto_seq < 起始 seq）时摘要与游标保持不变。回滚不删除
// 压缩期间抽取的长期记忆（agent_memories），也不做级联删除。后续追加仍按会话 message_seq 单调分配，
// 序号不复用。
func (s *Store) TruncateMessagesFromUserMessage(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, userMessageIndex int) error {
	if userMessageIndex < 1 {
		return errors.New("session store: user message index must be >= 1")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target ai.AgentMessage
		err := tx.Where("session_id = ? AND user_union_id = ? AND role = ?", sessionID, userUnionID, models.MessageRoleUser).
			Order("seq ASC").Offset(userMessageIndex - 1).Limit(1).First(&target).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return contract.ErrMessageNotFound
		}
		if err != nil {
			return errors.WithStack(err)
		}
		// 作废（置为已消费）该会话的全部 pending 挂起现场：截断意味着当前等待回合被整体放弃，现场已无从
		// 续跑；若仍留在登记里，前端刷新 / 重开抽屉探测在途运行时会据其续播，把已删除回合的回答重新拼回
		// 消息区（并闸住输入区）。等待中现在允许直接回滚。
		if err := tx.Model(&ai.AgentRun{}).
			Where("session_id = ? AND user_union_id = ? AND status = ?", sessionID, userUnionID, models.AgentRunStatusPending).
			Update("status", models.AgentRunStatusConsumed).Error; err != nil {
			return errors.WithStack(err)
		}
		// 作废锚点落在被截断区间内的交互（审批 / 问卷 / 下一步）：先按待删消息取回其 ID 集合，再按锚点
		// 定位交互。交互回退用的 checkpoint 快照由交互 ID 派生（见 RedoCheckpointID），随交互一并清理。
		var messageIDs []uint
		if err := tx.Model(&ai.AgentMessage{}).
			Where("session_id = ? AND user_union_id = ? AND seq >= ?", sessionID, userUnionID, target.Seq).
			Pluck("id", &messageIDs).Error; err != nil {
			return errors.WithStack(err)
		}
		if len(messageIDs) > 0 {
			var interactionIDs []uint
			if err := tx.Model(&ai.AgentInteraction{}).
				Where("session_id = ? AND user_union_id = ? AND message_id IN ?", sessionID, userUnionID, messageIDs).
				Pluck("id", &interactionIDs).Error; err != nil {
				return errors.WithStack(err)
			}
			if len(interactionIDs) > 0 {
				keys := make([]string, 0, len(interactionIDs))
				for _, interactionID := range interactionIDs {
					keys = append(keys, RedoCheckpointID(sessionID, interactionID))
				}
				if err := tx.Where("checkpoint_id IN ?", keys).Delete(&ai.AgentCheckpoint{}).Error; err != nil {
					return errors.WithStack(err)
				}
				if err := tx.Where("id IN ?", interactionIDs).Delete(&ai.AgentInteraction{}).Error; err != nil {
					return errors.WithStack(err)
				}
			}
		}
		if err := tx.Where("session_id = ? AND user_union_id = ? AND seq >= ?", sessionID, userUnionID, target.Seq).
			Delete(&ai.AgentMessage{}).Error; err != nil {
			return errors.WithStack(err)
		}
		// 读取会话当前上下文起点（仅取所需两列，避免解密摘要）：截断点落在已压缩区间内时按检查点回退。
		var session ai.AgentSession
		if err := tx.Select("id", "summary_upto_seq").Where("id = ? AND user_union_id = ?", sessionID, userUnionID).
			First(&session).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return contract.ErrSessionNotFound
			}
			return errors.WithStack(err)
		}
		if uint64(session.SummaryUptoSeq) < target.Seq {
			// 回滚点尚未被摘要覆盖：摘要与游标（及其检查点）保持不变。
			return nil
		}
		checkpoint, cpErr := latestCompactionBefore(tx, sessionID, userUnionID, target.Seq)
		if cpErr != nil && !errors.Is(cpErr, contract.ErrMessageNotFound) {
			return errors.WithStack(cpErr)
		}
		// 摘要是密文列，恢复/清空一律走「结构体 + Select」以触发 crypto 序列化器（map 会绕过序列化器
		// 直写明文）；无可用检查点即清空（Summary 置 nil）并回到最开始。
		restore := &ai.AgentSession{Summary: nil, SummaryUptoSeq: 0}
		if checkpoint != nil {
			restore = &ai.AgentSession{Summary: checkpoint.Summary, SummaryUptoSeq: uint(checkpoint.UptoSeq)}
		}
		if err := tx.Model(restore).Where("id = ? AND user_union_id = ?", sessionID, userUnionID).
			Select("summary", "summary_upto_seq").Updates(restore).Error; err != nil {
			return errors.WithStack(err)
		}
		// 作废 upto_seq ≥ 起始 seq 的检查点。
		if err := tx.Where("session_id = ? AND user_union_id = ? AND upto_seq >= ?", sessionID, userUnionID, target.Seq).
			Delete(&ai.AgentSessionCompaction{}).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
}

// BranchSessionFromUserMessage 以第 userMessageIndex 条（从 1 起，仅按用户消息计数、按 seq 升序
// 定位）用户消息所在轮次为结尾，把该会话从最早一条消息起、直到「下一条用户消息之前」的全部消息
// 复制为一个新会话，供前端「分支」使用（新会话可独立演进，源会话不受影响）。目标用户消息不存在
// （序号越界）时返回 contract.ErrMessageNotFound；源会话不属于给定属主用户时返回 contract.ErrSessionNotFound。
// 单事务执行，避免复制中途留下半截会话。新会话归属同一租户与属主，标题为空时沿用源会话标题，
// 档位 / Agent 类型 / 审核阀门与源会话一致，状态 active；滚动摘要不复制（消息 seq 会重新编号，
// 原摘要覆盖范围失去意义）。复制出的消息在新会话内 seq 从 1 连续重新编号（新 session_id 不同，
// 不受 UNIQUE(session_id,user_union_id,seq) 影响），保留 role/message_kind/payload/content/draft/citations/
// skill_id/skill_name/created_at 等载荷，不复制 id 与源 seq。新会话的 message_seq 直接置为复制条数（在插入时一次算好，
// 供后续追加消息从 count+1 继续分配 seq）。会话数量上限与新建会话同一口径：读取源会话后先在事务内锁定
// 属主用户行并统计该租户的活跃普通会话数，达到 maxSessions 时返回 contract.ErrSessionQuotaExceeded
// 且不落库（maxSessions <= 0 表示不设上限）。
func (s *Store) BranchSessionFromUserMessage(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, userMessageIndex int, title string, maxSessions int) (*ai.AgentSession, error) {
	if userMessageIndex < 1 {
		return nil, errors.New("session store: user message index must be >= 1")
	}
	var branched *ai.AgentSession
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 校验源会话归属（id + user_union_id）：不存在或跨用户均视为不存在。这里单独查一次而非并入下方
		// CTE，是因为「源会话不存在」与「用户消息序号越界」在 CTE 里都只表现为插入 0 行、无法区分，
		// 而两者必须返回不同的哨兵错误；这次查询同时顺带取出源标题用于缺省。
		var source ai.AgentSession
		err := tx.Where("id = ? AND user_union_id = ?", sessionID, userUnionID).First(&source).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return contract.ErrSessionNotFound
		}
		if err != nil {
			return errors.WithStack(err)
		}
		// 分支同样占用一个活跃普通会话名额：先锁属主用户行把配额判定串行化，再计数判限。
		// 租户与属主一律取源会话，避免调用方传入的属主与源会话不一致时绕过隔离。
		if err := lockUserRow(tx, source.UserUnionID); err != nil {
			return err
		}
		if maxSessions > 0 {
			count, countErr := countActiveChatSessions(tx, source.TenantName, source.UserUnionID)
			if countErr != nil {
				return countErr
			}
			if count >= int64(maxSessions) {
				return contract.ErrSessionQuotaExceeded
			}
		}
		// 标题为空时沿用源会话标题，非空则用传入值覆盖。
		newTitle := source.Title
		if title != "" {
			newTitle = title
		}

		// 用单条 CTE 完成「定位分支上界 → 插入新会话 → 复制消息 → 回写 message_seq」四步。
		// 消息复制走 INSERT ... SELECT + ROW_NUMBER() 一次成型，SQL 次数为常数次、不随消息条数增长；
		// 整段在同一事务内执行，分支创建要么全成要么全不成。
		//   anchor：作为分支结尾的第 userMessageIndex 条用户消息（仅计 role=user、按 seq 升序）。
		//   bounds：anchor_seq 为该消息 seq（序号越界时为 NULL），upper_seq 为「下一条用户消息」的
		//           seq（不存在则为 NULL，代表复制到会话末尾）；seq 从 1 起，故 NULL 可安全充当「无上界」。
		//   new_session：插入新会话，message_seq 用与 copied 相同的 where 谓词计数一次算出，无需末尾
		//           再执行一次 UPDATE；anchor_seq 为 NULL 时 WHERE 过滤成立即插入 0 行，外层读到空行
		//           即可判定序号越界。
		//   copied：按 seq 升序把范围内消息复制进新会话，seq 用 ROW_NUMBER() 从 1 连续重编号；
		//           message_kind/payload 与 content/draft_json/citations_json 均为原样搬运，原生消息
		//           载荷与正文一并保留（密文列直接搬字节，无需解密再加密）。
		// 源会话的软删除（deleted_at IS NULL）已由上面的 GORM First 过滤，CTE 内无需重复判断。
		row := tx.Raw(`
WITH anchor AS (
    SELECT seq FROM agent_messages
    WHERE session_id = ? AND user_union_id = ? AND role = ?
    ORDER BY seq ASC
    OFFSET ? LIMIT 1
),
bounds AS (
    SELECT
        (SELECT seq FROM anchor) AS anchor_seq,
        (SELECT MIN(m.seq) FROM agent_messages m
         WHERE m.session_id = ? AND m.user_union_id = ? AND m.role = ?
           AND m.seq > (SELECT seq FROM anchor)) AS upper_seq
),
new_session AS (
    INSERT INTO agent_sessions
        (created_at, updated_at, tenant_name, user_union_id, title, target_model, status, agent_kind, origin, review_valve, message_seq)
    SELECT
        NOW(), NOW(), a.tenant_name, a.user_union_id, ?, a.target_model, ?, a.agent_kind, a.origin, a.review_valve,
        (SELECT COUNT(*) FROM agent_messages m
         WHERE m.session_id = ? AND m.user_union_id = ? AND (b.upper_seq IS NULL OR m.seq < b.upper_seq))
    FROM agent_sessions a, bounds b
    WHERE a.id = ? AND a.user_union_id = ? AND b.anchor_seq IS NOT NULL
    RETURNING id, created_at, updated_at, tenant_name, user_union_id, title, target_model, status, agent_kind, origin, review_valve, message_seq
),
copied AS (
    INSERT INTO agent_messages
        (created_at, updated_at, session_id, tenant_name, user_union_id, seq, role, message_kind, payload, content, draft_json, citations_json, prompt_tokens, completion_tokens, total_tokens, elapsed_ms, skill_id, skill_name)
    SELECT
        m.created_at, NOW(), ns.id, m.tenant_name, m.user_union_id, ROW_NUMBER() OVER (ORDER BY m.seq),
        m.role, m.message_kind, m.payload, m.content, m.draft_json, m.citations_json,
        m.prompt_tokens, m.completion_tokens, m.total_tokens, m.elapsed_ms, m.skill_id, m.skill_name
    FROM agent_messages m, bounds b, new_session ns
    WHERE m.session_id = ? AND m.user_union_id = ? AND (b.upper_seq IS NULL OR m.seq < b.upper_seq)
)
SELECT id, created_at, updated_at, tenant_name, user_union_id, title, target_model, status, agent_kind, origin, review_valve, message_seq
FROM new_session
`,
			sessionID, userUnionID, models.MessageRoleUser, userMessageIndex-1,
			sessionID, userUnionID, models.MessageRoleUser,
			newTitle, models.SessionStatusActive,
			sessionID, userUnionID,
			sessionID, userUnionID,
			sessionID, userUnionID,
		).Row()

		var branch ai.AgentSession
		if err := row.Scan(&branch.ID, &branch.CreatedAt, &branch.UpdatedAt, &branch.TenantName,
			&branch.UserUnionID, &branch.Title, &branch.TargetModel, &branch.Status, &branch.AgentKind,
			&branch.Origin, &branch.ReviewValve, &branch.MessageSeq); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return contract.ErrMessageNotFound
			}
			return errors.WithStack(err)
		}
		branched = &branch
		return nil
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return branched, nil
}

// ListInteractionsByKind 按会话内 seq 倒序返回指定类型的交互（限定属主用户），供回退时按调用 ID /
// 中断 ID 定位目标交互；无匹配交互时返回空切片。
func (s *Store) ListInteractionsByKind(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, kind models.InteractionKind) ([]*ai.AgentInteraction, error) {
	var items []*ai.AgentInteraction
	if err := s.db.WithContext(ctx).
		Where("session_id = ? AND user_union_id = ? AND kind = ?", sessionID, userUnionID, kind).
		Order("seq DESC").
		Find(&items).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return items, nil
}

// RewindToInteraction 把会话回退到某条审批 / 问卷交互的挂起状态：删除该交互锚点消息之后的全部消息
// （上次作答后续跑产生的回答）与更晚的交互，把该交互重置为待处理（审批清空决策、问卷清空作答），
// 作废更晚的挂起现场，并以给定参数重建一条指向该锚点的 pending 运行现场——使状态重新落「等待审批 /
// 等待作答」，用户可重新选择，且续跑沿用挂起时的图现场而不是重跑整轮回答。
// 目标交互类型不符、不存在或归属不符时返回 contract.ErrInteractionNotFound；锚点消息缺失返回
// contract.ErrMessageNotFound；回退点已被滚动摘要覆盖时返回 contract.ErrInteractionRewindUnavailable（摘要含被删内容，
// 回退会使上下文口径不一致）。目标已是 pending 时幂等返回 nil。单事务执行，避免回退中途留下
// 不一致状态；事务内按「定位交互与锚点 / 清理锚点之后的记录 / 重置交互 / 重建挂起现场」分步执行。
func (s *Store) RewindToInteraction(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, interactionID uint, rewind InteractionRewind) error {
	if interactionID == 0 {
		return errors.New("session store: unidentified interaction")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		target, err := rewindTargetInteraction(tx, sessionID, userUnionID, interactionID)
		if err != nil {
			return err
		}
		// 已是待处理：现场本就在等待该交互，无需回退（前端据此刷新后即可重新作答 / 决策）。
		if target.Status == models.InteractionStatusPending {
			return nil
		}
		anchor, err := rewindAnchorMessage(tx, sessionID, userUnionID, target)
		if err != nil {
			return err
		}
		if err := ensureAnchorNotSummarized(tx, sessionID, userUnionID, anchor); err != nil {
			return err
		}
		if err := purgeAfterRewindAnchor(tx, sessionID, userUnionID, target, anchor); err != nil {
			return err
		}
		if err := resetRewoundInteraction(tx, target, rewind.PayloadJSON); err != nil {
			return err
		}
		if err := purgeCompactionsFromAnchor(tx, sessionID, userUnionID, anchor); err != nil {
			return err
		}
		return rebuildRewoundRun(tx, sessionID, userUnionID, target, anchor, rewind)
	})
}

// AppendInteraction 在单事务内追加一条持久化交互（审批 / 问卷 / 下一步）：先校验会话属于该属主用户，
// 再按会话内已有最大 seq 分配下一个序号（从 1 起），赋给 item.Seq 后落库。Kind / Status 由调用方给出，
// 合法取值由列约束（not null + CHECK）与缺省值保证；Payload 由调用方以 crypto 序列化器包装
// （serializer.NewCrypto(业务 JSON)）。
// item 为空或 Kind 为空时返回英文错误；会话不存在（含归属不符）时返回 contract.ErrSessionNotFound。
func (s *Store) AppendInteraction(ctx context.Context, item *ai.AgentInteraction) (*ai.AgentInteraction, error) {
	if item == nil {
		return nil, errors.New("session store: nil interaction")
	}
	if item.Kind == "" {
		return nil, errors.New("session store: interaction with empty kind")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sessions int64
		if err := tx.Model(&ai.AgentSession{}).
			Where("id = ? AND user_union_id = ?", item.SessionID, item.UserUnionID).
			Count(&sessions).Error; err != nil {
			return errors.WithStack(err)
		}
		if sessions == 0 {
			return contract.ErrSessionNotFound
		}
		var maxSeq uint64
		if err := tx.Model(&ai.AgentInteraction{}).
			Where("session_id = ? AND user_union_id = ?", item.SessionID, item.UserUnionID).
			Select("COALESCE(MAX(seq), 0)").
			Scan(&maxSeq).Error; err != nil {
			return errors.WithStack(err)
		}
		item.Seq = maxSeq + 1
		if err := tx.Create(item).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return item, nil
}

// ListInteractions 按会话内 seq 升序返回会话的全部持久化交互，并限定属主用户；无交互时返回空切片。
// 供刷新 / 重进会话时把已作答的审批、问卷与下一步卡片一并重建。
func (s *Store) ListInteractions(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID) ([]*ai.AgentInteraction, error) {
	var items []*ai.AgentInteraction
	if err := s.db.WithContext(ctx).
		Where("session_id = ? AND user_union_id = ?", sessionID, userUnionID).
		Order("seq ASC").
		Find(&items).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return items, nil
}

// ListInteractionsByAnchors 按会话内 seq 升序返回锚点消息落在指定集合内的交互（限定属主用户）。
// includeUnanchored 为 true 时一并返回空锚点（message_id = 0）的交互——仅历史快照的末页需要，
// 更早的页不把无锚点交互挂到页尾。anchors 为空且 includeUnanchored 为 false 时返回空切片。
func (s *Store) ListInteractionsByAnchors(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, anchors []uint, includeUnanchored bool) ([]*ai.AgentInteraction, error) {
	q := s.db.WithContext(ctx).Where("session_id = ? AND user_union_id = ?", sessionID, userUnionID)
	switch {
	case includeUnanchored && len(anchors) > 0:
		q = q.Where("(message_id = 0 OR message_id IN ?)", anchors)
	case includeUnanchored:
		q = q.Where("message_id = 0")
	case len(anchors) > 0:
		q = q.Where("message_id IN ?", anchors)
	default:
		return []*ai.AgentInteraction{}, nil
	}
	var items []*ai.AgentInteraction
	if err := q.Order("seq ASC").Find(&items).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return items, nil
}

// UpdateInteractionStatus 更新一条持久化交互的状态（pending/answered/cancelled），按交互 ID + 属主
// 用户定位；payload 非 nil 时一并替换业务 JSON（以 crypto 序列化器加密后经「结构体 + Select」写入，
// map 形式会绕过序列化器把明文直写库），nil 表示只更新状态、保留原载荷。
// id 为 0 或 status 为空时返回英文错误；目标交互不存在（含归属不符）时返回 contract.ErrInteractionNotFound。
func (s *Store) UpdateInteractionStatus(ctx context.Context, id uint, userUnionID serializer.HexUUID, status models.InteractionStatus, payload []byte) error {
	if id == 0 {
		return errors.New("session store: unidentified interaction")
	}
	if status == "" {
		return errors.New("session store: interaction status is empty")
	}
	update := &ai.AgentInteraction{Status: status}
	columns := []string{"status"}
	if payload != nil {
		update.Payload = serializer.NewCrypto(payload)
		columns = append(columns, "payload")
	}
	res := s.db.WithContext(ctx).Model(update).
		Where("id = ? AND user_union_id = ?", id, userUnionID).
		Select(columns).
		Updates(update)
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrInteractionNotFound
	}
	return nil
}

// AppendMessage 在单事务内追加一条消息到会话：先以会话行的 message_seq 计数列原子分配一个 seq
// （并发追加以该计数列为锁点全局串行，不重复），赋给 msg.Seq 后再落库。msg 为空时返回英文错误；
// 会话不存在或不属于消息携带的租户 / 属主用户时返回 contract.ErrSessionNotFound。
func (s *Store) AppendMessage(ctx context.Context, msg *ai.AgentMessage) (*ai.AgentMessage, error) {
	if msg == nil {
		return nil, errors.New("session store: nil message")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		seq, err := allocateMessageSeq(tx, msg.SessionID, msg.TenantName, msg.UserUnionID, 1)
		if err != nil {
			return errors.WithStack(err)
		}
		msg.Seq = seq
		if err := tx.Create(msg).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return msg, nil
}

// GetMessage 按消息 ID 查询一条消息（限定租户与属主用户），供运行层取回问卷锚点行上的载荷；
// 不存在（含归属不符）时返回 contract.ErrMessageNotFound。
func (s *Store) GetMessage(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID) (*ai.AgentMessage, error) {
	if id == 0 {
		return nil, errors.New("session store: unidentified message")
	}
	var msg ai.AgentMessage
	err := s.db.WithContext(ctx).Where("id = ? AND tenant_name = ? AND user_union_id = ?", id, tenantName, userUnionID).First(&msg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrMessageNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &msg, nil
}

// AssistantSeqAtMessage 返回指定助手消息（id）在所属会话内的 seq，供手动压缩把折叠上界定位到该助手
// 回答；该消息不存在、不属于该会话的租户与属主，或不是助手消息时返回 contract.ErrMessageNotFound。按角色
// 过滤而非按「第 N 轮」定位：折叠边界以选中的助手回答为准，与前端选中的那条消息一一对应。
func (s *Store) AssistantSeqAtMessage(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, messageID uint) (uint64, error) {
	var message ai.AgentMessage
	err := s.db.WithContext(ctx).
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND id = ? AND role = ?", sessionID, tenantName, userUnionID, messageID, models.MessageRoleAssistant).
		First(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, contract.ErrMessageNotFound
	}
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return message.Seq, nil
}

// UpdateAssistantMessage 原地更新一条已落库的助手消息（按消息 ID 定位，并限定属主用户），供运行
// 途中把阶段性落库的那一行继续累积正文，以及运行终结时写入生命周期终态阶段（phase：done / failed /
// cancelled / suspended）。不重分配 seq，故消息在会话内的顺序与只读游标不变。必须用「结构体 + Select」
// 写这几列（正文 / 草稿 / 引用为密文列，走 crypto 序列化器；map 形式会绕过序列化器把明文直写库，见
// UpdateSummaryAndCheckpoint）。思考 / 问卷 / 授权清单不对应消息列，展示事实由事件块与
// agent_interactions 承载。msg 为空或 ID 为 0 时返回英文错误；目标消息不存在（含归属不符）时返回
// contract.ErrMessageNotFound。
func (s *Store) UpdateAssistantMessage(ctx context.Context, msg *ai.AgentMessage) error {
	if msg == nil || msg.ID == 0 {
		return errors.New("session store: nil or unidentified message")
	}
	update := &ai.AgentMessage{
		Content:          msg.Content,
		DraftJSON:        msg.DraftJSON,
		CitationsJSON:    msg.CitationsJSON,
		PromptTokens:     msg.PromptTokens,
		CompletionTokens: msg.CompletionTokens,
		TotalTokens:      msg.TotalTokens,
		ElapsedMs:        msg.ElapsedMs,
		Phase:            msg.Phase,
	}
	columns := []string{"content", "draft_json", "citations_json", "prompt_tokens", "completion_tokens", "total_tokens", "elapsed_ms", "phase"}
	res := s.db.WithContext(ctx).Model(update).
		Where("id = ? AND tenant_name = ? AND user_union_id = ?", msg.ID, msg.TenantName, msg.UserUnionID).
		Select(columns).
		Updates(update)
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrMessageNotFound
	}
	return nil
}

// DeleteMessage 硬删除一条消息行（按消息 ID 定位，并限定租户与属主用户），供回合在「本次流以挂起
// 结束」时回收其阶段性落库的那一行：挂起不是终局，续跑会把本回合已外发的正文并回最终 done，留着
// 这一行会在续跑结束后形成同一回合的两条助手消息。消息行本无 deleted_at 列（见 DeleteSession），
// 故这里即硬删；目标行不存在（含归属不符）时返回 contract.ErrMessageNotFound。
func (s *Store) DeleteMessage(ctx context.Context, id uint, tenantName string, userUnionID serializer.HexUUID) error {
	if id == 0 {
		return errors.New("session store: unidentified message")
	}
	res := s.db.WithContext(ctx).
		Where("id = ? AND tenant_name = ? AND user_union_id = ?", id, tenantName, userUnionID).
		Delete(&ai.AgentMessage{})
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrMessageNotFound
	}
	return nil
}

// ListMessages 分页列出会话（限定租户与属主用户）消息（按会话内 seq 升序）；limit/offset 非正数时
// 不限定。
func (s *Store) ListMessages(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, limit, offset int) ([]*ai.AgentMessage, error) {
	q := s.db.WithContext(ctx).Where("session_id = ? AND tenant_name = ? AND user_union_id = ?", sessionID, tenantName, userUnionID).Order("seq ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if offset > 0 {
		q = q.Offset(offset)
	}
	var messages []*ai.AgentMessage
	if err := q.Find(&messages).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return messages, nil
}

// HistoryMessages 返回会话最近 maxCount 条消息（限定租户与属主用户，按会话内 seq 升序返回，最新在
// 后），供注入 LLM 上下文保持对话顺序；maxCount 非正数时返回全部消息。
func (s *Store) HistoryMessages(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, maxCount int) ([]*ai.AgentMessage, error) {
	q := s.db.WithContext(ctx).Where("session_id = ? AND tenant_name = ? AND user_union_id = ?", sessionID, tenantName, userUnionID)
	if maxCount > 0 {
		q = q.Order("seq DESC").Limit(maxCount)
	} else {
		q = q.Order("seq ASC")
	}
	var messages []*ai.AgentMessage
	if err := q.Find(&messages).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	// 倒序取最近 maxCount 条后反转回升序，与对话顺序一致。
	for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
		messages[i], messages[j] = messages[j], messages[i]
	}
	return messages, nil
}

// UserMessageAnchor 是会话内一条用户消息的轻量定位锚点：只含消息主键与 seq，供历史快照按
// 用户提问轮次分页时计算页窗口，不读取正文、载荷与技能列。
type UserMessageAnchor struct {
	// ID 消息主键
	ID uint
	// Seq 消息在会话内的序号（从 1 起）
	Seq uint64
}

// ListUserMessageAnchors 按会话内 seq 升序返回全部用户消息锚点（限定租户与属主用户）；只取
// id / seq 两列，使分页窗口计算的成本随提问条数而非会话消息总量增长。
func (s *Store) ListUserMessageAnchors(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) ([]UserMessageAnchor, error) {
	var anchors []UserMessageAnchor
	if err := s.db.WithContext(ctx).
		Model(&ai.AgentMessage{}).
		Select("id", "seq").
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND role = ?", sessionID, tenantName, userUnionID, models.MessageRoleUser).
		Order("seq ASC").
		Scan(&anchors).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return anchors, nil
}

// ListUserQuestions 按会话内 seq 升序返回全部用户消息（限定租户与属主用户），只取提问导航所需
// 的列：主键、seq、正文、技能快照与创建时间；不读取助手消息、载荷与内容块。正文取 Content 列
// （追加原生消息时已由载荷回填）。
func (s *Store) ListUserQuestions(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) ([]*ai.AgentMessage, error) {
	var messages []*ai.AgentMessage
	if err := s.db.WithContext(ctx).
		Select("id", "seq", "content", "skill_id", "skill_name", "created_at").
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND role = ?", sessionID, tenantName, userUnionID, models.MessageRoleUser).
		Order("seq ASC").
		Find(&messages).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return messages, nil
}

// ListMessagesAfter 返回会话中 seq 大于 afterSeq 的消息（限定租户与属主用户，按会话内 seq 升序），
// 供会话压缩取出「游标之后尚未摘要的全部消息」。
func (s *Store) ListMessagesAfter(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, afterSeq uint) ([]*ai.AgentMessage, error) {
	var messages []*ai.AgentMessage
	if err := s.db.WithContext(ctx).
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND seq > ?", sessionID, tenantName, userUnionID, afterSeq).
		Order("seq ASC").Find(&messages).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return messages, nil
}

// ListMessagesBefore 返回会话中 afterSeq 与 beforeSeq 之间的消息（afterSeq < seq < beforeSeq，限定命名
// 空间与属主用户，按会话内 seq 升序），供滚动摘要取出「窗口外且尚未摘要」的消息（窗口最旧消息 seq 作
// 上界）。
func (s *Store) ListMessagesBefore(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, beforeSeq uint, afterSeq uint) ([]*ai.AgentMessage, error) {
	var messages []*ai.AgentMessage
	if err := s.db.WithContext(ctx).
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND seq > ? AND seq < ?", sessionID, tenantName, userUnionID, afterSeq, beforeSeq).
		Order("seq ASC").Find(&messages).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return messages, nil
}

// ConversationTail 返回会话尾部的收敛事实：最后一条消息的角色与最近一条助手消息的生命周期
// 阶段（限定租户与属主用户）。「最后一条消息是用户消息」表示最近一轮提问没有任何助手产出
// （进程重启、回合在落库前中断），状态推导据此给出「上一次回答已中断」而不是默认的成功；
// 「最近一条助手消息的阶段」使刷新 / 重启后的状态与持久化事实同源，不再只依赖仅存在于内存的
// 末次错误。阶段恒为 agent_messages.phase 的合法枚举成员：会话没有助手行时为 none。
// 会话没有任何消息时返回 contract.ErrMessageNotFound。
func (s *Store) ConversationTail(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (models.MessageRole, models.AgentRunPhase, error) {
	var tail ai.AgentMessage
	err := s.db.WithContext(ctx).
		Select("role").
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ?", sessionID, tenantName, userUnionID).
		Order("seq DESC").
		First(&tail).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", models.AgentRunPhaseNone, contract.ErrMessageNotFound
	}
	if err != nil {
		return "", models.AgentRunPhaseNone, errors.WithStack(err)
	}
	var assistant ai.AgentMessage
	err = s.db.WithContext(ctx).
		Select("phase").
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND role = ?", sessionID, tenantName, userUnionID, models.MessageRoleAssistant).
		Order("seq DESC").
		First(&assistant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tail.Role, models.AgentRunPhaseNone, nil
	}
	if err != nil {
		return "", models.AgentRunPhaseNone, errors.WithStack(err)
	}
	return tail.Role, assistant.Phase, nil
}

// LatestAssistantMessage 返回会话最近一条助手消息（含草稿/引用载荷），并限定租户与属主用户；
// 不存在时返回 contract.ErrMessageNotFound。
func (s *Store) LatestAssistantMessage(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (*ai.AgentMessage, error) {
	var msg ai.AgentMessage
	err := s.db.WithContext(ctx).
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND role = ?", sessionID, tenantName, userUnionID, models.MessageRoleAssistant).
		Order("seq DESC").
		First(&msg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrMessageNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &msg, nil
}

// AppendNativeMessage 在单事务内追加一条承载 eino 原生消息载荷的消息：先复用会话行的 message_seq
// 计数列原子分配一个 seq（与 AppendMessage 同一分配口径），赋给 msg.Seq 后再落库。Payload 由调用方
// 以 crypto 序列化器包装（serializer.NewCrypto(原生消息 JSON)）。
// Content 为空且提供了 Payload 时，按 MessageKind 解码载荷并回填正文，使滚动摘要与消息列表仍可读取
// 原生消息的文本；解码失败时保持 Content 为空，不影响追加。
// msg 为空时返回英文错误；会话不存在或不属于消息携带的租户 / 属主用户时返回 contract.ErrSessionNotFound。
func (s *Store) AppendNativeMessage(ctx context.Context, msg *ai.AgentMessage) (*ai.AgentMessage, error) {
	if msg == nil {
		return nil, errors.New("session store: nil message")
	}
	backfillContentFromPayload(msg)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		seq, err := allocateMessageSeq(tx, msg.SessionID, msg.TenantName, msg.UserUnionID, 1)
		if err != nil {
			return errors.WithStack(err)
		}
		msg.Seq = seq
		if err := tx.Create(msg).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return msg, nil
}

// ListNativeMessages 返回会话最近 maxCount 条消息（限定租户与属主用户，按会话内 seq 升序返回，最新
// 在后）；maxCount 非正数时返回全部消息。每条消息的 Payload 为原生消息 JSON（经 crypto 解密后由调用方
// 按 MessageKind 反序列化）；仅含 Content 的行也会返回，调用方按需回退。
func (s *Store) ListNativeMessages(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, maxCount int) ([]*ai.AgentMessage, error) {
	q := s.db.WithContext(ctx).Where("session_id = ? AND tenant_name = ? AND user_union_id = ?", sessionID, tenantName, userUnionID)
	limited := maxCount > 0
	if limited {
		q = q.Order("seq DESC").Limit(maxCount)
	} else {
		q = q.Order("seq ASC")
	}
	var messages []*ai.AgentMessage
	if err := q.Find(&messages).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	if limited {
		// 倒序取最近 maxCount 条后反转回升序，与对话顺序一致。
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}
	return messages, nil
}

// UpdateNativeMessage 原地更新一条已落库的消息（按消息 ID + 会话 ID + 租户 + 属主用户定位），供运行
// 途中累积原生消息载荷以及终结时写入引用、用量与生命周期终态阶段。不重分配 seq，故消息在会话内的顺序
// 不变。必须用「结构体 + Select」写这几列（Payload / CitationsJSON 为密文列，走 crypto 序列化器；
// map 形式会绕过序列化器把明文直写库）。MessageKind / Phase 由调用方显式给出，两列的合法取值由列约束
// 与枚举类保证，本函数不做判空兜底。
// msg 为空、ID 或 SessionID 为 0 时返回英文错误；目标消息不存在（含归属不符）时返回 contract.ErrMessageNotFound。
func (s *Store) UpdateNativeMessage(ctx context.Context, msg *ai.AgentMessage) error {
	if msg == nil || msg.ID == 0 || msg.SessionID == 0 {
		return errors.New("session store: nil or unidentified message")
	}
	update := &ai.AgentMessage{
		MessageKind:      msg.MessageKind,
		Payload:          msg.Payload,
		CitationsJSON:    msg.CitationsJSON,
		PromptTokens:     msg.PromptTokens,
		CompletionTokens: msg.CompletionTokens,
		TotalTokens:      msg.TotalTokens,
		ElapsedMs:        msg.ElapsedMs,
		Phase:            msg.Phase,
	}
	columns := []string{"message_kind", "payload", "citations_json", "prompt_tokens", "completion_tokens", "total_tokens", "elapsed_ms", "phase"}
	res := s.db.WithContext(ctx).Model(update).
		Where("id = ? AND session_id = ? AND tenant_name = ? AND user_union_id = ?", msg.ID, msg.SessionID, msg.TenantName, msg.UserUnionID).
		Select(columns).
		Updates(update)
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrMessageNotFound
	}
	return nil
}

// SetMessagePhase 只更新一条已落库消息的生命周期阶段（按消息 ID + 会话 + 租户 + 属主用户定位），
// 不触碰载荷与用量：运行期用它把「已被后继消息接替」的中间助手行从 running 回落为 none，使任何
// 时刻只有正在生成的那一行是 running。目标消息不存在（含归属不符）时返回 contract.ErrMessageNotFound。
func (s *Store) SetMessagePhase(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, messageID uint, phase models.AgentRunPhase) error {
	res := s.db.WithContext(ctx).Model(&ai.AgentMessage{}).
		Where("id = ? AND session_id = ? AND tenant_name = ? AND user_union_id = ?", messageID, sessionID, tenantName, userUnionID).
		Update("phase", phase)
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrMessageNotFound
	}
	return nil
}

// ConvergeInterruptedMessages 把仍停在 running 阶段的助手消息收敛为 failed，返回受影响行数。
//
// 运行期中间消息以 running 增量落库（会话轮次收口时原地改成终态），因此进程启动时不存在本进程的
// 在途回合：此时仍为 running 的行必然是上一次进程生命周期里中断的回合。收敛使持久事实与界面口径
// 一致（「上一次回答已中断」），并让模型历史不再看到一条假装仍在生成的助手消息。
func (s *Store) ConvergeInterruptedMessages(ctx context.Context) (int64, error) {
	res := s.db.WithContext(ctx).Model(&ai.AgentMessage{}).
		Where("phase = ?", models.AgentRunPhaseRunning).
		Update("phase", models.AgentRunPhaseFailed)
	if res.Error != nil {
		return 0, errors.WithStack(res.Error)
	}
	return res.RowsAffected, nil
}

// SetPendingInterrupt 写入会话当前挂起的根 interrupt ID（传空串即清除挂起），会话按 id + 属主用户
// 定位；会话不存在（含归属不符）时返回 contract.ErrSessionNotFound。
func (s *Store) SetPendingInterrupt(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, interruptID string) error {
	res := s.db.WithContext(ctx).Model(&ai.AgentSession{}).
		Where("id = ? AND user_union_id = ?", sessionID, userUnionID).
		Update("pending_interrupt_id", interruptID)
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrSessionNotFound
	}
	return nil
}

// GetPendingInterrupt 读取会话当前挂起的根 interrupt ID（无挂起时为空串），会话按 id + 属主用户
// 定位；会话不存在（含归属不符）时返回 contract.ErrSessionNotFound。
func (s *Store) GetPendingInterrupt(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID) (string, error) {
	var session ai.AgentSession
	err := s.db.WithContext(ctx).
		Select("pending_interrupt_id").
		Where("id = ? AND user_union_id = ?", sessionID, userUnionID).
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", contract.ErrSessionNotFound
	}
	if err != nil {
		return "", errors.WithStack(err)
	}
	return session.PendingInterruptID, nil
}

// SaveAgentRun 创建一行运行现场（状态为 pending），承载挂起时刻的运行现场。
func (s *Store) SaveAgentRun(ctx context.Context, run *ai.AgentRun) error {
	if run == nil {
		return errors.New("session store: nil agent run")
	}
	if run.UserUnionID.IsNil() || run.SessionID == 0 {
		// user_union_id / session_id 均为外键，零值不是合法引用。
		return errors.New("session store: agent run requires a user and a session")
	}
	if err := s.db.WithContext(ctx).Create(run).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// ClaimAgentRun 认领一次恢复请求对应的运行现场：以（会话 ID、租户、属主用户）为查询条件，优先
// 取该会话最新的 pending 现场，无 pending 时再取最新一行用于区分「不存在 / 已消费」——回退（reanswer）
// 会把较早的问卷现场重置为 pending 并把更晚的现场置为已消费，故必须按状态优先而非单纯按 id 取最新，
// 否则会认领到已消费的现场。归属不符的行在查询阶段即被过滤，表现为「不存在」；随后校验状态，通过后
// 原子置为 consumed（并发双提交只有一方成功）并返回该现场。挂起现场不设过期：无大模型调用在跑即无
// 生命周期需要管理，只要会话未删除，任何时间都可恢复。失败类别见包级哨兵
// contract.ErrAgentRunNotFound / contract.ErrAgentRunConsumed，供上层映射业务码。
func (s *Store) ClaimAgentRun(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (*ai.AgentRun, error) {
	scope := "session_id = ? AND tenant_name = ? AND user_union_id = ?"
	var run ai.AgentRun
	err := s.db.WithContext(ctx).
		Where(scope+" AND status = ?", sessionID, tenantName, userUnionID, models.AgentRunStatusPending).
		Order("id DESC").
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 无 pending 现场：取最新一行只为区分「已消费 / 不存在」，不参与认领。
		err = s.db.WithContext(ctx).
			Where(scope, sessionID, tenantName, userUnionID).
			Order("id DESC").
			First(&run).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, contract.ErrAgentRunNotFound
		}
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if run.Status != models.AgentRunStatusPending {
		return nil, contract.ErrAgentRunConsumed
	}
	res := s.db.WithContext(ctx).Model(&ai.AgentRun{}).
		Where("id = ? AND status = ?", run.ID, models.AgentRunStatusPending).
		Update("status", models.AgentRunStatusConsumed)
	if res.Error != nil {
		return nil, errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, contract.ErrAgentRunConsumed
	}
	return &run, nil
}

// prepareClientToolCall 处理一次 client 来源工具调用：仅当本次运行有持久化会话且具备审批通道时，
// 原样登记待执行调用（工具名与入参文本，后端不做解释），待本轮结束统一挂起；否则返回回灌给模型的
// 英文错误文本，此时不产生任何 ToolRequest。api_invoke 是唯一例外：其目标接口必须由后端按能力
// SetAgentRunAnchor 把挂起锚点消息 ID 回写到运行现场：挂起时 wrapPersist 写好承载本回合最终回答（问卷
// 挂起还承载问卷载荷）的助手消息行后调用，使续跑能原地终态化该行、回退接口能据锚点截断其后消息。现场
// 不存在（含归属不符）时返回 contract.ErrAgentRunNotFound。
func (s *Store) SetAgentRunAnchor(ctx context.Context, runID, anchorMessageID uint) error {
	if runID == 0 {
		return errors.New("session store: unidentified agent run")
	}
	res := s.db.WithContext(ctx).Model(&ai.AgentRun{}).
		Where("id = ?", runID).
		Update("anchor_message_id", anchorMessageID)
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return contract.ErrAgentRunNotFound
	}
	return nil
}

// LatestRunByAnchor 返回某会话内锚定到指定助手消息的最新运行现场（含已消费），供「重新审批」回退时
// 沿用原回合使用的档位；现场不存在（含归属不符）时返回 contract.ErrAgentRunNotFound。
func (s *Store) LatestRunByAnchor(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, anchorMessageID uint) (*ai.AgentRun, error) {
	if anchorMessageID == 0 {
		return nil, contract.ErrAgentRunNotFound
	}
	var run ai.AgentRun
	err := s.db.WithContext(ctx).
		Where("session_id = ? AND user_union_id = ? AND anchor_message_id = ?", sessionID, userUnionID, anchorMessageID).
		Order("id DESC").
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrAgentRunNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &run, nil
}

// AbortPendingRun 中止一个「等待中」会话的挂起现场（用户点击停止）：作废该会话最近一条 pending 现场
// （置为 consumed），并把其锚点助手消息的终局阶段置为 cancelled，使状态推导回落 `暂停/用户中止`。
// 无 pending 现场（已消费 / 不存在）时幂等返回 nil——重复中止不报错。单事务执行，避免现场与
// 锚点消息中途不一致。不删除任何消息、长期记忆与压缩检查点。
func (s *Store) AbortPendingRun(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run ai.AgentRun
		err := tx.Where("session_id = ? AND user_union_id = ? AND status = ?", sessionID, userUnionID, models.AgentRunStatusPending).
			Order("id DESC").First(&run).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Model(&ai.AgentRun{}).Where("id = ?", run.ID).
			Update("status", models.AgentRunStatusConsumed).Error; err != nil {
			return errors.WithStack(err)
		}
		if run.AnchorMessageID != 0 {
			if err := tx.Model(&ai.AgentMessage{}).
				Where("id = ? AND user_union_id = ?", run.AnchorMessageID, userUnionID).
				Update("phase", models.AgentRunPhaseCancelled).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		return nil
	})
}

// LatestConsumedRun 返回该会话最新一条已消费（status=consumed）的运行现场，供「挂起现场被并发 / 手动
// 认领后仍可补偿重开」取回原始现场；无已消费现场时返回 contract.ErrAgentRunNotFound。
func (s *Store) LatestConsumedRun(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (*ai.AgentRun, error) {
	var run ai.AgentRun
	err := s.db.WithContext(ctx).
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND status = ?",
			sessionID, tenantName, userUnionID, models.AgentRunStatusConsumed).
		Order("id DESC").
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, contract.ErrAgentRunNotFound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &run, nil
}

// ReopenRun 以一条已消费的运行现场为模板补偿重开一条 pending 现场：锚点消息、档位、块水位线与引用
// 复制自 source，待执行调用按入参加密重写，checkpoint 指向调用方新写入的现场键，reopened_from_id 记录
// 来源行（仅审计）。单事务内先以 FOR UPDATE 锁定会话行，把同一会话的重开串行化：若该会话已存在
// pending 现场（并发重的另一方已建成），直接返回该行、不重复建行；建行成功后把会话的
// pending_interrupt_id 置为入参（与 SetPendingInterrupt 同一写法）。source 或其会话 ID 缺失时返回英文错误；
// 会话不存在（含归属不符）时返回 contract.ErrSessionNotFound。
func (s *Store) ReopenRun(ctx context.Context, source *ai.AgentRun, checkpointID string, pendingCallsJSON []byte, pendingInterruptID string) (*ai.AgentRun, error) {
	if source == nil || source.SessionID == 0 {
		return nil, errors.New("session store: nil or unidentified source agent run")
	}
	var reopened *ai.AgentRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session ai.AgentSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").
			Where("id = ? AND user_union_id = ?", source.SessionID, source.UserUnionID).
			First(&session).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return contract.ErrSessionNotFound
			}
			return errors.WithStack(err)
		}
		var pending ai.AgentRun
		existingErr := tx.Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND status = ?",
			source.SessionID, source.TenantName, source.UserUnionID, models.AgentRunStatusPending).
			Order("id DESC").
			First(&pending).Error
		if existingErr == nil {
			// 已有 pending 现场：重开目标已达成，直接沿用该行（其挂起中断 ID 由建成方写入）。
			reopened = &pending
			return nil
		}
		if !errors.Is(existingErr, gorm.ErrRecordNotFound) {
			return errors.WithStack(existingErr)
		}
		run := &ai.AgentRun{
			TenantName:       source.TenantName,
			UserUnionID:      source.UserUnionID,
			SessionID:        source.SessionID,
			Status:           models.AgentRunStatusPending,
			Slot:             source.Slot,
			AnchorMessageID:  source.AnchorMessageID,
			BlockWatermark:   source.BlockWatermark,
			CheckpointID:     checkpointID,
			ReopenedFromID:   source.ID,
			PendingCallsJSON: serializer.NewCrypto(pendingCallsJSON),
		}
		// 引用按字节复制：与来源行解耦，后续任一侧被清理都不影响本行。
		if source.CitationsJSON != nil {
			run.CitationsJSON = serializer.NewCrypto(source.CitationsJSON.Value())
		}
		if err := tx.Create(run).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Model(&ai.AgentSession{}).
			Where("id = ? AND user_union_id = ?", source.SessionID, source.UserUnionID).
			Update("pending_interrupt_id", pendingInterruptID).Error; err != nil {
			return errors.WithStack(err)
		}
		reopened = run
		return nil
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return reopened, nil
}

// UpdateSummaryAndCheckpoint 在单事务内推进会话的滚动摘要：更新 agent_sessions 的 summary 与
// summary_upto_seq，并追加一条 agent_session_compactions 压缩检查点（记录推进后的游标、摘要全文与
// 展示度量，供回滚逐级回退 start bound，以及刷新后回显历史压缩记录）。reason 取 rolling（静默滚动）/
// auto（自动压缩）/ manual（手动压缩）；metrics 为该次推进的真实展示度量（三种原因都必须填真值，
// 取值与是否展示无关——是否回显交由读取侧按 reason 决定）。
// 摘要经 crypto 序列化器加密落库，故会话更新必须以「结构体 + Select」写这两列、不触碰其它字段
// （避免并发改写会话标题/档位等；map 形式会绕过序列化器把明文直写库）；检查点同样是密文列，走
// Create 结构体路径加密。session 必须带有 ID / UserUnionID / TenantName（调用点均持有已加载的会话）。
func (s *Store) UpdateSummaryAndCheckpoint(ctx context.Context, session *ai.AgentSession, summary string, uptoSeq uint, reason string, metrics contract.CompactionMetrics) error {
	if session == nil {
		return errors.New("session store: nil session")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		update := &ai.AgentSession{
			Summary:        serializer.NewCrypto([]byte(summary)),
			SummaryUptoSeq: uptoSeq,
		}
		if err := tx.Model(update).
			Where("id = ? AND user_union_id = ?", session.ID, session.UserUnionID).
			Select("summary", "summary_upto_seq").
			Updates(update).Error; err != nil {
			return errors.WithStack(err)
		}
		checkpoint := &ai.AgentSessionCompaction{
			TenantName:   session.TenantName,
			SessionID:    session.ID,
			UserUnionID:  session.UserUnionID,
			UptoSeq:      uint64(uptoSeq),
			Summary:      serializer.NewCrypto([]byte(summary)),
			Reason:       reason,
			TokensBefore: metrics.TokensBefore,
			// 无真实测量时阈值判定按窗口消息估算占用，检查点据该标记区分「测量」与「估算」
			TokensBeforeEstimated: metrics.TokensBeforeEstimated,
			// 记录本次推进时生效的预算，供面板把压缩前占用与触发预算对照
			BudgetTokens: metrics.BudgetTokens,
			FoldedCount:  metrics.FoldedCount,
			TokensAfter:  metrics.TokensAfter,
		}
		if err := tx.Create(checkpoint).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
}

// ListCompactions 返回会话内按 upto_seq 升序的全部压缩检查点（限定属主用户），供消息列表在刷新后
// 回显历史压缩记录。仅取展示所需列——刻意不 Select summary，避免为回显而无谓解密摘要；
// created_at 供调用方把「压缩完成时刻」作为压缩后首个真实测量的时间分界。
func (s *Store) ListCompactions(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID) ([]*ai.AgentSessionCompaction, error) {
	return s.ListCompactionsInRange(ctx, sessionID, userUnionID, 0, 0)
}

// ListCompactionsInRange 返回 upto_seq 落在 [fromSeq, toSeq] 的压缩检查点（限定属主用户，按
// upto_seq 升序）；fromSeq / toSeq 为 0 表示该侧不设界。历史快照分页据此只读取页内的压缩记录。
func (s *Store) ListCompactionsInRange(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, fromSeq, toSeq uint64) ([]*ai.AgentSessionCompaction, error) {
	q := s.db.WithContext(ctx).
		Select("id", "upto_seq", "reason", "tokens_before", "tokens_before_estimated", "budget_tokens", "folded_count", "tokens_after", "created_at").
		Where("session_id = ? AND user_union_id = ?", sessionID, userUnionID)
	if fromSeq > 0 {
		q = q.Where("upto_seq >= ?", fromSeq)
	}
	if toSeq > 0 {
		q = q.Where("upto_seq <= ?", toSeq)
	}
	var checkpoints []*ai.AgentSessionCompaction
	if err := q.Order("upto_seq ASC").Find(&checkpoints).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return checkpoints, nil
}

// ListCompactionSummaries 返回会话内各压缩检查点的摘要全文（键为 upto_seq，限定属主用户），供历史
// 回放中的压缩块在展开时查看已完成内容。摘要为密文列，方法只取 upto_seq + summary，避免 ListCompactions
// 为消息列表回显而解密全部摘要；无检查点时返回空映射。
func (s *Store) ListCompactionSummaries(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID) (map[uint64]string, error) {
	return s.ListCompactionSummariesInRange(ctx, sessionID, userUnionID, 0, 0)
}

// ListCompactionSummariesInRange 返回 upto_seq 落在 [fromSeq, toSeq] 的压缩摘要全文；fromSeq /
// toSeq 为 0 表示该侧不设界。历史快照分页据此只为页内压缩记录解密摘要。
func (s *Store) ListCompactionSummariesInRange(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, fromSeq, toSeq uint64) (map[uint64]string, error) {
	q := s.db.WithContext(ctx).
		Select("upto_seq", "summary").
		Where("session_id = ? AND user_union_id = ?", sessionID, userUnionID)
	if fromSeq > 0 {
		q = q.Where("upto_seq >= ?", fromSeq)
	}
	if toSeq > 0 {
		q = q.Where("upto_seq <= ?", toSeq)
	}
	var checkpoints []*ai.AgentSessionCompaction
	if err := q.Find(&checkpoints).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	summaries := make(map[uint64]string, len(checkpoints))
	for _, checkpoint := range checkpoints {
		if checkpoint == nil || checkpoint.Summary == nil {
			continue
		}
		summaries[checkpoint.UptoSeq] = string(checkpoint.Summary.Value())
	}
	return summaries, nil
}

// ContextTokens 返回会话的上下文占用度量：最近一条「有用量记录」的助手消息的输入 token 数
// （PromptTokens > 0）。被取消 / 失败 / 挂起而中断落库的助手消息从未收到供应商的用量帧，用量列
// 为 0——它不构成一次测量，故跳过并回落到更早的末次测量（与前端占用环「取最近一条带用量的助手
// 消息」的口径一致）；若无任何可用测量（无助手消息，或全部助手消息都未记下用量）返回 0，不视为
// 错误。注意 0 的含义是「尚无测量」，不是「占用为 0」。
func (s *Store) ContextTokens(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (int, error) {
	var msg ai.AgentMessage
	err := s.db.WithContext(ctx).
		Select("prompt_tokens").
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND role = ? AND prompt_tokens > 0", sessionID, tenantName, userUnionID, models.MessageRoleAssistant).
		Order("seq DESC").
		First(&msg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return msg.PromptTokens, nil
}

// ContextUsageValue 是会话展示占用的取值与口径：Tokens 为 token 数，Estimated 标记它是否来自估算
// （压缩检查点的即时估算），为 false 时是末次真实测量；Tokens 为 0 表示「尚无测量」，不是「占用为 0」。
type ContextUsageValue struct {
	// Tokens 展示用上下文占用 token
	Tokens int
	// Estimated 该值是否为估算值（true 时界面上应标注为估算）
	Estimated bool
}

// ContextUsage 返回会话用于展示的上下文占用：取「末次真实测量」与「最近一次带估算的压缩推进」中
// 更晚发生者的 token 数——压缩本身不产生新的真实测量（见 ContextTokens），若压缩晚于末次测量
// （即压缩后尚无生成落定），展示占用取该次压缩的即时估算（检查点 tokens_after）；此后任一生成落定
// （其助手消息行比该压缩更晚落库）即由真实测量接管。与 ContextTokens 的分工：本方法服务展示
// （会话列表 / 详情 / 前端的占用指示），ContextTokens 服务压缩前的度量基线——压缩基线必须始终取
// 真实测量，绝不能用上一次的估算去度量下一次压缩，否则估算偏差会逐次累积。
// 会话既无测量也无估算时返回 0，含义同 ContextTokens：表示「尚无测量」，不是「占用为 0」。
func (s *Store) ContextUsage(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (ContextUsageValue, error) {
	usage, err := s.ContextUsageBySession(ctx, tenantName, userUnionID, []uint{sessionID})
	if err != nil {
		return ContextUsageValue{}, errors.WithStack(err)
	}
	return usage[sessionID], nil
}

// ContextUsageBySession 批量返回每个会话用于展示的上下文占用（口径同 ContextUsage）：分别取每个
// 会话末次真实测量的助手消息与最近一条带估算的压缩检查点，逐会话取更晚发生者，并标记取值是否来自
// 估算，供界面区分「测量」与「估算」。两侧各以一条分组查询批量取回（避免逐会话查询的 N+1），再在
// Go 侧按落库时间合并——取舍规则只在此一处实现，单会话口径即本方法的单元素特例。
// 无可用值的会话不出现在结果中（调用方缺省为零值），sessionIDs 为空时返回空 map。
func (s *Store) ContextUsageBySession(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, sessionIDs []uint) (map[uint]ContextUsageValue, error) {
	if len(sessionIDs) == 0 {
		return map[uint]ContextUsageValue{}, nil
	}
	measured, err := s.latestMeasuredUsage(ctx, tenantName, userUnionID, sessionIDs)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	estimated, err := s.latestEstimatedUsage(ctx, tenantName, userUnionID, sessionIDs)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	out := make(map[uint]ContextUsageValue, len(measured)+len(estimated))
	for id, row := range measured {
		out[id] = ContextUsageValue{Tokens: row.Tokens}
		// 估算侧更晚发生时取估算值；同一时刻落库时保留真实测量侧（精确值优先于近似值），故用严格 After。
		if est, ok := estimated[id]; ok && est.Happened.After(row.Happened) {
			out[id] = ContextUsageValue{Tokens: est.Tokens, Estimated: true}
		}
	}
	for id, row := range estimated {
		if _, ok := measured[id]; !ok {
			out[id] = ContextUsageValue{Tokens: row.Tokens, Estimated: true}
		}
	}
	return out, nil
}

// latestMeasuredUsage 批量取每个会话的末次真实测量：最近一条「有用量记录」的助手消息（prompt_tokens
// > 0，按 seq 取最新）的输入 token 数与其落库时间，口径同 ContextTokens；无可用测量的会话不出现在
// 结果中。
func (s *Store) latestMeasuredUsage(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, sessionIDs []uint) (map[uint]contextUsageRow, error) {
	var rows []struct {
		SessionID uint
		Tokens    int
		Happened  time.Time
	}
	err := s.db.WithContext(ctx).Raw(`
SELECT m.session_id, m.prompt_tokens AS tokens, m.created_at AS happened
FROM agent_messages m
JOIN (
    SELECT session_id, MAX(seq) AS max_seq
    FROM agent_messages
    WHERE tenant_name = ? AND user_union_id = ? AND role = ? AND prompt_tokens > 0 AND session_id IN ?
    GROUP BY session_id
) latest ON m.session_id = latest.session_id AND m.seq = latest.max_seq
WHERE m.tenant_name = ? AND m.user_union_id = ? AND m.role = ?
`, tenantName, userUnionID, models.MessageRoleAssistant, sessionIDs, tenantName, userUnionID, models.MessageRoleAssistant).Scan(&rows).Error
	if err != nil {
		return nil, errors.WithStack(err)
	}
	out := make(map[uint]contextUsageRow, len(rows))
	for _, row := range rows {
		out[row.SessionID] = contextUsageRow{Tokens: row.Tokens, Happened: row.Happened}
	}
	return out, nil
}

// latestEstimatedUsage 批量取每个会话最近一次压缩推进的即时估算：最近一条 tokens_after > 0 的压缩
// 检查点（按 id 取最新）的估算 token 数与其落库时间；无估算的会话（含只有静默滚动推进的会话）不
// 出现在结果中。
func (s *Store) latestEstimatedUsage(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, sessionIDs []uint) (map[uint]contextUsageRow, error) {
	var rows []struct {
		SessionID uint
		Tokens    int
		Happened  time.Time
	}
	err := s.db.WithContext(ctx).Raw(`
SELECT c.session_id, c.tokens_after AS tokens, c.created_at AS happened
FROM agent_session_compactions c
JOIN (
    SELECT session_id, MAX(id) AS max_id
    FROM agent_session_compactions
    WHERE tenant_name = ? AND user_union_id = ? AND tokens_after > 0 AND session_id IN ?
    GROUP BY session_id
) latest ON c.session_id = latest.session_id AND c.id = latest.max_id
WHERE c.tenant_name = ? AND c.user_union_id = ?
`, tenantName, userUnionID, sessionIDs, tenantName, userUnionID).Scan(&rows).Error
	if err != nil {
		return nil, errors.WithStack(err)
	}
	out := make(map[uint]contextUsageRow, len(rows))
	for _, row := range rows {
		out[row.SessionID] = contextUsageRow{Tokens: row.Tokens, Happened: row.Happened}
	}
	return out, nil
}

// CountUserTurns 返回会话内当前存在的用户提问条数（有效轮次）：只计 role=user 且归属匹配的现存消息行。
// agent_messages 无 deleted_at 列（见 DeleteSession），回滚是物理删除，故按现存行计数即天然排除已回滚
// 的提问——「发送前判定」与「每轮终局判定」共用同一口径，不会出现「已满仍可发」或「发完不锁」的偏差。
//
// 会话锁定不需要写任何状态列：它是 StateOf 的全函数推导结果（UserTurns >= MaxUserTurns 且无在途活动 /
// 挂起现场时即为 locked），因此本方法只如实读数，调用方（视图层事实装配）据此推导，回滚删除若干条提问
// 后有效轮次自然下降，状态即自然回到 paused——「派生即解锁」，不存在额外的解锁写路径。
func (s *Store) CountUserTurns(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (int, error) {
	var count int64
	if err := s.db.WithContext(ctx).Model(&ai.AgentMessage{}).
		Where("session_id = ? AND tenant_name = ? AND user_union_id = ? AND role = ?", sessionID, tenantName, userUnionID, models.MessageRoleUser).
		Count(&count).Error; err != nil {
		return 0, errors.WithStack(err)
	}
	return int(count), nil
}
