// 本文件承载 MCP 工具清单与会话的短 TTL 缓存及其健康快照：同一台服务器在有效期内跨运行时重建
// 复用已握手的会话与已取回的工具（不再重复全量拨号），并记录握手耗时、失败次数与最后成功时间，
// 使停摆服务器在状态页可见而不是只留一条日志。
package llmaccess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/tool"

	"zhongkuisec.com/zhongkui/internal/domain/ai/tools/mcp"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// MCPHealth 是一台 MCP 服务器的健康快照：最近一次成功握手的耗时、连续失败次数与最后成功时刻，
// 供状态页展示停摆服务器。
type MCPHealth struct {
	// Server 服务器名
	Server string
	// LastOK 最后一次成功完成握手与取工具的时刻（零值表示从未成功）
	LastOK time.Time
	// HandshakeMS 最近一次成功握手的耗时（毫秒）
	HandshakeMS int64
	// Failures 连续失败次数（成功后归零）
	Failures int
}

// mcpCatalogCache 是 MCP 工具清单与会话的短 TTL 缓存：按服务器 ID 保存配置指纹、已握手会话、
// 已取回的工具（远端名 → eino 工具）与引用计数。装配层在有效期内复用条目（不重新拨号），
// 配置变化、服务器停用或有效期届满后重新拨号并把旧条目标记为陈旧，引用归零时关闭其会话。
type mcpCatalogCache struct {
	// mu 保护 entries / ttl（装配串行化，拨号期间持锁，避免并发装配重复拨号）
	mu sync.Mutex
	// healthMu 保护 health，使状态查询不被拨号阻塞
	healthMu sync.Mutex
	// ttl 条目有效期；<=0 表示不缓存（每次装配重新拨号）
	ttl time.Duration
	// entries 服务器 ID → 当前缓存条目
	entries map[uint]*mcpCatalogEntry
	// retired 已被新配置取代但仍被旧装配引用的条目（引用归还时关闭）
	retired []*mcpCatalogEntry
	// health 服务器 ID → 健康快照（跨条目重建保留，服务器停用或删除时清理）
	health map[uint]*MCPHealth
}

// mcpCatalogEntry 是一台 MCP 服务器的缓存条目：配置指纹决定能否复用，refs 记录正在使用该会话的
// 装配次数（快照替换时新旧两份装配会短暂并存），stale 标记条目已被新配置取代、待引用归零后关闭。
type mcpCatalogEntry struct {
	// fingerprint 服务器配置指纹（传输 / URL / 凭据 / 超时）
	fingerprint string
	// name 服务器名（诊断用）
	name string
	// conn 已握手的会话句柄
	conn mcpConn
	// tools 已取回的工具（远端名 → eino 工具）
	tools map[string]tool.BaseTool
	// loadedAt 工具清单取回时刻
	loadedAt time.Time
	// refs 引用次数
	refs int
	// stale 是否已被新配置取代
	stale bool
}

// newMCPCatalogCache 构造空的清单缓存。
func newMCPCatalogCache() *mcpCatalogCache {
	return &mcpCatalogCache{entries: map[uint]*mcpCatalogEntry{}, health: map[uint]*MCPHealth{}}
}

// setTTL 更新缓存有效期（参数 agent.mcpCatalogTTLSeconds 的生效值，<=0 表示不缓存）。
func (c *mcpCatalogCache) setTTL(ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ttl = ttl
}

// acquire 取用一台服务器的会话与工具：配置指纹一致、未过期且已缓存请求的全部远端工具时直接复用
// 并增加引用；否则重新拨号、取工具并替换条目。返回的 release 归还本次引用（引用归零且条目已陈旧
// 或过期时关闭会话），warnings 为取工具阶段的可降级告警（如某个工具取不到 Info）。失败时累计
// 健康快照的失败次数并返回英文错误，release 为 nil。
func (c *mcpCatalogCache) acquire(ctx context.Context, dialer mcpDialer, server *ai.McpServer, headers map[string]string, remoteNames []string) (mcpConn, map[string]tool.BaseTool, []string, func() error, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	fingerprint := mcpServerFingerprint(server, headers)
	now := time.Now()
	if entry := c.entries[server.ID]; entry != nil && c.reusable(entry, fingerprint, remoteNames, now) {
		entry.refs++
		return entry.conn, entry.tools, nil, c.releaser(entry), nil
	}

	// 旧条目作废：引用归零则立即关闭，否则登记为待关闭（旧装配归还引用时关闭）。
	if entry := c.entries[server.ID]; entry != nil {
		entry.stale = true
		if entry.refs == 0 {
			_ = entry.conn.Close()
		} else {
			c.retired = append(c.retired, entry)
		}
		delete(c.entries, server.ID)
	}
	health := c.healthOf(server.ID, server.Name)
	started := now
	conn, err := dialer.Dial(ctx, mcp.ConnConfig{
		Transport: server.Transport,
		URL:       server.URL,
		Headers:   headers,
		Timeout:   time.Duration(server.TimeoutSeconds) * time.Second,
	})
	if err != nil {
		health.Failures++
		return nil, nil, nil, nil, errors.WithStack(err)
	}
	remoteTools, err := conn.LoadTools(ctx, remoteNames, headers)
	if err != nil {
		health.Failures++
		_ = conn.Close()
		return nil, nil, nil, nil, errors.WithStack(err)
	}
	warnings := make([]string, 0)
	index := make(map[string]tool.BaseTool, len(remoteTools))
	for _, built := range remoteTools {
		if built == nil {
			continue
		}
		info, infoErr := built.Info(ctx)
		if infoErr != nil {
			warnings = append(warnings, fmt.Sprintf("ai: a tool of MCP server %q has no info and is ignored: %v", server.Name, infoErr))
			continue
		}
		index[info.Name] = built
	}
	health.Failures = 0
	health.LastOK = now
	health.HandshakeMS = time.Since(started).Milliseconds()
	entry := &mcpCatalogEntry{
		fingerprint: fingerprint,
		name:        server.Name,
		conn:        conn,
		tools:       index,
		loadedAt:    now,
		refs:        1,
		// 关闭缓存时条目一经取用即视为陈旧：本次装配归还引用时关闭会话，保持旧行为。
		stale: c.ttl <= 0,
	}
	c.entries[server.ID] = entry
	return conn, index, warnings, c.releaser(entry), nil
}

