package llmaccess

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/tool"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/models"
	aimodel "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// mcpTestParams 构造只声明清单缓存有效期的参数读取器（其余参数与本组测试无关）。
func mcpTestParams(t *testing.T, ttlSeconds int) *config.Params {
	t.Helper()
	return config.NewParams(config.Settings{Agent: config.AgentSettings{McpCatalogTTLSeconds: ttlSeconds}})
}

// TestLoadToolsReusesCachedMCPSessions 校验清单缓存在 TTL 内跨重建复用已握手会话：连续两次
// LoadTools（模拟运行时重建）只拨号一次，两次装配归还引用后会话仍由缓存持有，直到显式关停。
func TestLoadToolsReusesCachedMCPSessions(t *testing.T) {
	db := newTestToolDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	conn := &fakeMCPConn{tools: map[string]tool.BaseTool{"remote-1": &fakeTool{name: "remote-1"}}}
	dialer := &fakeDialer{conns: map[string]*fakeMCPConn{"http://s1.test/mcp": conn}}
	store.dialer = dialer
	server := seedMCPServer(t, db, "srv-1", "http://s1.test/mcp", true)
	seedTool(t, db, "tool-1", models.ToolSourceMCP, &server.ID, "remote-1", true)

	params := mcpTestParams(t, 60)
	first, err := store.LoadTools(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("LoadTools (first) error = %v", err)
	}
	second, err := store.LoadTools(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("LoadTools (second) error = %v", err)
	}
	if got := len(dialer.dialed); got != 1 {
		t.Fatalf("dial count = %d, want 1 (the cached session must be reused across rebuilds)", got)
	}
	if names := toolNames(t, second); len(names) != 1 || names[0] != "remote-1" {
		t.Fatalf("assembled tools = %v, want [remote-1]", names)
	}

	// 两次装配各自归还引用：会话仍被缓存持有（未关闭），供后续重建继续复用。
	if err := first.Close(); err != nil {
		t.Fatalf("close first set error = %v", err)
	}
	if conn.closeCount != 0 {
		t.Fatalf("session close count = %d after the first release, want 0 (still referenced)", conn.closeCount)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second set error = %v", err)
	}
	if conn.closeCount != 0 {
		t.Fatalf("session close count = %d after the second release, want 0 (cached within TTL)", conn.closeCount)
	}
	if err := store.CloseMCP(); err != nil {
		t.Fatalf("CloseMCP error = %v", err)
	}
	if conn.closeCount != 1 {
		t.Fatalf("session close count = %d after shutdown, want 1", conn.closeCount)
	}

	health := store.MCPHealth()
	if len(health) != 1 || health[0].Server != "srv-1" {
		t.Fatalf("health = %+v, want one entry for srv-1", health)
	}
	if health[0].LastOK.IsZero() || health[0].Failures != 0 {
		t.Fatalf("health = %+v, want a successful handshake with no failures", health[0])
	}
}

// TestLoadToolsRecordsUnreachableServerHealth 校验停摆服务器进入健康快照：握手失败时累计失败次数、
// 保留零值最后成功时间，状态页因此可见。
func TestLoadToolsRecordsUnreachableServerHealth(t *testing.T) {
	db := newTestToolDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	store.dialer = &fakeDialer{failures: map[string]error{"http://dead.test/mcp": errors.New("dial refused")}}
	server := seedMCPServer(t, db, "srv-dead", "http://dead.test/mcp", true)
	seedTool(t, db, "tool-dead", models.ToolSourceMCP, &server.ID, "remote-dead", true)

	set, err := store.LoadTools(context.Background(), nil, mcpTestParams(t, 60))
	if err != nil {
		t.Fatalf("LoadTools error = %v, want nil (a dead server must only degrade)", err)
	}
	if len(set.Tools) != 0 {
		t.Fatalf("assembled %d tools, want none", len(set.Tools))
	}
	health := store.MCPHealth()
	if len(health) != 1 || health[0].Server != "srv-dead" {
		t.Fatalf("health = %+v, want one entry for srv-dead", health)
	}
	if health[0].Failures != 1 {
		t.Errorf("failures = %d, want 1", health[0].Failures)
	}
	if !health[0].LastOK.IsZero() {
		t.Errorf("lastOK = %v, want zero (never succeeded)", health[0].LastOK)
	}

	// 再次装配（重建）继续累计失败次数，健康快照不因重建而丢失。
	if _, err := store.LoadTools(context.Background(), nil, mcpTestParams(t, 60)); err != nil {
		t.Fatalf("LoadTools (second) error = %v", err)
	}
	if health := store.MCPHealth(); len(health) != 1 || health[0].Failures != 2 {
		t.Fatalf("health after rebuild = %+v, want failures = 2", health)
	}
}

