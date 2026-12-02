// Package tag 提供标签域（规则 / 规则样本 / 事件规则 / 事件记录 / S3 样本）的 API 处理器与视图
// In/Out 结构体。
package tag

import (
	// 标准库
	"net/http"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/ai/capability"
	"zhongkuisec.com/zhongkui/internal/manager/views"
)

// RegisterRoutes 注册 /api/v1/tag-event 标签事件接口路由。
// 标签事件分类下的规则管理，与流量审计同级的独立分类；
// 后续标签事件记录、告警配置、告警记录等功能均在此分类下扩展。
// 认证 / RBAC / 命名空间等公共中间件挂在父组上继承；核心库 / raw 库 / S3 / SQLite vtable 池 /
// 标签引擎等静态依赖改由 views.Bind 在注册期注入，不再挂载注入中间件。
func RegisterRoutes(ctx *views.RegisterContext) {
	tagEventGroup := ctx.V1Group.Group(
		"/tag-event", // 标签事件接口路径前缀
		// 统一访问控制链：命名空间提取 → 租户校验 → 认证（租户范围内）→ RBAC → 授权
		ctx.TenantChain...,
	)

	// ========== 标签识别规则：/api/v1/tag-event/tag-rule ==========
	// 标签事件命名空间下的标签识别规则管理（增删改查、启停、校验、dry-run 与版本回滚）。
	// 命名空间化：规则归属请求命名空间；写路径需要标签引擎中间件失效缓存与广播变更。
	{
		tagRuleGroup := tagEventGroup.Group("/tag-rule")
		// 标签规则列表查询 - 支持分页、搜索和排序
		tagRuleGroup.POST("/list", views.Bind(ctx.Deps, TagRuleListGet))
		// 标签规则列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.TagRuleListGetSearchIn, *TagRuleListOut](tagRuleGroup, "/list", "标签规则列表查询 - 支持分页、搜索和排序",
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.list",
				Domain:    "tag",
				Intent:    "查看标签规则列表与启用状态",
				Entities:  []string{"tag_rules"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建标签规则 - 创建新的标签识别规则（归属当前请求命名空间）
		tagRuleGroup.POST("/create", views.Bind(ctx.Deps, TagRuleCreate))
		// 创建标签规则元信息：写入能力，供 AI 在「风险标签 Rego 规则共创」流程中经 api_invoke
		// 在用户审批后创建规则；名称在当前命名空间同模型分组内唯一，新建默认启用。
		views.RegisterApi(tagRuleGroup, "/create", "创建标签规则 - 创建新的标签识别规则（归属当前请求命名空间）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleCreateIn]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.create",
				Domain:    "tag",
				Intent:    "创建标签规则（写入，需用户在审批卡片上确认）",
				Entities:  []string{"tag_rules"},
				Access:    capability.AccessWrite,
				Invokable: true,
			}),
		)
		// 标签规则详情查询 - 根据ID获取规则详细信息
		tagRuleGroup.POST("/:id/get", views.Bind(ctx.Deps, TagRuleDetailGet))
		// 标签规则详情元信息
		views.RegisterApi(tagRuleGroup, "/:id/get", "标签规则详情查询 - 根据ID获取规则详细信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TagRuleDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.detail",
				Domain:    "tag",
				Intent:    "查看标签规则详情",
				Entities:  []string{"tag_rules"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则信息更新 - 更新规则描述/内容/启用状态
		tagRuleGroup.POST("/:id/update", views.Bind(ctx.Deps, TagRuleUpdate))
		// 标签规则信息更新元信息
		views.RegisterApi(tagRuleGroup, "/:id/update", "标签规则信息更新 - 更新规则描述/内容/启用状态", views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleUpdateIn]()))
		// 删除标签规则 - 批量删除规则及其全部历史版本
		tagRuleGroup.POST("/delete", views.Bind(ctx.Deps, TagRuleBatchDelete))
		// 删除标签规则元信息
		views.RegisterApi(tagRuleGroup, "/delete", "删除标签规则 - 批量删除规则及其全部历史版本",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 启用标签规则 - 批量启用规则
		tagRuleGroup.POST("/enable", views.Bind(ctx.Deps, TagRuleBatchSetEnabled(true)))
		// 启用标签规则元信息
		views.RegisterApi(tagRuleGroup, "/enable", "启用标签规则 - 批量启用规则",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 停用标签规则 - 批量停用规则
		tagRuleGroup.POST("/disable", views.Bind(ctx.Deps, TagRuleBatchSetEnabled(false)))
		// 停用标签规则元信息
		views.RegisterApi(tagRuleGroup, "/disable", "停用标签规则 - 批量停用规则",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 标签规则语法校验 - 校验 Rego 源码语法与契约，返回带行列号的错误
		tagRuleGroup.POST("/validate", TagRuleValidate)
		// 标签规则语法校验元信息
		views.RegisterApi(tagRuleGroup, "/validate", "标签规则语法校验 - 校验 Rego 源码语法与契约，返回带行列号的错误",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleValidateIn](), views.WithBodyOutput[TagRuleValidateOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.validate",
				Domain:    "tag",
				Intent:    "校验标签规则 Rego 语法与契约（不落库）",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则单规则 dry-run - 对一条候选规则评估 JSON 输入文档，输出运行细节
		tagRuleGroup.POST("/single/dry-run", views.Bind(ctx.Deps, TagRuleDryRun))
		// 标签规则单规则 dry-run 元信息
		views.RegisterApi(tagRuleGroup, "/single/dry-run", "标签规则单规则 dry-run - 对一条候选规则评估 JSON 输入文档，输出运行细节",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleDryRunRuleIn](), views.WithBodyOutput[TagRuleDryRunOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.dry-run",
				Domain:    "tag",
				Intent:    "对单条候选标签规则执行 dry-run（不落库）",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则规则组 dry-run - 对一组候选规则评估 JSON 输入文档，输出逐规则与合并标签
		tagRuleGroup.POST("/group/dry-run", views.Bind(ctx.Deps, TagRuleDryRunGroup))
		// 标签规则规则组 dry-run 元信息
		views.RegisterApi(tagRuleGroup, "/group/dry-run", "标签规则规则组 dry-run - 对一组候选规则评估 JSON 输入文档，输出逐规则与合并标签",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleDryRunGroupIn](), views.WithBodyOutput[TagRuleDryRunOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.dry-run.group",
				Domain:    "tag",
				Intent:    "对一组候选标签规则执行 dry-run（不落库）",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 标签规则版本列表 - 获取规则的全部历史版本
		tagRuleGroup.POST("/:id/version/list", views.Bind(ctx.Deps, TagRuleVersionList))
		// 标签规则版本列表元信息
		views.RegisterApi(tagRuleGroup, "/:id/version/list", "标签规则版本列表 - 获取规则的全部历史版本",
			views.WithMethod(http.MethodPost),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.version.list",
				Domain:    "tag",
				Intent:    "查看标签规则历史版本",
				Entities:  []string{"tag_rule_versions"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则回滚 - 将规则回滚到指定历史版本
		tagRuleGroup.POST("/:id/version/:version/rollback", views.Bind(ctx.Deps, TagRuleVersionRollback))
		// 标签规则回滚元信息
		views.RegisterApi(tagRuleGroup, "/:id/version/:version/rollback", "标签规则回滚 - 将规则回滚到指定历史版本", views.WithMethod(http.MethodPost))
		// 标签规则目标模型元信息 - 返回输入文档字段元信息，供 Rego 编辑器补全与字段面板
		tagRuleGroup.POST("/model/metadata", TagRuleModelMetadata)
		// 标签规则目标模型元信息元信息
		views.RegisterApi(tagRuleGroup, "/model/metadata", "标签规则目标模型元信息 - 返回输入文档字段元信息，供 Rego 编辑器补全与字段面板",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleModelIn](), views.WithBodyOutput[TagRuleModelMetadataOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.model.metadata",
				Domain:    "tag",
				Intent:    "查看标签规则目标模型的字段元信息",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则目标模型样例 - 返回当前命名空间下的系统样例列表，缺失时懒供给
		tagRuleGroup.POST("/model/samples", views.Bind(ctx.Deps, TagRuleModelSamples))
		// 标签规则目标模型样例元信息
		views.RegisterApi(tagRuleGroup, "/model/samples", "标签规则目标模型样例 - 返回当前命名空间下的系统样例列表，缺失时懒供给",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleModelIn](), views.WithBodyOutput[TagRuleModelSamplesOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.model.samples",
				Domain:    "tag",
				Intent:    "查看标签规则目标模型样例",
				Entities:  []string{"tag_summings"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则自定义 OPA 内置函数元信息 - 供 Rego 编辑器函数补全/悬停提示
		tagRuleGroup.POST("/functions", TagRuleFunctions)
		// 标签规则自定义 OPA 内置函数元信息
		views.RegisterApi(tagRuleGroup, "/functions", "标签规则自定义 OPA 内置函数元信息 - 供 Rego 编辑器函数补全/悬停提示",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TagRuleFunctionsOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.functions",
				Domain:    "tag",
				Intent:    "查看 Rego 自定义内置函数",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则 sqlite 语句元信息 - 返回当前命名空间已注册数据源 schema，供 Rego 编辑器 SQL 补全/提示
		tagRuleGroup.POST("/sqlite/meta", views.Bind(ctx.Deps, TagRuleSqliteMeta))
		// 标签规则 sqlite 语句元信息
		views.RegisterApi(tagRuleGroup, "/sqlite/meta", "标签规则 sqlite 语句元信息 - 返回当前命名空间已注册数据源 schema，供 Rego 编辑器 SQL 补全/提示",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TagRuleSqliteMetaOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule.sqlite.meta",
				Domain:    "tag",
				Intent:    "查看当前命名空间已注册数据源的 schema",
				Entities:  []string{"datasources"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== 标签规则样例：/api/v1/tag-event/tag-rule-sample ==========
	// 标签事件命名空间下的标签规则验证样例管理（样例归属命名空间，model/input 创建后不可变）
	{
		tagRuleSampleGroup := tagEventGroup.Group("/tag-rule-sample")
		// 标签规则样例列表查询 - 支持分页、搜索和排序
		tagRuleSampleGroup.POST("/list", views.Bind(ctx.Deps, TagRuleSampleListGet))
		// 标签规则样例列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.TagRuleSampleListGetSearchIn, *TagRuleSampleListOut](tagRuleSampleGroup, "/list", "标签规则样例列表查询 - 支持分页、搜索和排序",
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule-sample.list",
				Domain:    "tag",
				Intent:    "查看标签规则验证样例列表",
				Entities:  []string{"tag_rule_samples"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建标签规则样例 - 创建新的验证样例（归属当前请求命名空间，model/input 创建后不可变）
		tagRuleSampleGroup.POST("/create", views.Bind(ctx.Deps, TagRuleSampleCreate))
		// 创建标签规则样例元信息
		views.RegisterApi(tagRuleSampleGroup, "/create", "创建标签规则样例 - 创建新的验证样例（归属当前请求命名空间，model/input 创建后不可变）", views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleSampleCreateIn]()))
		// 标签规则样例详情查询 - 根据ID获取样例完整信息
		tagRuleSampleGroup.POST("/:id/get", views.Bind(ctx.Deps, TagRuleSampleDetailGet))
		// 标签规则样例详情元信息
		views.RegisterApi(tagRuleSampleGroup, "/:id/get", "标签规则样例详情查询 - 根据ID获取样例完整信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TagRuleSampleDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.rule-sample.detail",
				Domain:    "tag",
				Intent:    "查看标签规则验证样例详情",
				Entities:  []string{"tag_rule_samples"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签规则样例信息更新 - 仅允许更新样例名称与说明（model/input 不可变）
		tagRuleSampleGroup.POST("/:id/update", views.Bind(ctx.Deps, TagRuleSampleUpdate))
		// 标签规则样例信息更新元信息
		views.RegisterApi(tagRuleSampleGroup, "/:id/update", "标签规则样例信息更新 - 仅允许更新样例名称与说明（model/input 不可变）", views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleSampleUpdateIn]()))
		// 删除标签规则样例 - 批量删除指定样例
		tagRuleSampleGroup.POST("/delete", views.Bind(ctx.Deps, TagRuleSampleBatchDelete))
		// 删除标签规则样例元信息
		views.RegisterApi(tagRuleSampleGroup, "/delete", "删除标签规则样例 - 批量删除指定样例",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagRuleSampleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
	}

	// ========== 标签事件规则：/api/v1/tag-event/tag-event-rule ==========
	// 标签事件命名空间下的标签事件规则管理（增删改查、启停、表达式校验、dry-run 与版本回滚）。
	// dry-run 查询 tag_summings 所需 raw 库中间件已由 tagEventGroup 父组提供。
	{
		tagEventRuleGroup := tagEventGroup.Group("/tag-event-rule")
		// 标签事件规则列表查询 - 支持分页、搜索和排序
		tagEventRuleGroup.POST("/list", views.Bind(ctx.Deps, TagEventRuleListGet))
		// 标签事件规则列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.TagEventRuleListGetSearchIn, *TagEventRuleListOut](tagEventRuleGroup, "/list", "标签事件规则列表查询 - 支持分页、搜索和排序",
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event-rule.list",
				Domain:    "tag",
				Intent:    "查看标签事件规则列表",
				Entities:  []string{"tag_event_rules"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建标签事件规则 - 创建新的标签事件规则，创建前逐条件校验表达式语法
		tagEventRuleGroup.POST("/create", views.Bind(ctx.Deps, TagEventRuleCreate))
		// 创建标签事件规则元信息
		views.RegisterApi(tagEventRuleGroup, "/create", "创建标签事件规则 - 创建新的标签事件规则，创建前逐条件校验表达式语法", views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleCreateIn]()))
		// 标签事件规则详情查询 - 根据ID获取规则详细信息
		tagEventRuleGroup.POST("/:id/get", views.Bind(ctx.Deps, TagEventRuleDetailGet))
		// 标签事件规则详情元信息
		views.RegisterApi(tagEventRuleGroup, "/:id/get", "标签事件规则详情查询 - 根据ID获取规则详细信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TagEventRuleDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event-rule.detail",
				Domain:    "tag",
				Intent:    "查看标签事件规则详情",
				Entities:  []string{"tag_event_rules", "tag_event_conditions"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签事件规则信息更新 - 更新规则描述/匹配策略/启用状态/条件集合，更新前快照当前版本
		tagEventRuleGroup.POST("/:id/update", views.Bind(ctx.Deps, TagEventRuleUpdate))
		// 标签事件规则信息更新元信息
		views.RegisterApi(tagEventRuleGroup, "/:id/update", "标签事件规则信息更新 - 更新规则描述/匹配策略/启用状态/条件集合，更新前快照当前版本", views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleUpdateIn]()))
		// 删除标签事件规则 - 批量删除规则及其全部条件与历史版本
		tagEventRuleGroup.POST("/delete", views.Bind(ctx.Deps, TagEventRuleBatchDelete))
		// 删除标签事件规则元信息
		views.RegisterApi(tagEventRuleGroup, "/delete", "删除标签事件规则 - 批量删除规则及其全部条件与历史版本",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 启用标签事件规则 - 批量启用规则
		tagEventRuleGroup.POST("/enable", views.Bind(ctx.Deps, TagEventRuleBatchSetEnabled(true)))
		// 启用标签事件规则元信息
		views.RegisterApi(tagEventRuleGroup, "/enable", "启用标签事件规则 - 批量启用规则",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 停用标签事件规则 - 批量停用规则
		tagEventRuleGroup.POST("/disable", views.Bind(ctx.Deps, TagEventRuleBatchSetEnabled(false)))
		// 停用标签事件规则元信息
		views.RegisterApi(tagEventRuleGroup, "/disable", "停用标签事件规则 - 批量停用规则",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 标签事件规则表达式校验 - 校验条件表达式语法，返回精炼后的标准表达式或错误消息
		tagEventRuleGroup.POST("/validate", TagEventRuleValidate)
		// 标签事件规则表达式校验元信息
		views.RegisterApi(tagEventRuleGroup, "/validate", "标签事件规则表达式校验 - 校验条件表达式语法，返回精炼后的标准表达式或错误消息",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleValidateIn](), views.WithBodyOutput[TagEventRuleValidateOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event-rule.validate",
				Domain:    "tag",
				Intent:    "校验标签事件规则表达式（不落库）",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 标签事件规则 dry-run - 对一条候选规则（不落库）执行事件检测，查询 tag_summings
		tagEventRuleGroup.POST("/dry-run", views.Bind(ctx.Deps, TagEventRuleDryRun))
		// 标签事件规则 dry-run 元信息
		views.RegisterApi(tagEventRuleGroup, "/dry-run", "标签事件规则 dry-run - 对一条候选规则（不落库）执行事件检测，查询 tag_summings",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleDryRunIn](), views.WithBodyOutput[TagEventRuleDryRunOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event-rule.dry-run",
				Domain:    "tag",
				Intent:    "对候选标签事件规则执行 dry-run（不落库）",
				Entities:  []string{"tag_summings"},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 标签事件规则版本列表 - 获取规则的全部历史版本
		tagEventRuleGroup.POST("/:id/version/list", views.Bind(ctx.Deps, TagEventRuleVersionList))
		// 标签事件规则版本列表元信息
		views.RegisterApi(tagEventRuleGroup, "/:id/version/list", "标签事件规则版本列表 - 获取规则的全部历史版本",
			views.WithMethod(http.MethodPost),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event-rule.version.list",
				Domain:    "tag",
				Intent:    "查看标签事件规则历史版本",
				Entities:  []string{"tag_event_rule_versions"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签事件规则回滚 - 将规则回滚到指定历史版本，回滚前先快照当前内容
		tagEventRuleGroup.POST("/:id/version/:version/rollback", views.Bind(ctx.Deps, TagEventRuleVersionRollback))
		// 标签事件规则回滚元信息
		views.RegisterApi(tagEventRuleGroup, "/:id/version/:version/rollback", "标签事件规则回滚 - 将规则回滚到指定历史版本，回滚前先快照当前内容", views.WithMethod(http.MethodPost))
	}

	// ========== 标签事件记录：/api/v1/tag-event/record ==========
	// 标签事件记录管理：记录列表/详情查询与手动关闭（置为 closed），
	// 详情关联展示该事件触发的多条通知发送记录。
	{
		eventGroup := tagEventGroup.Group("/record")
		// 标签事件记录列表 - 支持分页、搜索、排序与筛选
		eventGroup.POST("/list", views.Bind(ctx.Deps, TagEventRecordListGet))
		// 标签事件记录列表自省信息 - 返回搜索选项、表格列与出参结构体定义
		views.RegisterListApi[*views.TagEventRecordListGetSearchIn, *TagEventRecordListOut](eventGroup, "/list", "标签事件记录列表 - 支持分页、搜索、排序与筛选",
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event.list",
				Domain:    "tag",
				Intent:    "查看标签事件（风险）记录列表",
				Entities:  []string{"tag_event_records"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签事件记录详情 - 返回事件基础信息、命中明细与关联发送记录
		eventGroup.POST("/:id/get", views.Bind(ctx.Deps, TagEventRecordDetailGet))
		// 标签事件记录详情元信息
		views.RegisterApi(eventGroup, "/:id/get", "标签事件记录详情 - 返回事件基础信息、命中明细与关联发送记录",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TagEventRecordDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event.detail",
				Domain:    "tag",
				Intent:    "查看单条标签事件的命中明细与通知记录",
				Entities:  []string{"tag_event_records", "tag_event_record_hits"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 批量关闭标签事件记录 - 将当前命名空间下未关闭的事件记录置为 closed
		eventGroup.POST("/close", views.Bind(ctx.Deps, TagEventRecordBatchClose))
		// 批量关闭标签事件记录元信息
		views.RegisterApi(eventGroup, "/close", "批量关闭标签事件记录 - 将当前命名空间下未关闭的事件记录置为 closed",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRuleBatchIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 命中条件原始数据反查 - 前端透传命中明细的模型、原始记录 ID 列表与入库时间范围，
		// 后端按 created_at 分区预筛查询对应明细行（不再回查命中明细归属）
		eventGroup.POST("/hit/records", views.Bind(ctx.Deps, TagEventRecordHitRecordsGet))
		// 命中条件原始数据反查元信息
		views.RegisterApi(eventGroup, "/hit/records", "命中条件原始数据反查 - 前端透传命中明细的模型、原始记录 ID 列表与入库时间范围",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TagEventRecordHitRecordsIn](), views.WithBodyOutput[TagEventRecordHitRecordsOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "tag.event.hit.records",
				Domain:    "tag",
				Intent:    "反查标签事件命中条件的原始记录",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}
}