// releaser 返回一条缓存条目的引用归还函数：归还具体条目而非服务器 ID，使「配置变化后新旧条目
// 并存」时两次归还各自作用于自己的条目。
func (c *mcpCatalogCache) releaser(entry *mcpCatalogEntry) func() error {
	return func() error { return c.releaseEntry(entry) }
}

// reusable 判定条目能否直接复用：配置指纹一致、未被取代、仍在有效期内且已覆盖本次请求的全部
// 远端工具（远端新增工具被启用时会触发重新取工具）。
func (c *mcpCatalogCache) reusable(entry *mcpCatalogEntry, fingerprint string, remoteNames []string, now time.Time) bool {
	if entry.stale || entry.conn == nil || c.ttl <= 0 || entry.fingerprint != fingerprint {
		return false
	}
	if now.Sub(entry.loadedAt) >= c.ttl {
		return false
	}
	for _, name := range remoteNames {
		if _, ok := entry.tools[name]; !ok {
			return false
		}
	}
	return true
}

// healthOf 返回服务器 ID 对应的健康快照，不存在时创建。
func (c *mcpCatalogCache) healthOf(id uint, name string) *MCPHealth {
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	health, ok := c.health[id]
	if !ok {
		health = &MCPHealth{Server: name}
		c.health[id] = health
	}
	health.Server = name
	return health
}

// releaseEntry 归还一条条目的引用：引用归零且条目已陈旧或超过有效期时关闭会话，并从缓存与待关闭
// 清单中移除。
func (c *mcpCatalogCache) releaseEntry(entry *mcpCatalogEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry == nil {
		return nil
	}
	if entry.refs > 0 {
		entry.refs--
	}
	if entry.refs > 0 {
		return nil
	}
	if !entry.stale && c.ttl > 0 && time.Since(entry.loadedAt) < c.ttl {
		return nil // 仍在有效期内：保留会话供下次装配复用
	}
	c.discard(entry)
	if entry.conn == nil {
		return nil
	}
	if err := entry.conn.Close(); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// discard 从缓存与待关闭清单中移除一条条目（不关闭会话，关闭由调用方决定）。
func (c *mcpCatalogCache) discard(entry *mcpCatalogEntry) {
	for id, current := range c.entries {
		if current == entry {
			delete(c.entries, id)
		}
	}
	for i, retired := range c.retired {
		if retired == entry {
			c.retired = append(c.retired[:i], c.retired[i+1:]...)
			break
		}
	}
}

// retain 只保留本次装配涉及的服务器：其余服务器（停用 / 删除 / 工具全停用）的条目标记为陈旧，
// 引用归零时关闭会话，并清理其健康快照。
func (c *mcpCatalogCache) retain(seen map[uint]struct{}) {
	c.mu.Lock()
	for id, entry := range c.entries {
		if _, ok := seen[id]; ok {
			continue
		}
		entry.stale = true
		if entry.refs == 0 {
			_ = entry.conn.Close()
			c.discard(entry)
		}
	}
	c.mu.Unlock()
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	for id := range c.health {
		if _, ok := seen[id]; ok {
			continue
		}
		delete(c.health, id)
	}
}

// healthSnapshot 返回全部服务器的健康快照副本（按服务器名排序）；未装配任何服务器时返回空切片。
func (c *mcpCatalogCache) healthSnapshot() []MCPHealth {
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	out := make([]MCPHealth, 0, len(c.health))
	for _, health := range c.health {
		out = append(out, *health)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Server < out[j].Server })
	return out
}

// closeAll 关闭全部缓存会话与待关闭的旧会话（运行时关停时调用）；引用计数不再保留意义。
func (c *mcpCatalogCache) closeAll() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var errs []error
	for _, entry := range c.retired {
		if entry.conn == nil {
			continue
		}
		if err := entry.conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, entry := range c.entries {
		if entry.conn == nil {
			continue
		}
		if err := entry.conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	c.retired = nil
	c.entries = map[uint]*mcpCatalogEntry{}
	return errors.Join(errs...)
}

// mcpServerFingerprint 计算服务器的配置指纹：传输方式、URL、超时与请求头键值（排序后）的摘要。
// 指纹只留在内存中用于判定能否复用，凭证明文不进入日志与状态输出。
func mcpServerFingerprint(server *ai.McpServer, headers map[string]string) string {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	builder.WriteString(string(server.Transport))
	builder.WriteString("\x00")
	builder.WriteString(server.URL)
	builder.WriteString("\x00")
	builder.WriteString(fmt.Sprintf("%d", server.TimeoutSeconds))
	for _, key := range keys {
		builder.WriteString("\x00")
		builder.WriteString(key)
		builder.WriteString("\x01")
		builder.WriteString(headers[key])
	}
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])
}