// TestLoadToolsRedialsWhenTTLDisabledOrConfigChanged 校验缓存失效条件：TTL 为 0（不缓存）或服务器
// 配置变化（超时不同）时重新拨号，避免复用陈旧会话。
func TestLoadToolsRedialsWhenTTLDisabledOrConfigChanged(t *testing.T) {
	db := newTestToolDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	conn := &fakeMCPConn{tools: map[string]tool.BaseTool{"remote-1": &fakeTool{name: "remote-1"}}}
	dialer := &fakeDialer{conns: map[string]*fakeMCPConn{"http://s1.test/mcp": conn}}
	store.dialer = dialer
	server := seedMCPServer(t, db, "srv-1", "http://s1.test/mcp", true)
	seedTool(t, db, "tool-1", models.ToolSourceMCP, &server.ID, "remote-1", true)

	// TTL 为 0：每次装配都重新拨号，且归还引用时立即关闭会话。
	for range 2 {
		set, err := store.LoadTools(context.Background(), nil, mcpTestParams(t, 0))
		if err != nil {
			t.Fatalf("LoadTools error = %v", err)
		}
		if err := set.Close(); err != nil {
			t.Fatalf("set.Close error = %v", err)
		}
	}
	if got := len(dialer.dialed); got != 2 {
		t.Fatalf("dial count = %d, want 2 (a zero TTL disables the cache)", got)
	}

	// 配置变化（超时不同）使配置指纹变化：TTL 有效也必须重新拨号。
	params := mcpTestParams(t, 60)
	first, err := store.LoadTools(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("LoadTools (cached) error = %v", err)
	}
	before := len(dialer.dialed)
	if err := db.Model(&aimodel.McpServer{}).Where("id = ?", server.ID).Update("timeout_seconds", 9).Error; err != nil {
		t.Fatalf("update server timeout error = %v", err)
	}
	second, err := store.LoadTools(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("LoadTools (fingerprint changed) error = %v", err)
	}
	if got := len(dialer.dialed); got != before+1 {
		t.Fatalf("dial count = %d, want %d (a changed fingerprint must re-dial)", got, before+1)
	}
	// 旧会话在新会话建立后仍被第一次装配引用，归还后关闭；新会话保留在缓存中。
	closesBefore := conn.closeCount
	if err := first.Close(); err != nil {
		t.Fatalf("close first set error = %v", err)
	}
	if conn.closeCount != closesBefore+1 {
		t.Fatalf("session close count = %d, want %d (the replaced session closes on release)", conn.closeCount, closesBefore+1)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second set error = %v", err)
	}
	if err := store.CloseMCP(); err != nil {
		t.Fatalf("CloseMCP error = %v", err)
	}
	if conn.closeCount != closesBefore+2 {
		t.Fatalf("session close count = %d, want %d (one per established session)", conn.closeCount, closesBefore+2)
	}
}

// TestLoadToolsDropsHealthOfRemovedServers 校验服务器被停用或删除后其健康快照一并清理，状态页
// 不再展示已移除的服务器。
func TestLoadToolsDropsHealthOfRemovedServers(t *testing.T) {
	db := newTestToolDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	server := seedMCPServer(t, db, "srv-1", "http://s1.test/mcp", true)
	seedTool(t, db, "tool-1", models.ToolSourceMCP, &server.ID, "remote-1", true)
	store.dialer = &fakeDialer{conns: map[string]*fakeMCPConn{
		"http://s1.test/mcp": {tools: map[string]tool.BaseTool{"remote-1": &fakeTool{name: "remote-1"}}},
	}}
	params := mcpTestParams(t, 60)
	set, err := store.LoadTools(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("LoadTools error = %v", err)
	}
	if err := set.Close(); err != nil {
		t.Fatalf("set.Close error = %v", err)
	}
	if len(store.MCPHealth()) != 1 {
		t.Fatalf("health = %+v, want one entry", store.MCPHealth())
	}

	// 停用服务器后重建：该服务器不再参与装配，其健康快照被清理。
	if err := db.Model(server).Update("enabled", false).Error; err != nil {
		t.Fatalf("disable server error = %v", err)
	}
	next, err := store.LoadTools(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("LoadTools (disabled server) error = %v", err)
	}
	if len(store.MCPHealth()) != 0 {
		t.Fatalf("health = %+v, want none after the server was disabled", store.MCPHealth())
	}
	if err := next.Close(); err != nil {
		t.Fatalf("set.Close error = %v", err)
	}
	if err := store.CloseMCP(); err != nil {
		t.Fatalf("CloseMCP error = %v", err)
	}
}
