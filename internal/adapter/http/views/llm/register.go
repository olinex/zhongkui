// Package llm 提供 AI 助手 admin 配置接口（/api/v1/admin/llm/*）的路由注册与处理器。
//
// 接口分五组，共同构成 AI 运行时的配置面：
//   - 模型注册表（model.*）：LLM 端点（OpenAI 兼容）的增删改查与连通性测试；
//     apiKey 明文提交、密文落库、密文回显（不提供明文回显）。
//   - 档位绑定（binding.*）：把注册表内的模型绑定到 flash / standard / advanced / embedding
//     四个槽位，槽位可用性以 AI 运行时快照为权威。
//   - Agent 参数覆盖（param.*）：按代码内参数注册表（唯一事实来源）暴露参数元信息与
//     默认值，并支持对 agent_params 表做覆盖写入与重置。
//   - MCP 服务器注册表（mcp.*）：远程 MCP 端点的增删改查、连通性测试与工具清单同步；
//     headers 明文提交、密文落库、密文回显。
//   - 工具注册表（tool.*）：工具清单查询、批量启用/停用、批量删除（内置工具不可删除）与
//     工具级租户黑名单设置（整体替换，空清单即清空）。
//
// 五组写路径在 DB 提交后统一执行 afterConfigWrite：经统一配置变更总线发布一次 AI 域变更
// 信号，由总线先收敛本进程运行时（整体重建），再广播通知其它进程同样收敛。
package llm

import (
	// 标准库
	"net/http"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
)

