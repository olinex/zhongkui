// Package tools 是工具的单一注册表：每个工具的元信息（名称、来源、版本、分组）、参数 schema 与
// 执行器构造在同一处声明，内置 / client 工具由此登记，远端 MCP 工具由子包 mcp 适配为同一契约。
// 工具元信息（键与分组）由本注册表派生给 ai/config 的 ToolSpecs，出厂行由 migrate fixture 种子化。
//
// 本包是「工具」能力的叶层：internal/domain/ai 单向依赖本包，故凡需被上层适配实现、又需被工具
// 实现引用的接口与入参必须声明在本包内以避免导入环（如 MemoryWriter 与 MemoryWriteInput）。
package tools

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jsengine"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// Deps 是构建工具时可注入的运行期依赖：数据库句柄、日志记录器、进程内 JS 运行时，以及 client
// 工具需要的平台能力快照与审核结论查询。构造由调用方（运行时装配）持有并复用，实现不得修改其内容。
type Deps struct {
	// DB core 库句柄
	DB *database.DB
	// Logger 日志记录器
	Logger *logging.Logger
	// JS 进程内 JS 运行时（provider 管理的单例）；仅依赖脚本的工具（如 mermaid_check）使用，
	// 其他工具忽略该字段。
	JS *jsengine.Engine
	// Capabilities 返回 api_invoke 可调用的平台能力快照（client 工具使用）。
	Capabilities func() []capability.Capability
	// DecisionLookup 按 callID 取回本次运行的审核结论（client 工具使用，由审核中间件提供）。
	DecisionLookup DecisionLookup
}

// Builder 是工具的构造器：注入依赖后返回可被 ADK 消费的 eino tool.BaseTool（其 Info 提供含 JSON
// schema 的 *schema.ToolInfo）。
type Builder func(ctx context.Context, deps Deps) (tool.BaseTool, error)

// TenantBlacklist 是工具级租户黑名单的运行期形态：工具名 → 被拉黑的租户集合。装配层按
// llm_tool_tenant_blacklists 的关联行构建，agent 在每次模型调用前据此过滤下发给模型的工具
// schema，未登记的工具视为无黑名单（对所有租户可用）。
type TenantBlacklist map[string]map[string]struct{}

// Allows 报告指定租户是否可用该工具：工具未登记黑名单、或租户不在黑名单内时返回 true；
// 租户为空（未注入运行租户的嵌入式 / 测试装配）时同样返回 true，过滤由调用方按需决定。
func (b TenantBlacklist) Allows(toolName, tenant string) bool {
	if tenant == "" {
		return true
	}
	tenants, ok := b[toolName]
	if !ok {
		return true
	}
	_, blocked := tenants[tenant]
	return !blocked
}

// Spec 是单个工具的唯一登记项：名称、来源、版本、展示分组、参数 schema 与执行器构造一次声明。
// 新增工具只需在此登记（内置实现文件经 Register 登记，client 工具在 client_tools.go 声明），
// 出厂行与双语文案由守卫测试与 fixture 校验兜底。
type Spec struct {
	// Name 工具名（llm_tools.name，全局唯一），复用为 i18n 文案键的一部分
	Name string
	// Source 工具来源（builtin / mcp / client），取值来自枚举类 llmToolSource
	Source models.ToolSource
	// Server 所属 MCP 服务器名；builtin / client 为空（MCP 工具由装配层按行填充）
	Server string
	// Version 工具版本（builtin / client 为声明版本，MCP 为远端服务器版本；空表示未知）
	Version string
	// Group 前端展示分组（与参数注册表的 Group 同义）
	Group string
	// Schema 参数 schema：client 工具在此单点声明；builtin 为空时由执行器的 Info 派生
	Schema *schema.ToolInfo
	// Build 执行器构造：client 工具同样在此构造（挂起后由前端执行，但执行器仍由后端构建）
	Build Builder
	// Client 标记该工具走挂起 / 审批通道（由前端执行），与 Source 一致时为冗余表达
	Client bool
}

// Specs 是全部工具的登记表，声明顺序即前端展示顺序（内置在前、client 在后）。
var Specs []Spec

// specsByName 是工具名到登记项的索引，仅供本包解析使用。
var specsByName = map[string]Spec{}

// Register 登记一个工具，应由声明所在的 init 期调用。名称空、来源非枚举成员、分组空、构造器为
// nil 或同名重复登记均视为编程缺陷，直接 panic（fail fast），避免非法注册表在生产中以残缺形态运行。
func Register(spec Spec) {
	if spec.Name == "" {
		panic("ai/tools: register a tool with an empty name")
	}
	if spec.Source == "" {
		panic("ai/tools: register tool " + spec.Name + " with an empty source")
	}
	if spec.Group == "" {
		panic("ai/tools: register tool " + spec.Name + " with an empty group")
	}
	if spec.Build == nil {
		panic("ai/tools: register tool " + spec.Name + " with a nil builder")
	}
	if _, dup := specsByName[spec.Name]; dup {
		panic("ai/tools: duplicate tool registration: " + spec.Name)
	}
	Specs = append(Specs, spec)
	specsByName[spec.Name] = spec
}

