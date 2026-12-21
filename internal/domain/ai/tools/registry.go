// Package tools 是内置工具的实现注册表：把「工具名」解析为 eino 的 tool.BaseTool，并按需注入
// DB / 日志 / JS 运行时等运行期依赖。工具元信息（键与分组）声明在 ai/config 的 ToolSpecs，出厂行
// 由 migrate fixture 种子化，实现登记在本包，三者以工具名对齐。
//
// 本包是「工具」能力的叶层：internal/domain/ai 单向依赖本包，故凡需被上层适配实现、又需被工具
// 实现引用的接口与入参必须声明在本包内以避免导入环（如 MemoryWriter 与 MemoryWriteInput）。
// 远端 MCP 工具由子包 mcp 适配为同一契约；内置工具由各实现文件在 init 期登记。
package tools

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jsengine"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// Deps 是构建内置工具时可注入的运行期依赖：数据库句柄、日志记录器与进程内 JS 运行时。
// 构造由调用方（运行时装配）持有并复用，实现不得修改其内容。
type Deps struct {
	// DB core 库句柄
	DB *database.DB
	// Logger 日志记录器
	Logger *logging.Logger
	// JS 进程内 JS 运行时（provider 管理的单例）；仅依赖脚本的工具（如 mermaid_check）使用，
	// 其他工具忽略该字段。
	JS *jsengine.Engine
}

// Builder 是内置工具的构造器：按名取其实现，注入依赖后返回可被节点 4 消费的 eino
// tool.BaseTool（其 Info 提供含 JSON schema 的 *schema.ToolInfo）。
type Builder func(ctx context.Context, deps Deps) (tool.BaseTool, error)

// builders 是工具名到构造器的实现注册表，仅供本包注册与解析使用。
var builders = map[string]Builder{}

// Register 登记一个内置工具的实现，应由实现所在的 init 期调用。名称空、构造器为 nil 或
// 同名重复登记均视为编程缺陷，直接 panic（fail fast），避免非法注册表在生产中以残缺形态
// 运行。
func Register(name string, builder Builder) {
	if name == "" {
		panic("ai/tools: register a tool with an empty name")
	}
	if builder == nil {
		panic("ai/tools: register tool " + name + " with a nil builder")
	}
	if _, dup := builders[name]; dup {
		panic("ai/tools: duplicate tool registration: " + name)
	}
	builders[name] = builder
}

// Build 按名解析内置工具的实现并注入依赖，返回可被节点 4 消费的 eino tool.BaseTool。键未
// 注册实现即视为编程缺陷（元信息注册表与实现注册表漂移），返回英文错误；是否告警还是中止
// 由调用方决定，本包只负责快速暴露缺陷。
func Build(ctx context.Context, name string, deps Deps) (tool.BaseTool, error) {
	builder, ok := builders[name]
	if !ok {
		return nil, errors.Newf("ai/tools: builtin tool %q has no registered implementation, the metadata registry and the implementation registry have drifted apart", name)
	}
	built, err := builder(ctx, deps)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return built, nil
}

// Names 返回已注册实现的内置工具名（字典序），供守卫测试与诊断使用。
func Names() []string {
	names := make([]string, 0, len(builders))
	for name := range builders {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// mustInferTool 按入参结构体 T 推导参数 JSON schema 并构造 eino 可调用工具；schema 推导失败属于
// 编程缺陷，直接 panic（与 Register 的 fail fast 一致）。入参解析与结果序列化沿用 encoding/json，
// 使工具的错误文本与出参线形状与迁移前完全一致。
func mustInferTool[T, D any](name, desc string, fn utils.InvokeFunc[T, D]) tool.InvokableTool {
	built, err := utils.InferTool(name, desc, fn,
		utils.WithUnmarshalArguments(func(_ context.Context, arguments string) (any, error) {
			var in T
			if uerr := json.Unmarshal([]byte(arguments), &in); uerr != nil {
				return nil, uerr
			}
			return in, nil
		}),
		utils.WithMarshalOutput(func(_ context.Context, output any) (string, error) {
			// 结果本身已是字符串（如需要自定义线形状的工具）时原样返回，不做二次 JSON 编码。
			if text, ok := output.(string); ok {
				return text, nil
			}
			out, merr := json.Marshal(output)
			if merr != nil {
				return "", merr
			}
			return string(out), nil
		}),
	)
	if err != nil {
		panic("ai/tools: build builtin tool " + name + ": " + err.Error())
	}
	return built
}

// init 向内置工具实现注册表集中登记全部内置工具：静态工具无运行期依赖，构造期即完成 schema
// 推导、按名复用同一实例；mermaid_check 依赖进程内 JS 运行时，按 Deps 逐次构造。集中登记使
// 「工具元信息（config.ToolSpecs）/ 实现 / 出厂行」三处的漂移只能在编译期与守卫测试中暴露一次。
func init() {
	static := map[string]tool.BaseTool{
		"json":             jsonTool,
		"csv_parse":        csvParseTool,
		"url_parse":        urlParseTool,
		"datetime_calc":    datetimeCalcTool,
		"hash":             hashTool,
		"encode_convert":   encodeConvertTool,
		"uuid":             uuidTool,
		"poly_solve":       polySolveTool,
		"linear_solve":     linearSolveTool,
		"root_find":        rootFindTool,
		"nonlinear_solve":  nonlinearSolveTool,
		"knowledge_search": knowledgeSearchTool,
		"math_eval":        mathEvalTool,
		"unit_convert":     unitConvertTool,
		"base_convert":     baseConvertTool,
		"memory_write":     memoryWriteTool,
		"regex":            regexTool,
		"json_diff":        jsonDiffTool,
		"text_stats":       textStatsTool,
	}
	for name, built := range static {
		Register(name, func(context.Context, Deps) (tool.BaseTool, error) {
			return built, nil
		})
	}
	Register("mermaid_check", newMermaidCheckTool)
}
