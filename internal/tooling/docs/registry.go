package docs

// Root 是文档根目录，相对于项目根。
const Root = "docs"

// GeneratedRoot 是生成文档根目录，相对 docs/：仅生成器写入，禁止人工修改。
const GeneratedRoot = "generated"

// CuratedRoot 是策展文档根目录，相对 docs/：仅人工（AI 起草 + 审校）写入，生成器禁止写入。
const CuratedRoot = "curated"

// Section 是文档的导航分区：描述读者旅程与领域，与文件系统目录、Diátaxis 分类相互独立。
type Section string

const (
	// SectionGettingStarted 是「开始使用」分区。
	SectionGettingStarted Section = "getting-started"
	// SectionConcepts 是「核心概念」分区。
	SectionConcepts Section = "concepts"
	// SectionGuides 是「操作指南」分区。
	SectionGuides Section = "guides"
	// SectionReference 是「参考」分区。
	SectionReference Section = "reference"
	// SectionAI 是「AI 能力」分区。
	SectionAI Section = "ai"
	// SectionContribute 是「贡献与治理」分区。
	SectionContribute Section = "contribute"
)

// Sections 返回全部导航分区，顺序即站点与目录的展示顺序。
func Sections() []Section {
	return []Section{
		SectionGettingStarted,
		SectionConcepts,
		SectionGuides,
		SectionReference,
		SectionAI,
		SectionContribute,
	}
}

// Valid 报告分区取值是否合法。
func (s Section) Valid() bool {
	switch s {
	case SectionGettingStarted, SectionConcepts, SectionGuides, SectionReference, SectionAI, SectionContribute:
		return true
	default:
		return false
	}
}

// Label 返回分区中文展示名。
func (s Section) Label() string {
	switch s {
	case SectionGettingStarted:
		return "开始使用"
	case SectionConcepts:
		return "核心概念"
	case SectionGuides:
		return "操作指南"
	case SectionReference:
		return "参考"
	case SectionAI:
		return "AI 能力"
	case SectionContribute:
		return "贡献与治理"
	default:
		return string(s)
	}
}

// Source 是文档的来源，决定它落在哪个根目录、由谁写入。
type Source string

const (
	// SourceComment 表示由代码声明（包注释、接口元信息、模型、枚举、配置、CLI）派生，可随时重算。
	SourceComment Source = "comment"
	// SourceCurated 表示由人策展（AI 起草 + 人工审校），包含判断与取舍，不可被生成器覆盖。
	SourceCurated Source = "curated"
)

// Valid 报告来源取值是否合法。
func (s Source) Valid() bool {
	return s == SourceComment || s == SourceCurated
}

// Root 返回来源对应的根目录（相对 docs/）。
func (s Source) Root() string {
	switch s {
	case SourceComment:
		return GeneratedRoot
	case SourceCurated:
		return CuratedRoot
	default:
		return ""
	}
}

// AiIngest 是文档进入 RAG 时的分区取值；空串表示不进入 RAG。
type AiIngest string

const (
	// IngestGenerated 是包注释派生文档的分区。
	IngestGenerated AiIngest = "generated"
	// IngestCurated 是策展文档分区。
	IngestCurated AiIngest = "curated"
	// IngestNativeAPI 是原生接口知识分区。
	IngestNativeAPI AiIngest = "native_api"
	// IngestSchema 是数据表知识分区。
	IngestSchema AiIngest = "schema"
	// IngestCapability 是能力剧本分区。
	IngestCapability AiIngest = "capability"
)

// Valid 报告 AI 摄入分区是否合法（空串合法，表示不摄入）。
func (i AiIngest) Valid() bool {
	switch i {
	case "", IngestGenerated, IngestCurated, IngestNativeAPI, IngestSchema, IngestCapability:
		return true
	default:
		return false
	}
}