// LookupSpec 按名查询工具登记项，未登记时返回 ok=false。
func LookupSpec(name string) (Spec, bool) {
	spec, ok := specsByName[name]
	return spec, ok
}

// SpecsBySource 返回指定来源的登记项（保持声明顺序）。
func SpecsBySource(source models.ToolSource) []Spec {
	out := make([]Spec, 0, len(Specs))
	for _, spec := range Specs {
		if spec.Source == source {
			out = append(out, spec)
		}
	}
	return out
}

// Build 按名解析工具的执行器并注入依赖，返回可被 ADK 消费的 eino tool.BaseTool。键未注册即视为
// 编程缺陷（元信息与实现漂移），返回英文错误；是否告警还是中止由调用方决定。
func Build(ctx context.Context, name string, deps Deps) (tool.BaseTool, error) {
	spec, ok := LookupSpec(name)
	if !ok {
		return nil, errors.Newf("ai/tools: tool %q has no registered implementation, the metadata registry and the implementation registry have drifted apart", name)
	}
	built, err := spec.Build(ctx, deps)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return built, nil
}

// ToolInfo 返回工具的参数 schema：client 工具直接取登记项；builtin 工具缺省时解析执行器的 Info。
func ToolInfo(ctx context.Context, spec Spec, deps Deps) (*schema.ToolInfo, error) {
	if spec.Schema != nil {
		return spec.Schema, nil
	}
	built, err := Build(ctx, spec.Name, deps)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	info, err := built.Info(ctx)
	if err != nil {
		return nil, errors.Wrapf(err, "ai/tools: tool %q has no info", spec.Name)
	}
	return info, nil
}

// IsClientTool 判断工具名是否为已登记的 client 工具：是则本次调用须挂起等待前端审批与执行
// （本地不派发），否则按本地工具执行。
func IsClientTool(name string) bool {
	spec, ok := LookupSpec(name)
	return ok && spec.Client
}

// IsQuestionnaireTool 判断工具名是否为问卷类 client 工具（当前仅 ask_user）：此类调用只向用户
// 提问、无副作用，供上层据此将其豁免人工审核。
func IsQuestionnaireTool(name string) bool {
	return name == contract.AskUserToolName
}

// Names 返回已登记的工具名（字典序），供守卫测试与诊断使用。
func Names() []string {
	names := make([]string, 0, len(Specs))
	for _, spec := range Specs {
		names = append(names, spec.Name)
	}
	sort.Strings(names)
	return names
}

// Ref 是工具在本次装配中的来源引用：名称、来源、所属 MCP 服务器与版本。审核日志等按名追溯
// 工具来源时使用；MCP 工具不进入本注册表（其 schema 实时取远端），故由装配层按 llm_tools 行与
// 服务器名填充。
type Ref struct {
	// Name 工具名
	Name string
	// Source 工具来源（builtin / mcp / client）
	Source models.ToolSource
	// Server 所属 MCP 服务器名（非 MCP 工具为空）
	Server string
	// Version 工具版本（MCP 工具未知时为空）
	Version string
}

// RefFromSpec 由登记项构造来源引用。
func RefFromSpec(spec Spec) Ref {
	return Ref{Name: spec.Name, Source: spec.Source, Server: spec.Server, Version: spec.Version}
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

// init 向工具注册表集中登记全部内置工具与 client 工具：静态工具无运行期依赖，构造期即完成 schema
// 推导、按名复用同一实例；mermaid_check 与 client 工具按 Deps 逐次构造。集中登记使
// 「工具元信息（config.ToolSpecs）/ 实现 / 出厂行」三处的漂移只能在编译期与守卫测试中暴露一次。
func init() {
	static := []struct {
		name  string
		built tool.BaseTool
	}{
		{"json", jsonTool},
		{"csv_parse", csvParseTool},
		{"url_parse", urlParseTool},
		{"datetime_calc", datetimeCalcTool},
		{"hash", hashTool},
		{"encode_convert", encodeConvertTool},
		{"uuid", uuidTool},
		{"poly_solve", polySolveTool},
		{"linear_solve", linearSolveTool},
		{"root_find", rootFindTool},
		{"nonlinear_solve", nonlinearSolveTool},
		{"knowledge_search", knowledgeSearchTool},
		{"math_eval", mathEvalTool},
		{"unit_convert", unitConvertTool},
		{"base_convert", baseConvertTool},
		{"memory_write", memoryWriteTool},
		{"regex", regexTool},
		{"json_diff", jsonDiffTool},
		{"text_stats", textStatsTool},
	}
	for _, item := range static {
		built := item.built
		Register(Spec{
			Name:    item.name,
			Source:  models.ToolSourceBuiltin,
			Version: "1",
			Group:   "builtin",
			Build: func(context.Context, Deps) (tool.BaseTool, error) {
				return built, nil
			},
		})
	}
	Register(Spec{
		Name:    "mermaid_check",
		Source:  models.ToolSourceBuiltin,
		Version: "1",
		Group:   "builtin",
		Build:   newMermaidCheckTool,
	})
	for _, spec := range clientSpecs() {
		Register(spec)
	}
}
