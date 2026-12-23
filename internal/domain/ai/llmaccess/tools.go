// 本文件承载工具装配的载体与连接设施：ToolSet 及其释放与告警、MCP 连接接口与真实拨号实现、
// 按服务器分组的连接管理，以及工具请求头的解码。
package llmaccess

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools/mcp"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// mcpConn 是一次已建立的 MCP 会话在装配层的抽象：按名取回远端工具并关闭会话。生产实现是
// internal/domain/ai/tools/mcp.Connection 的薄包装，测试注入可观测的假实现。
type mcpConn interface {
	LoadTools(ctx context.Context, remoteNames []string, headers map[string]string) ([]tool.BaseTool, error)
	Close() error
}

// mcpDialer 是 MCP 连接器的装配层抽象：生产实现委托 internal/domain/ai/tools/mcp，测试注入假实现，
// 使 Store.LoadTools 可在不触碰真实网络的前提下被单测覆盖。
type mcpDialer interface {
	Dial(ctx context.Context, cfg mcp.ConnConfig) (mcpConn, error)
}

// realMCPDialer 是 mcpDialer 的生产实现，委托 internal/domain/ai/tools/mcp（MCP SDK 在本仓库内的唯一
// 落点）；本包因此不直接引用 MCP SDK。失败时返回英文错误且不泄漏已建立的连接。
type realMCPDialer struct{}

// Dial 建立一条 MCP 会话。
func (realMCPDialer) Dial(ctx context.Context, cfg mcp.ConnConfig) (mcpConn, error) {
	conn, err := mcp.DialConn(ctx, cfg)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return conn, nil
}

// ToolSet 是一次工具装配的产出：已构建的工具、与之一一对应的 schema 清单、本次拨号建立的
// MCP 会话关闭句柄，以及按服务器粒度降级时收集的英文告警。Tools 与 Infos 顺序一致且恒为非
// nil（空清单是正常结果），Warnings 交由调用方记录。会话句柄由 ToolSet 持有，调用方在快照
// 不再使用时经 Close 释放。
type ToolSet struct {
	// Tools 已构建的 eino 工具（顺序与 Infos 相同，恒非 nil）
	Tools []tool.BaseTool
	// Infos 供模型选择的 schema 清单（顺序与 Tools 相同，恒非 nil）；client 来源工具只并入 schema、
	// 不构建执行器，故其条目多于 Tools——调用方须按来源区分，不得假定二者等长
	Infos []*schema.ToolInfo
	// Refs 按工具名索引的来源引用（来源 / MCP 服务器 / 版本，恒非 nil），供审核日志等追溯工具出处
	Refs map[string]tools.Ref
	// TenantBlacklist 工具级租户黑名单（工具名 → 被拉黑的租户集合，恒非 nil）：装配期一次性读入，
	// 由运行时按本次运行所属租户过滤下发 schema 与拦截执行
	TenantBlacklist tools.TenantBlacklist
	// Warnings 按服务器/工具粒度降级时收集的英文告警，供调用方记录（可为 nil）
	Warnings []string

	// conns 本次装配借用的 MCP 会话句柄（由清单缓存持有；仅供诊断与直连构造的测试）
	conns []mcpConn
	// release 会话归还钩子（由 Store 的清单缓存提供）：非空时按引用计数决定是否关闭会话
	release func() error
	// closed 标记是否已关闭，保证 Close 幂等
	closed bool
}

// Close 归还本次装配借用的 MCP 会话并把错误合并返回；幂等（重复调用或空清单均返回 nil）。
// 有清单缓存时由缓存按引用计数决定是否真正关闭（重建运行时新旧装配短暂并存，旧装配归还后会话
// 仍可服务新装配）；无缓存（直连构造）时逐条关闭本次装配建立的句柄。
func (ts *ToolSet) Close() error {
	if ts == nil || ts.closed {
		return nil
	}
	ts.closed = true
	if ts.release != nil {
		return ts.release()
	}
	errs := make([]error, 0, len(ts.conns))
	for _, conn := range ts.conns {
		if conn == nil {
			continue
		}
		if err := conn.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// warnf 追加一条格式化后的英文降级告警。
func (ts *ToolSet) warnf(format string, args ...any) {
	ts.Warnings = append(ts.Warnings, fmt.Sprintf(format, args...))
}

// mcpGroup 是一台已启用 MCP 服务器与其待装配的工具行。
type mcpGroup struct {
	server *ai.McpServer
	rows   []*ai.LlmTool
	tools  map[string]tool.BaseTool // remote_name → 已取回的工具（拨号/取工具失败时为空）
	failed bool                     // 该服务器的连接或取工具整体失败（其工具整体跳过）
}

// decodeHeaders 把密文列解出的明文请求头解析为 map[string]string；为空返回 nil（表示无请求头），
// JSON 非法返回固定的英文错误——错误文本不携带原始明文，避免凭据经错误日志泄漏。
func decodeHeaders(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var headers map[string]string
	if err := json.Unmarshal(raw, &headers); err != nil {
		return nil, errors.New("the request headers are not a valid JSON object")
	}
	if len(headers) == 0 {
		return nil, nil
	}
	return headers, nil
}