// Entry 表示一条已登记文档条目。
type Entry struct {
	// Category 是条目的 Diátaxis 分类。
	Category Category
	// Section 是条目的导航分区。
	Section Section
	// Group 是分区内的侧边栏父分类，用于把同主题条目收拢到可折叠分组；为空表示直接挂在分区下。
	Group string
	// Order 是分区内的展示顺序，同一分区内唯一。
	Order int
	// Title 是条目标题。
	Title string
	// Summary 是条目摘要，用于生成索引。
	Summary string
	// Roles 是建议阅读角色，可为多个；为空表示未标注（守卫测试将拦截）。
	Roles []Role
	// Scene 是适用场景说明，一句话描述读者在什么情境下读这篇文档。
	Scene string
	// Owner 是文档责任人（账号），用于 CODEOWNERS 与元信息头校验。
	Owner string
	// Source 是文档来源，决定写入根目录。
	Source Source
	// AiIngest 是进入 RAG 的分区；为空表示不进入 RAG。
	AiIngest AiIngest
	// Package 是内容来源的 Go 导入路径；仅 SourceComment 条目使用。
	Package string
	// Output 是相对于 docs/ 的输出路径，例如 curated/tutorials/linux-dev.md。
	Output string
	// NarrativeOnly 为 true 时按叙述档渲染（仅包注释）；为 false 时按参考档渲染。
	NarrativeOnly bool
}

