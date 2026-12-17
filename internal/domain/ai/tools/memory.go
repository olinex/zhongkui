// Package tools 提供 AI 助手内置工具（builtin tools）的实现注册表：按工具名解析为 eino
// tool.BaseTool 并注入 DB / 日志等运行期依赖；工具元信息与出厂种子在别处声明，本包只承载实现。
//
// 本文件实现内置工具 memory_write：Agent 在工具循环中自主把一条值得在后续轮次/会话复用的长期
// 记忆交给运行期注入的记忆写入器落库。工具本身无状态：写入器接口 MemoryWriter 与入参
// MemoryWriteInput 声明在本包，由 internal/domain/ai 适配实现（internal/domain/ai 单向依赖本包，故接口与类型
// 必须留在本包内以避免导入环）；归属信息（租户 / Agent 类型 / 来源会话）与写入器一同经 ctx
// 注入，取不到时工具返回英文错误。参数 schema 由 eino 的 tool/utils.InferTool 按入参结构体推导。

package tools

import (
	// 标准库
	"context"
	"strings"

	// 第三方
	"github.com/cloudwego/eino/components/tool"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// memoryRuntimeKey 是记忆运行期写入器与归属信息在 ctx 中的键。用私有空结构体作键可避免与其他包
// 或本包其他上下文的键冲突（只有本包能构造该类型的值）。
type memoryRuntimeKey struct{}

// MemoryWriteInput 是 memory_write 工具交给写入器的入参，字段即落库所需的归属与内容。本包只做
// 轻量校验，缺省与规范化（如 kind 缺省 fact、正文规范化与去重）一律由写入器实现（internal/domain/ai
// 的适配器）负责。
type MemoryWriteInput struct {
	// TenantName 所属租户
	TenantName string
	// AgentKind 所属 Agent 类型
	AgentKind models.AgentKind
	// SessionID 来源会话 ID，必须非 0：记忆按会话隔离，只在来源会话内可见
	SessionID uint
	// UserUnionID 数据属主用户 UnionID（users.union_id），用于跨用户隔离
	UserUnionID serializer.HexUUID
	// Kind 记忆类别（已解析为具体取值，非空）
	Kind models.MemoryKind
	// Title 记忆标题（可选，可能为空）
	Title string
	// Content 记忆正文（已去除首尾空白，非空）
	Content string
}

// MemoryWriter 是记忆写入器接口：把一条记忆落库并返回其 ID。语义由 internal/domain/ai 的适配器实现
// （向量化、精确哈希去重与语义合并等）。工具不感知实现细节。
type MemoryWriter interface {
	// WriteMemory 落库一条记忆并返回其 ID。
	WriteMemory(ctx context.Context, in MemoryWriteInput) (uint, error)
}

// MemoryRuntime 是 memory_write 运行期所需的上下文快照：写入器与本次运行的归属信息。由 Agent
// 节点 4 在派发工具前经 WithMemoryRuntime 注入 ctx。
type MemoryRuntime struct {
	// Writer 记忆写入器（nil 时工具返回英文错误）
	Writer MemoryWriter
	// TenantName 本次运行所属租户
	TenantName string
	// AgentKind 本次运行所属 Agent 类型
	AgentKind models.AgentKind
	// SessionID 本次运行的来源会话 ID
	SessionID uint
	// UserUnionID 本次运行的数据属主用户 UnionID（users.union_id），用于跨用户隔离
	UserUnionID serializer.HexUUID
}

// WithMemoryRuntime 把记忆运行期写入器与归属信息写入 ctx，供 memory_write 在工具循环中取回。
func WithMemoryRuntime(ctx context.Context, rt MemoryRuntime) context.Context {
	return context.WithValue(ctx, memoryRuntimeKey{}, rt)
}

// memoryRuntimeFrom 从 ctx 取回记忆运行期信息；未注入时返回 ok=false。
func memoryRuntimeFrom(ctx context.Context) (MemoryRuntime, bool) {
	rt, ok := ctx.Value(memoryRuntimeKey{}).(MemoryRuntime)
	return rt, ok
}

// memoryKindNames 返回记忆类别取值空间的字符串清单（唯一来源为 internal/models/enum.go），供错误文案
// 渲染复用。
func memoryKindNames() []string {
	kinds := models.AllMemoryKinds()
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, string(kind))
	}
	return names
}

// memoryWriteArgs 是 memory_write 的 JSON 入参形态：content 必填，title / kind 可选。
type memoryWriteArgs struct {
	// Content 记忆正文（必填，去空白后非空）
	Content string `json:"content" jsonschema_description:"要存储的记忆正文，必须非空。"`
	// Title 记忆标题（可选）
	Title string `json:"title,omitempty" jsonschema_description:"记忆的单行标题，可选。"`
	// Kind 记忆类别（可选，缺省 fact），取值来自枚举类 memoryKind
	Kind models.MemoryKind `json:"kind,omitempty" jsonschema:"enum=fact,enum=preference,enum=decision,enum=artifact" jsonschema_description:"记忆类别，可选，缺省为 fact。"`
}

// memoryWriteResult 是 memory_write 成功时返回给模型的 JSON 载荷。
type memoryWriteResult struct {
	// ID 新写入（或合并后）记忆的 ID
	ID uint `json:"id"`
	// Saved 恒为 true，表示已落库
	Saved bool `json:"saved"`
}

// memoryWriteTool 是内置工具 memory_write 的 eino 实现：不持有依赖，全部归属信息与写入器均取自
// ctx，参数 schema 由入参结构体推导。
var memoryWriteTool = mustInferTool(
	"memory_write",
	"保存一条值得在本会话后续轮次中复用的长期记忆：稳定的事实、用户偏好、决定或产出的成果。租户、Agent 类型与会话取自本次运行；该记忆仅在本会话内可见。",
	func(ctx context.Context, in memoryWriteArgs) (memoryWriteResult, error) {
		content := strings.TrimSpace(in.Content)
		if content == "" {
			return memoryWriteResult{}, errors.New("memory_write: content must be non-empty")
		}
		rawKind := strings.TrimSpace(string(in.Kind))
		kind, err := models.ParseMemoryKind(models.MemoryKind(rawKind))
		if err != nil {
			return memoryWriteResult{}, errors.Newf("memory_write: invalid kind %q, expected one of %s",
				rawKind, strings.Join(memoryKindNames(), ", "))
		}
		rt, ok := memoryRuntimeFrom(ctx)
		if !ok || rt.Writer == nil {
			return memoryWriteResult{}, errors.New("memory_write: no memory runtime in context")
		}
		id, err := rt.Writer.WriteMemory(ctx, MemoryWriteInput{
			TenantName:  rt.TenantName,
			AgentKind:   rt.AgentKind,
			SessionID:   rt.SessionID,
			UserUnionID: rt.UserUnionID,
			Kind:        kind,
			Title:       in.Title,
			Content:     content,
		})
		if err != nil {
			return memoryWriteResult{}, errors.WithStack(err)
		}
		return memoryWriteResult{ID: id, Saved: true}, nil
	},
)

// init 向内置工具实现注册表登记 memory_write；工具无状态，不消费 Deps。
func init() {
	Register("memory_write", func(_ context.Context, _ Deps) (tool.BaseTool, error) {
		return memoryWriteTool, nil
	})
}