// RegisterRoutes 注册 /api/v1/admin/llm AI 助手 admin 配置接口。
// 认证 / RBAC / 核心库 / 租户 / etcd 等公共中间件挂在分组上继承；LLM 配置等静态依赖
// 经 views.Deps 在注册期注入。
func RegisterRoutes(group *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	llmGroup := group.Group(
		"/admin/llm", // AI 助手 admin 配置接口路径前缀
		// 平台级 LLM 配置固定在内置 system 租户：显式携带其他租户直接阻断，
		// 后续认证与 RBAC 均在 system 范围内判定。核心库 / etcd / AI 运行时等静态依赖经
		// views.Deps 在注册期注入。
		access.SystemTenant...,
	)

	// ========== 模型注册表：/api/v1/admin/llm/model ==========
	// LLM 端点（OpenAI 兼容）注册表管理：增删改查与连通性测试。
	// 注册表为全局配置（不按租户隔离）；apiKey 明文提交、密文落库与回显。
	{
		// 模型列表查询 - 支持分页、排序与过滤（时间/名称/类型/启用状态），不返回凭据
		llmGroup.POST("/model/list", views.Bind(deps, LlmModelListGet))
		// 模型列表自省信息 - 返回搜索选项、表格列与出参结构体定义
		views.RegisterListApi[*views.LlmModelListGetSearchIn, *LlmModelListOut](llmGroup, "/model/list", "模型列表查询 - 支持分页、排序与过滤（时间/名称/类型/启用状态），不返回凭据",
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.model.list",
				Domain:    "llm",
				Intent:    "查看模型端点列表",
				Entities:  []string{"llm_models"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 注册模型端点 - 校验名称唯一、类型合法与端点字段合法后落库
		llmGroup.POST("/model/create", views.Bind(deps, LlmModelCreate))
		// 注册模型端点元信息
		views.RegisterApi(llmGroup, "/model/create", "注册模型端点 - 校验名称唯一、类型合法与端点字段合法后落库",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmModelCreateIn]()),
		)
		// 模型详情查询 - 根据ID获取端点完整配置（apiKey 为密文）
		llmGroup.POST("/model/:id/get", views.Bind(deps, LlmModelDetailGet))
		// 模型详情元信息
		views.RegisterApi(llmGroup, "/model/:id/get", "模型详情查询 - 根据ID获取端点完整配置（apiKey 为密文）",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[LlmModelDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.model.detail",
				Domain:    "llm",
				Intent:    "查看模型端点详情（凭据为密文）",
				Entities:  []string{"llm_models"},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 更新模型端点 - 类型不可变；apiKey 留空表示沿用原凭据
		llmGroup.POST("/model/:id/update", views.Bind(deps, LlmModelUpdate))
		// 更新模型端点元信息
		views.RegisterApi(llmGroup, "/model/:id/update", "更新模型端点 - 类型不可变；apiKey 留空表示沿用原凭据",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmModelUpdateIn]()),
		)
		// 删除模型 - 批量软删除；仍被档位绑定的模型拒绝删除
		llmGroup.POST("/model/delete", views.Bind(deps, LlmModelBatchDelete))
		// 删除模型元信息
		views.RegisterApi(llmGroup, "/model/delete", "删除模型 - 批量软删除；仍被档位绑定的模型拒绝删除",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmModelBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 测试模型端点连通性 - 不落库；支持「已注册模型 id」或「完整端点配置」两种用法
		llmGroup.POST("/model/test", views.Bind(deps, LlmModelTest))
		// 测试模型端点连通性元信息
		views.RegisterApi(llmGroup, "/model/test", "测试模型端点连通性 - 不落库；支持「已注册模型 id」或「完整端点配置」两种用法",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmModelTestIn](), views.WithBodyOutput[LlmModelTestOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.model.test",
				Domain:    "llm",
				Intent:    "测试模型端点连通性（不落库）",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
	}

	// ========== 档位绑定：/api/v1/admin/llm/binding ==========
	// 把注册表内的模型绑定到固定档位（flash / standard / advanced / embedding）。
	// 绑定需满足类型匹配（对话档位要求 chat 模型、向量化槽位要求 embedding 模型）且模型已启用。
	{
		// 档位绑定列表 - 返回四个槽位的绑定摘要、槽位可用性与 AI 能力整体可用性
		llmGroup.POST("/binding/list", views.Bind(deps, LlmBindingListGet))
		// 档位绑定列表元信息
		views.RegisterApi(llmGroup, "/binding/list", "档位绑定列表 - 返回四个槽位的绑定摘要、槽位可用性与 AI 能力整体可用性",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[LlmBindingListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.binding.list",
				Domain:    "llm",
				Intent:    "查看档位绑定与可用性",
				Entities:  []string{"llm_bindings", "llm_models"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 绑定档位 - 校验模型存在、已启用且类型与档位匹配后写入（重复绑定覆盖为最新模型）
		llmGroup.POST("/binding/:slot/set", views.Bind(deps, LlmBindingSet))
		// 绑定档位元信息
		views.RegisterApi(llmGroup, "/binding/:slot/set", "绑定档位 - 校验模型存在、已启用且类型与档位匹配后写入（重复绑定覆盖为最新模型）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmBindingSetIn]()),
		)
		// 解绑档位 - 删除该槽位绑定记录（不存在时幂等成功）
		llmGroup.POST("/binding/:slot/unbind", views.Bind(deps, LlmBindingUnbind))
		// 解绑档位元信息（无请求体与响应体）
		views.RegisterApi(llmGroup, "/binding/:slot/unbind", "解绑档位 - 删除该槽位绑定记录（不存在时幂等成功）",
			views.WithMethod(http.MethodPost),
		)
	}

	// ========== Agent 参数覆盖：/api/v1/admin/llm/param ==========
	// 参数元信息来自代码内注册表（唯一事实来源）；覆盖值落 agent_params 表，空值等价于重置。
	{
		// 参数列表查询 - 返回元信息、默认值与当前生效值（label / comment 跟随请求语言）
		llmGroup.POST("/param/list", views.Bind(deps, LlmParamListGet))
		// 参数列表元信息
		views.RegisterApi(llmGroup, "/param/list", "参数列表查询 - 返回元信息、默认值与当前生效值（label / comment 跟随请求语言）",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[LlmParamListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.param.list",
				Domain:    "llm",
				Intent:    "查看 Agent 参数元信息与生效值",
				Entities:  []string{"agent_params"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 覆盖参数 - 批量提交 {key, value}；键必须已声明、值须符合声明类型
		llmGroup.POST("/param/set", views.Bind(deps, LlmParamSet))
		// 覆盖参数元信息
		views.RegisterApi(llmGroup, "/param/set", "覆盖参数 - 批量提交 {key, value}；键必须已声明、值须符合声明类型",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmParamSetIn]()),
		)
		// 重置参数 - 按分组（优先）或按键列表删除覆盖记录
		llmGroup.POST("/param/reset", views.Bind(deps, LlmParamReset))
		// 重置参数元信息
		views.RegisterApi(llmGroup, "/param/reset", "重置参数 - 按分组（优先）或按键列表删除覆盖记录",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmParamResetIn]()),
		)
	}

	// ========== MCP 服务器注册表：/api/v1/admin/llm/mcp ==========
	// 远程 MCP 端点管理：增删改查、连通性测试与工具清单同步。
	// 注册表为全局配置（不按租户隔离）；headers 明文提交、密文落库与回显。
	{
		// MCP 服务器列表查询 - 支持分页、排序与过滤（时间/名称/传输方式/启用状态），headers 为密文
		llmGroup.POST("/mcp/list", views.Bind(deps, McpServerListGet))
		// MCP 服务器列表自省信息 - 返回搜索选项、表格列与出参结构体定义
		views.RegisterListApi[*views.McpServerListGetSearchIn, *McpServerListOut](llmGroup, "/mcp/list", "MCP 服务器列表查询 - 支持分页、排序与过滤（时间/名称/传输方式/启用状态），headers 为密文",
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.mcp.list",
				Domain:    "llm",
				Intent:    "查看 MCP 服务器列表",
				Entities:  []string{"mcp_servers"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 注册 MCP 服务器 - 校验名称唯一、传输方式合法与端点字段合法后落库
		llmGroup.POST("/mcp/create", views.Bind(deps, McpServerCreate))
		// 注册 MCP 服务器元信息
		views.RegisterApi(llmGroup, "/mcp/create", "注册 MCP 服务器 - 校验名称唯一、传输方式合法与端点字段合法后落库",
			views.WithMethod(http.MethodPost, views.WithBodyInput[McpServerCreateIn]()),
		)
		// MCP 服务器详情查询 - 根据ID获取端点完整配置（headers 为密文）
		llmGroup.POST("/mcp/:id/get", views.Bind(deps, McpServerDetailGet))
		// MCP 服务器详情元信息
		views.RegisterApi(llmGroup, "/mcp/:id/get", "MCP 服务器详情查询 - 根据ID获取端点完整配置（headers 为密文）",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[McpServerDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.mcp.detail",
				Domain:    "llm",
				Intent:    "查看 MCP 服务器详情（凭据为密文）",
				Entities:  []string{"mcp_servers"},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 更新 MCP 服务器 - 传输方式可改；headers 留空表示沿用原凭据
		llmGroup.POST("/mcp/:id/update", views.Bind(deps, McpServerUpdate))
		// 更新 MCP 服务器元信息
		views.RegisterApi(llmGroup, "/mcp/:id/update", "更新 MCP 服务器 - 传输方式可改；headers 留空表示沿用原凭据",
			views.WithMethod(http.MethodPost, views.WithBodyInput[McpServerUpdateIn]()),
		)
		// 删除 MCP 服务器 - 批量软删除，并在事务内一并软删其同步出的工具行
		llmGroup.POST("/mcp/delete", views.Bind(deps, McpServerBatchDelete))
		// 删除 MCP 服务器元信息
		views.RegisterApi(llmGroup, "/mcp/delete", "删除 MCP 服务器 - 批量软删除，并在事务内一并软删其同步出的工具行",
			views.WithMethod(http.MethodPost, views.WithBodyInput[McpServerBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 测试 MCP 服务器连通性 - 不落库；返回远端 tools/list 发现的工具数量与名称清单
		llmGroup.POST("/mcp/test", views.Bind(deps, McpServerTest))
		// 测试 MCP 服务器连通性元信息
		views.RegisterApi(llmGroup, "/mcp/test", "测试 MCP 服务器连通性 - 不落库；返回远端 tools/list 发现的工具数量与名称清单",
			views.WithMethod(http.MethodPost, views.WithBodyInput[McpServerTestIn](), views.WithBodyOutput[McpServerTestOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.mcp.test",
				Domain:    "llm",
				Intent:    "测试 MCP 服务器连通性（不落库）",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 同步工具清单 - 把远端 tools/list 对账进工具注册表（事务）
		llmGroup.POST("/mcp/:id/sync", views.Bind(deps, McpServerSync))
		// 同步工具清单元信息 - 返回新增/刷新/清理的工具行数
		views.RegisterApi(llmGroup, "/mcp/:id/sync", "同步工具清单 - 把远端 tools/list 对账进工具注册表（事务）",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[McpServerSyncOut]()),
		)
	}

	// ========== 工具注册表：/api/v1/admin/llm/tool ==========
	// 工具清单查询与批量操作；内置工具由代码内注册表声明，接口不得删除。
	{
		// 工具列表查询 - 支持分页、排序与过滤（时间/名称/来源/启用状态）
		llmGroup.POST("/tool/list", views.Bind(deps, LlmToolListGet))
		// 工具列表自省信息 - 返回搜索选项、表格列与出参结构体定义
		views.RegisterListApi[*views.LlmToolListGetSearchIn, *LlmToolListOut](llmGroup, "/tool/list", "工具列表查询 - 支持分页、排序与过滤（时间/名称/来源/启用状态）",
			views.WithCapability(views.CapabilityMeta{
				ID:        "llm.tool.list",
				Domain:    "llm",
				Intent:    "查看工具注册表",
				Entities:  []string{"llm_tools"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 批量启用/停用工具 - 按 id 统一写入目标启用状态
		llmGroup.POST("/tool/set-enabled", views.Bind(deps, LlmToolSetEnabled))
		// 批量启用/停用工具元信息
		views.RegisterApi(llmGroup, "/tool/set-enabled", "批量启用/停用工具 - 按 id 统一写入目标启用状态",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmToolSetEnabledIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 批量删除工具 - 批内含内置工具则整批拒绝
		llmGroup.POST("/tool/delete", views.Bind(deps, LlmToolBatchDelete))
		// 批量删除工具元信息
		views.RegisterApi(llmGroup, "/tool/delete", "批量删除工具 - 批内含内置工具则整批拒绝",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmToolBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 设置工具租户黑名单 - 以提交的租户名清单整体替换（空清单表示清空）
		llmGroup.POST("/tool/:id/blacklist/set", views.Bind(deps, LlmToolBlacklistSet))
		// 设置工具租户黑名单元信息
		views.RegisterApi(llmGroup, "/tool/:id/blacklist/set", "设置工具租户黑名单 - 以提交的租户名清单整体替换（空清单表示清空）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[LlmToolBlacklistSetIn]()),
		)
	}
}