// Registry 返回全部文档条目，是文档体系的唯一注册点。
// 每个包至多对应一个叙述档条目，避免相同知识内容被重复索引。
func Registry() []Entry {
	return []Entry{
		// ---------- 开始使用 ----------
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         1,
			Title:         "从这里开始：5 分钟认识 zhongkui",
			Summary:       "用能力层、数据层与进程层三层地图建立全局位置感，给出三条阅读路线与高频词速查。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev, RoleAdmin},
			Scene:         "第一次接触项目、不知道从哪读起时先看这一篇。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/00-start-here.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         2,
			Title:         "zhongkui 是什么：给网络流量做安检",
			Summary:       "用园区安检站类比讲清平台定位、四类核心能力、使用者视角与明确的能力边界。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev, RoleAdmin},
			Scene:         "需要一句话向别人解释项目、或想先确认它能做什么不能做什么时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/01-what-is-zhongkui.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         3,
			Title:         "一次点击的旅程：请求在系统里怎么走",
			Summary:       "以打开流量审计列表为例，讲清浏览器、租户、认证、授权、视图、领域与数据库之间的请求路径。",
			Roles:         []Role{RoleOps, RoleDev, RoleAdmin},
			Scene:         "想理解页面操作背后发生了什么、或第一次读后端代码时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/02-request-journey.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         4,
			Title:         "一个数据包的旅程：从网卡到看板",
			Summary:       "讲清采集端抓包、解密、切片上传、异步解析、明细与元数据分流，最终变成页面一行记录的完整链路。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev},
			Scene:         "想理解流量数据从哪来、为什么有延迟、排查「数据没到」时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/03-packet-journey.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         5,
			Title:         "从标签到告警：规则、事件和通知",
			Summary:       "用机场安检与具体例子串起标签规则、标签、事件规则、事件状态与通知投递，并解释四层校验与抑制。",
			Roles:         []Role{RoleSecOps, RoleAdmin, RoleDev},
			Scene:         "想把「这条请求可疑」变成「系统主动提醒」、或区分标签、事件与告警时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/04-tag-to-alert.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         6,
			Title:         "AI 助手怎么工作：模型、工具和知识库",
			Summary:       "用「会使用工具的实习生」讲清模型、工具、技能、知识库、记忆与审批的位置，以及一次问答的完整流程。",
			Roles:         []Role{RoleSecOps, RoleDev, RoleAdmin},
			Scene:         "想搞清楚 AI 助手如何访问数据、为什么需要审批、引用从哪来时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/05-ai-assistant.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         7,
			Title:         "代码地图：三个进程、六层目录和找代码的方法",
			Summary:       "用三扇门类比讲清 web、worker、capture 与 CLI，给出目录树、六层依赖方向与「找一个功能」的四步法。",
			Roles:         []Role{RoleDev},
			Scene:         "第一次打开仓库、准备改代码或不知道某个功能该去哪找时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/06-code-map.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "零基础入门",
			Order:         8,
			Title:         "下一步读什么：三条路线与文档地图",
			Summary:       "按产品、运维与研发给出后续阅读路线，并用「我想知道 X → 读哪篇」检索表连接说明、内核、操作与教程文档。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev, RoleAdmin},
			Scene:         "读完入门篇、面对几十篇文档不知道下一步翻哪篇时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/getting-started/07-next-steps.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "部署",
			Order:         10,
			Title:         "Linux 开发环境部署",
			Summary:       "安装工具链、启动本地依赖容器，并用源码运行 web/worker，用于开发与调试。",
			Roles:         []Role{RoleDev},
			Scene:         "在 Linux 上参与开发、调试，或需要本地运行源码验证改动时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/linux-dev.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "部署",
			Order:         20,
			Title:         "Linux 二进制部署",
			Summary:       "下载 Release 包，在 Linux 上用二进制、systemd 与 nginx 完成可长期运行的部署。",
			Roles:         []Role{RoleOps},
			Scene:         "在物理机或云主机上部署 Release 包、并需要 systemd 托管服务时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/deploy-binary.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "部署",
			Order:         30,
			Title:         "Docker Compose 部署",
			Summary:       "用 Docker Compose 在单机拉起 zhongkui 与全部依赖，并完成首次登录。",
			Roles:         []Role{RoleOps},
			Scene:         "希望快速试用或搭建单机环境、用一条命令拉起完整平台时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/deploy-docker-compose.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "部署",
			Order:         40,
			Title:         "Kubernetes Helm 部署",
			Summary:       "用 Helm 在 Kubernetes 部署 zhongkui，并连接外部数据库、缓存与对象存储。",
			Roles:         []Role{RoleOps},
			Scene:         "在 Kubernetes 集群中部署、需要连接外部依赖并配置 Ingress 与 OTel 时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/deploy-helm.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         50,
			Title:         "第 0 章：教程总览与系列路线",
			Summary:       "说明系列 13 章的依赖顺序、两条推荐路线与阅读前的整体准备。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev, RoleAdmin},
			Scene:         "第一次阅读本系列、想先了解章节顺序与推荐路线时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/00-roadmap.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         60,
			Title:         "第 1 章：接入流量",
			Summary:       "从创建访问密钥与采集器到启动采集端，让真实网络流量进入平台并在流量审计中可见。",
			Roles:         []Role{RoleOps},
			Scene:         "已有部署环境，需要把真实网络流量接入平台并在流量审计中看到记录时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/01-ingest-traffic.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         70,
			Title:         "第 2 章：Rego 规则讲解",
			Summary:       "讲清平台标签规则的契约、输入文档、内置函数与四层校验，能读懂并校验一条规则。",
			Roles:         []Role{RoleSecOps, RoleDev},
			Scene:         "第一次编写平台标签规则、需要理解规则契约、输入文档与校验机制时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/02-rego-basics.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         80,
			Title:         "第 3 章：实现你的第一个标签",
			Summary:       "在标签规则页新建、校验并用 dry-run 验证第一条规则，让流量记录打上自定义标签。",
			Roles:         []Role{RoleSecOps},
			Scene:         "已经理解 Rego 基础，想创建并验证第一条可用标签规则时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/03-first-tag.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         90,
			Title:         "第 4 章：告警事件如何产生",
			Summary:       "说明标签如何按窗口聚合成事件、如何抑制与流转，最终变成可投递的风险告警。",
			Roles:         []Role{RoleSecOps},
			Scene:         "想知道标签如何按窗口聚合成事件、事件如何抑制并最终变成告警时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/04-tag-event-lifecycle.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         100,
			Title:         "第 5 章：实现你的第一个风险规则",
			Summary:       "配置标签事件规则的条件、窗口与阈值，看到第一条状态为 alerting 的风险告警。",
			Roles:         []Role{RoleSecOps},
			Scene:         "已有一条能打标的规则，想配置条件并看到第一条 alerting 告警时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/05-first-risk-rule.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         110,
			Title:         "第 6 章：接入告警渠道",
			Summary:       "配置邮件或 Webhook 通知渠道、目标与通知组，并绑定到标签事件规则。",
			Roles:         []Role{RoleOps, RoleSecOps},
			Scene:         "告警已在平台内产生，需要把告警投递到邮件或 Webhook 时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/06-alert-channel.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         120,
			Title:         "第 7 章：第三方数据源查询",
			Summary:       "登记第三方数据源，并在 Rego 中用 sqlite.query 关联外部数据完成打标。",
			Roles:         []Role{RoleSecOps, RoleDev},
			Scene:         "规则需要关联外部黑名单、资产库等数据，需要在 Rego 中查询第三方数据源时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/07-datasource-query.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         130,
			Title:         "第 8 章：如何接入 AI",
			Summary:       "在 LLM 配置中登记对话与向量化模型、绑定档位，启用 AI 助手。",
			Roles:         []Role{RoleAdmin, RoleOps},
			Scene:         "平台尚未启用 AI 能力，需要配置对话模型、向量化档位并验证可用时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/08-ai-setup.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         140,
			Title:         "第 9 章：用 AI 助手分析数据",
			Summary:       "用 AI 助手以自然语言查询流量、标签与告警，并核对引用来源与审批动作。",
			Roles:         []Role{RoleSecOps},
			Scene:         "AI 已启用，想用自然语言查询流量、标签与告警并核对引用来源时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/09-ai-analyze-data.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         150,
			Title:         "第 10 章：与 AI 助手共创 Rego 规则",
			Summary:       "用内置共创技能澄清风险场景、起草并验证 Rego 规则，经审批写入标签规则。",
			Roles:         []Role{RoleSecOps, RoleDev},
			Scene:         "想通过对话澄清风险场景、起草并验证一条风险标签规则时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/10-ai-cocreate-rego.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         160,
			Title:         "第 11 章：周期性报告讲解",
			Summary:       "理解报告技能、计划与运行记录，创建并手动执行一次周期性报告。",
			Roles:         []Role{RoleSecOps},
			Scene:         "需要按日/周/月自动生成报告，并查看运行记录与正文时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/11-periodic-report.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         170,
			Title:         "第 12 章：与 AI 助手共创周期性报告",
			Summary:       "用内置共创技能访谈报告画像，生成报告技能并排入周期计划。",
			Roles:         []Role{RoleSecOps},
			Scene:         "想通过对话共创报告技能并排入周期计划时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/12-ai-cocreate-periodic-report.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryTutorial,
			Section:       SectionGettingStarted,
			Group:         "教程",
			Order:         180,
			Title:         "第 13 章：租户、用户、角色、权限与用户组",
			Summary:       "创建租户与用户，用角色、用户组和 RBAC 策略完成多租户隔离与授权，并用邀请码引入已有账号。",
			Roles:         []Role{RoleAdmin},
			Scene:         "需要为团队成员开账号、组合角色权限、分组授权、邀请已有账号跨租户协作并隔离租户数据时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/tutorials/13-tenant-user-permission.md",
			NarrativeOnly: true,
		},

		// ---------- 核心概念 ----------
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "全局与领域",
			Order:         10,
			Title:         "系统总览：组件、数据流与部署拓扑",
			Summary:       "从全局视角说明运行组件、数据流、部署拓扑与关键边界。",
			Roles:         []Role{RoleOps, RoleDev, RoleSecOps},
			Scene:         "第一次接触项目、或需要判断某项能力由哪个组件负责时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/system-overview.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "全局与领域",
			Order:         20,
			Title:         "领域模型：实体、关系与生命周期",
			Summary:       "说明多租户下的核心实体、实体关系、生命周期与存储归属。",
			Roles:         []Role{RoleDev, RoleSecOps},
			Scene:         "需要理解数据如何组织、某个字段属于哪个实体、写入后如何流转时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/domain-model.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "全局与领域",
			Order:         30,
			Title:         "术语表",
			Summary:       "统一项目术语、英文名、代码位置与常见误解。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev, RoleAdmin},
			Scene:         "阅读文档或排查问题时遇到不熟悉的术语时查阅。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/glossary.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "采集与检测",
			Order:         40,
			Title:         "采集架构：wire/XDP、快照与上报",
			Summary:       "说明采集侧的 wire/XDP 抓包、快照生成与上报链路。",
			Roles:         []Role{RoleOps, RoleDev},
			Scene:         "需要理解采集链路构成、或在采集异常时排查故障时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/adapter/capture",
			Output:        "generated/explanation/capture-architecture.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "采集与检测",
			Order:         50,
			Title:         "网络指纹与 TCP 检测原理",
			Summary:       "解释网络指纹的计算方式与 TCP 流检测原理。",
			Roles:         []Role{RoleSecOps, RoleDev},
			Scene:         "需要理解检测依据、并据此校准规则阈值时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/domain/network/detectors",
			Output:        "generated/explanation/network-detection.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "采集与检测",
			Order:         65,
			Title:         "明文 HTTP/2 采集与建模",
			Summary:       "说明明文 h2c 的采集来源、帧与 HPACK 解析、丢弃策略、落库模型与对外入口。",
			Roles:         []Role{RoleDev, RoleSecOps},
			Scene:         "需要理解 h2 明文入口、或排查 h2 行缺失与解析降级时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/http2-plaintext-pipeline.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "运行时与数据",
			Order:         70,
			Title:         "流水线与调度",
			Summary:       "说明流水线的阶段划分与调度协作方式。",
			Roles:         []Role{RoleDev},
			Scene:         "需要理解流水线的阶段调度与协作方式时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/pkg/pipeline",
			Output:        "generated/explanation/pipeline.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "运行时与数据",
			Order:         80,
			Title:         "异步任务与队列",
			Summary:       "说明基于队列的异步任务调度与执行模型。",
			Roles:         []Role{RoleOps, RoleDev},
			Scene:         "遇到异步任务不执行或队列堆积、需要排查时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/adapter/worker",
			Output:        "generated/explanation/async-worker.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "运行时与数据",
			Order:         90,
			Title:         "数据源插件体系与 sqlite vtab",
			Summary:       "说明数据源插件体系与 sqlite 虚拟表机制的配合方式。",
			Roles:         []Role{RoleDev},
			Scene:         "需要理解数据源插件体系内部机制时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab",
			Output:        "generated/explanation/datasource-plugin.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         100,
			Title:         "AI Agent 功能架构详解",
			Summary:       "用白话讲解 AI 助手的数据结构、数据流转、流程图与抽象设计关系，面向初级研发。",
			Roles:         []Role{RoleDev},
			Scene:         "初次接触 AI 助手功能，或需要系统理解其数据结构与数据流转时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/agent-architecture.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         110,
			Title:         "AI 助手自定义 SSE 事件协议",
			Summary:       "定义 AI 助手的领域事件信封、内容块、事件目录、历史回放与断线续播契约。",
			Roles:         []Role{RoleDev},
			Scene:         "需要对接或修改 AI 助手流式接口、内容块渲染时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/ai-assistant-sse-schema.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         120,
			Title:         "LLM Agent + RAG 设计",
			Summary:       "说明 LLM Agent 编排与 RAG 检索的整体设计。",
			Roles:         []Role{RoleDev},
			Scene:         "需要理解智能问答与检索的整体设计时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/domain/ai",
			Output:        "generated/explanation/agent-rag-design.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         130,
			Title:         "Agent 工具契约",
			Summary:       "约定 Agent 可调用工具的入参、出参与错误契约。",
			Roles:         []Role{RoleDev},
			Scene:         "需要扩展或调用 Agent 工具时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/domain/ai/tools",
			Output:        "generated/explanation/agent-tools.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         140,
			Title:         "管理端分层与视图 In/Out 解耦",
			Summary:       "说明管理端分层结构以及视图层 In/Out 解耦约束。",
			Roles:         []Role{RoleDev},
			Scene:         "新增后端接口、需要遵循管理端分层约束时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/adapter/http",
			Output:        "generated/explanation/manager-layering.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         150,
			Title:         "依赖注入与生命周期",
			Summary:       "说明 samber/do 依赖注入三层模式与资源生命周期管理。",
			Roles:         []Role{RoleDev},
			Scene:         "需要理解资源装配与生命周期管理时阅读。",
			Owner:         "@olinex",
			Source:        SourceComment,
			AiIngest:      IngestGenerated,
			Package:       "zhongkuisec.com/zhongkui/internal/app/provider",
			Output:        "generated/explanation/dependency-injection.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         160,
			Title:         "前端设计体系分层",
			Summary:       "说明前端样式体系的分层与设计令牌组织方式。",
			Roles:         []Role{RoleDev},
			Scene:         "进行前端样式与组件开发时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/frontend-design-system.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         170,
			Title:         "前端功能开关与不可用态",
			Summary:       "说明前端功能开关的接入方式与不可用态呈现约定。",
			Roles:         []Role{RoleAdmin, RoleDev},
			Scene:         "接入前端功能开关、并理解能力不可用时的呈现约定时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/frontend-feature-flags.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "采集与检测",
			Order:         60,
			Title:         "XDP/BPF 设计说明",
			Summary:       "说明内核侧 XDP/BPF 程序的设计与数据交互方式。",
			Roles:         []Role{RoleDev},
			Scene:         "需要理解内核侧 XDP/BPF 程序的设计与交互时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/kernel/xdp_bpf_design.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         180,
			Title:         "文档体系架构与执行规划",
			Summary:       "说明文档大纲、生成与策展的来源隔离、事实投影、AI 上下文分层与开源治理。",
			Roles:         []Role{RoleDev},
			Scene:         "需要新增或调整文档、维护文档生成流水线、或为 AI 接入新的业务能力文档时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/documentation-architecture.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "后端架构",
			Order:         183,
			Title:         "后端分层架构与工程约定",
			Summary:       "说明六层分层、允许依赖矩阵、依赖注入生命周期、错误与注释约定、代码生成与门禁，以及新增包与新增接口的判定流程。",
			Roles:         []Role{RoleDev},
			Scene:         "新增包、调整依赖方向、排查分层违规或接手后端代码时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/backend-architecture.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "后端架构",
			Order:         184,
			Title:         "请求生命周期与访问控制",
			Summary:       "按装配、中间件、租户、认证、RBAC、视图校验、搜索基座、响应封套与 SSE 分流逐段拆解管理端请求。",
			Roles:         []Role{RoleDev, RoleAdmin},
			Scene:         "新增接口、排查 401/403/400、理解租户与权限边界时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/request-access-control.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "后端架构",
			Order:         185,
			Title:         "字段加密与密钥管理",
			Summary:       "说明字段级加密的密钥层级、序列化器绑定、字段密钥派生、S3 对象加密、KMS 接入与轮换风险。",
			Roles:         []Role{RoleDev, RoleOps},
			Scene:         "新增加密字段、接入 KMS、排查密文读取失败或评估密钥轮换时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/field-encryption-and-kms.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "运行时与数据",
			Order:         91,
			Title:         "异步任务、ETL 与配置热同步",
			Summary:       "说明任务注册与消费、ETL 流水线内核、批处理失败语义、调度器以及 HotSync 配置热同步的收敛机制。",
			Roles:         []Role{RoleDev, RoleOps},
			Scene:         "新增异步任务、排查队列堆积、调整批处理或理解配置热更新时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/jobs-etl-and-hotsync.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "运行时与数据",
			Order:         92,
			Title:         "流量数据模型与查询体系",
			Summary:       "说明流量与接口数据的存储分工、分区与索引、写入与查询链路、搜索基座约束与保留清理策略。",
			Roles:         []Role{RoleDev, RoleSecOps},
			Scene:         "新增流量查询、排查慢查询或理解 raw/core 数据分工时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/traffic-data-and-query.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "运行时与数据",
			Order:         93,
			Title:         "数据源插件与查询执行",
			Summary:       "说明数据源抽象与插件注册、连接测试、查询限制、SQLite 虚拟表机制与 Rego 查询调用链。",
			Roles:         []Role{RoleDev, RoleSecOps},
			Scene:         "接入外部数据源、扩展插件或在 Rego 中查询第三方数据时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/datasource-system.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         181,
			Title:         "可观测性与审计",
			Summary:       "说明日志、指标、追踪三类信号的产生与去向，健康检查语义、审计事件与反馈回路的可观测性缺口。",
			Roles:         []Role{RoleOps, RoleDev},
			Scene:         "接入监控、排查运行异常或补齐审计留痕时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/observability-and-audit.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "工程与治理",
			Order:         182,
			Title:         "构建、发布与质量门禁",
			Summary:       "划清 Makefile、检查脚本、发布脚本与镜像构建的职责边界，说明 CI 阶段、版本流转、迁移与门禁失败排查。",
			Roles:         []Role{RoleOps, RoleDev},
			Scene:         "调整构建脚本、排查 CI 失败、发版或构建镜像时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/build-release-and-quality.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "采集与检测",
			Order:         41,
			Title:         "采集链路：从抓包到上报",
			Summary:       "说明采集端配置下发、抓包、TLS 解密、快照落盘、分片上传与 gRPC 上报的端到端链路与失败语义。",
			Roles:         []Role{RoleOps, RoleDev},
			Scene:         "部署采集端、排查采集无数据或理解采集与导入链路时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/capture-pipeline.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "采集与检测",
			Order:         66,
			Title:         "AF_XDP 数据通路与内存模型",
			Summary:       "聚焦 AF_XDP 的 UMEM、四个 ring、descriptor 生命周期、批量收发、背压与资源回收等运行时细节。",
			Roles:         []Role{RoleDev},
			Scene:         "修改抓包数据通路、排查 ring 溢出或评估零拷贝行为时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/kernel/af-xdp-datapath.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "标签与告警",
			Order:         190,
			Title:         "标签引擎与事件生命周期",
			Summary:       "说明 Rego 规则模型、四层校验、标签打标、窗口聚合、事件判定、抑制与告警流转的完整生命周期。",
			Roles:         []Role{RoleSecOps, RoleDev},
			Scene:         "编写或调试标签规则、排查事件不触发或理解告警产生过程时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/tag-engine-and-events.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "标签与告警",
			Order:         191,
			Title:         "通知投递体系",
			Summary:       "说明渠道、模板、目标与通知组的关系，投递任务的重试与幂等、发送结果记录与常见失败原因。",
			Roles:         []Role{RoleOps, RoleSecOps},
			Scene:         "配置告警渠道、排查通知未送达或扩展通知类型时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/notification-delivery.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         131,
			Title:         "AI 运行时：回合、事件与交互",
			Summary:       "说明 TurnLoop 回合生命周期、事件投影、审批与问卷状态机、挂起续跑、超时重试、压缩与记忆注入。",
			Roles:         []Role{RoleDev},
			Scene:         "修改 AI 回合编排、排查挂起续跑或理解事件投影时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/ai-runtime-turns.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         132,
			Title:         "AI 工具、技能与 MCP",
			Summary:       "说明内置与客户端工具、审批边界、内置与自定义技能、能力地图白名单以及 MCP 服务器接入与降级。",
			Roles:         []Role{RoleDev},
			Scene:         "新增工具或技能、接入 MCP、调整审批与能力白名单时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/ai-tools-skills-mcp.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "AI 能力",
			Order:         133,
			Title:         "知识库与 RAG 实现",
			Summary:       "完整说明知识库数据模型、写入链路、切片、双路召回、融合重排、整篇展开、引用溯源与 dry-run 评估。",
			Roles:         []Role{RoleDev, RoleSecOps},
			Scene:         "维护知识库、调优检索质量或排查引用与召回问题时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/ai-knowledge-rag.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryExplanation,
			Section:       SectionConcepts,
			Group:         "前端",
			Order:         192,
			Title:         "前端应用架构",
			Summary:       "说明前端目录分层、文件系统路由与守卫、布局、API 与类型契约、Pinia store、i18n、SSE 与构建门禁。",
			Roles:         []Role{RoleDev},
			Scene:         "新增页面、接入接口、调整路由或排查前端启动链路时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/explanation/frontend-architecture.md",
			NarrativeOnly: true,
		},

		// ---------- 操作指南 ----------
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "使用与运营",
			Order:         10,
			Title:         "故障排查：启动、采集、标签、通知与检索",
			Summary:       "按症状定位跨组件故障，并给出验证与恢复步骤；基础操作先按教程对应章节验证。",
			Roles:         []Role{RoleOps, RoleSecOps, RoleDev},
			Scene:         "服务无法启动、采集无数据、标签不触发、通知未送达或检索异常时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/troubleshooting.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "开发与扩展",
			Order:         30,
			Title:         "如何接入新的数据源插件",
			Summary:       "实现数据源接口并注册一个新的数据源插件；面向研发与开源贡献者。",
			Roles:         []Role{RoleDev},
			Scene:         "需要为平台新增一种数据源类型时阅读；普通使用者配置已有数据源请先读教程第 7 章。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/add-datasource-plugin.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "开发与扩展",
			Order:         40,
			Title:         "如何新增通知渠道与模板",
			Summary:       "扩展通知渠道类型并维护对应的多语言模板；面向研发与开源贡献者。",
			Roles:         []Role{RoleDev},
			Scene:         "需要为告警扩展新的触达渠道及其多语言模板时阅读；普通使用者配置渠道请先读教程第 6 章。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/add-notify-channel.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "开发与扩展",
			Order:         50,
			Title:         "如何编写一次数据库迁移",
			Summary:       "新增一次向前/向后兼容的数据库迁移脚本；面向研发与开源贡献者。",
			Roles:         []Role{RoleDev},
			Scene:         "需要新增或调整一次数据库迁移脚本时阅读；普通运营无需阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/write-migration.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "开发与扩展",
			Order:         60,
			Title:         "如何新增枚举类并生成绑定",
			Summary:       "在枚举注册表中新增枚举类并生成前后端绑定；面向研发与开源贡献者。",
			Roles:         []Role{RoleDev},
			Scene:         "需要在枚举注册表中扩展取值并生成前后端绑定时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/add-enum-class.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "开发与扩展",
			Order:         70,
			Title:         "如何新增一个管理端页面",
			Summary:       "说明新增管理端页面时的路由、视图与 API 接入步骤；面向研发与开源贡献者。",
			Roles:         []Role{RoleDev},
			Scene:         "需要新增一个管理端功能页面时阅读。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/frontend-add-page.md",
			NarrativeOnly: true,
		},
		{
			Category:      CategoryHowTo,
			Section:       SectionGuides,
			Group:         "使用与运营",
			Order:         20,
			Title:         "如何接入 KMS 获取主密钥",
			Summary:       "用通用外部命令从 KMS 获取主密钥，替换配置文件中的明文父密钥，并完成验证与回滚。",
			Roles:         []Role{RoleOps},
			Scene:         "生产环境启动时出现父密钥警告、需要把主密钥来源从配置文件切换到 KMS 时阅读；面向运维。",
			Owner:         "@olinex",
			Source:        SourceCurated,
			AiIngest:      IngestCurated,
			Output:        "curated/how-to/configure-kms.md",
			NarrativeOnly: true,
		},
	}
}

// Generated 返回所有由代码声明派生的条目（SourceComment）。
func Generated() []Entry {
	entries := Registry()
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.Source == SourceComment {
			out = append(out, e)
		}
	}
	return out
}

// Curated 返回所有策展条目（SourceCurated）。
func Curated() []Entry {
	entries := Registry()
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if e.Source == SourceCurated {
			out = append(out, e)
		}
	}
	return out
}
