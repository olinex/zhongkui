// 本文件声明长期记忆写入的字段载体：memoryWriteDraft 及其由入参构建的归一化与校验，保证后续三条
// 落库路径共用同一份字段，content 一律经 crypto 序列化器加密、embedding 与 hash 同步更新。

package memory

import (
	"strings"

	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// memoryWriteDraft 是一次写入在事务外完成的归一化结果与派生值：分步函数只读它，不再回看或重新
// 解析入参，从而把「归一化 / 向量化 / 落库」三段的职责与顺序显式固定下来。
type memoryWriteDraft struct {
	// tenantName 归一化后的租户名（已去首尾空白，非空）
	tenantName string
	// userUnionID 记忆属主用户（users.union_id 外键，非 nil）
	userUnionID serializer.HexUUID
	// agentKind 归一化后的 Agent 类型
	agentKind models.AgentKind
	// sessionID 记忆来源会话 ID（记忆只在该会话内可见）
	sessionID uint
	// hash 规范化正文的带密钥 HMAC-SHA256 摘要（精确去重查询使用，与 values.Hash 同源）
	hash string
	// searchText 全文检索文本（标题 + 正文）
	searchText string
	// lit 检索文本向量的 SQL 字面量（pgvector 余弦距离比较使用）
	lit string
	// values 新增与刷新共用的字段载体（content 经 crypto 序列化器加密）
	values *ai.AgentMemory
}

// newMemoryWriteDraft 归一化并校验写入入参，产出事务外即可确定的字段与派生值：租户名去首尾空白，
// 正文经 NormalizeMemoryContent 折叠空白，标题去首尾空白，Agent 类型与记忆类别按枚举解析，正文
// 摘要为带密钥 HMAC-SHA256（明文不落库，摘要确定可比）。租户为空、会话为 0、属主为空、正文为空
// 或枚举非法时返回英文错误。
func newMemoryWriteDraft(in tools.MemoryWriteInput) (*memoryWriteDraft, error) {
	tenantName := strings.TrimSpace(in.TenantName)
	if tenantName == "" {
		return nil, errors.New("memory: empty tenant name")
	}
	if in.SessionID == 0 {
		return nil, errors.New("memory: empty session id, long-term memory requires a session")
	}
	if in.UserUnionID.IsNil() {
		// user_union_id 为 users(union_id) 外键，nil 不是合法属主。
		return nil, errors.New("memory: empty user union id, long-term memory requires an owner")
	}
	content := NormalizeMemoryContent(in.Content)
	if content == "" {
		return nil, errors.New("memory: empty content")
	}
	agentKind, err := models.ParseAgentKind(in.AgentKind)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	kind, err := models.ParseMemoryKind(in.Kind)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	title := strings.TrimSpace(in.Title)
	// 内容摘要为带密钥的 HMAC-SHA256：明文不落库，同时摘要确定可比，供精确去重与唯一索引使用
	hash, err := crypto.DigestForField(&ai.AgentMemory{}, "hash", "json", []byte(content))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &memoryWriteDraft{
		tenantName:  tenantName,
		userUnionID: in.UserUnionID,
		agentKind:   agentKind,
		sessionID:   in.SessionID,
		hash:        hash,
		// 检索文本 = 标题 + 正文（与知识库同约定：to_tsvector('simple', 该文本)）
		searchText: MemorySearchText(title, content),
		// 字段载体在归一化阶段备好，向量由下一步回填；content 经 crypto 序列化器加密（结构体
		// 路径才走序列化器，map 更新会把明文直写列，故刷新一律走结构体 Select 更新）。
		values: &ai.AgentMemory{
			TenantName:  tenantName,
			UserUnionID: in.UserUnionID,
			AgentKind:   agentKind,
			SessionID:   in.SessionID,
			Kind:        kind,
			Title:       title,
			Content:     serializer.NewCrypto([]byte(content)),
			Hash:        serializer.NewHashDigest(hash),
			Status:      models.MemoryStatusActive,
		},
	}, nil
}
