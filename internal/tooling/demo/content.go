package demo

import (
	"time"

	"zhongkuisec.com/zhongkui/internal/models"
)

// 本文件集中存放演示数据的静态素材：用户画像、主机与端点目录、User-Agent、
// TCP 指纹签名、Rego 规则正文、标签样例输入、事件规则条件、知识库文档、AI 会话与
// 记忆、技能与周期计划等。plan.go 只负责按规模取样与拼装，便于单独审阅素材真实性。

// demoUserProfile 描述一位演示用户的画像。
type demoUserProfile struct {
	// Username 登录用户名：全小写 ASCII 字母，满足用户注册校验的 alphaunicode 约束。
	Username string
	// NickName 中文昵称：真实姓名加职责，仅含 Unicode 字母（校验要求不少于 6 个字符且不含符号）。
	NickName string
	// Domain 邮箱域名后缀（com / net / org），邮箱域名恒为 example.<Domain>。
	Domain string
}

// demoUserProfiles 演示用户画像池，按顺序取前 N 个；第 1 位作为租户管理员。
var demoUserProfiles = []demoUserProfile{
	{Username: "linwei", NickName: "林伟安全运营", Domain: "com"},
	{Username: "zhaomin", NickName: "赵敏威胁情报", Domain: "net"},
	{Username: "wangqiang", NickName: "王强安全运营", Domain: "org"},
	{Username: "chenjing", NickName: "陈静漏洞管理", Domain: "com"},
	{Username: "liuyang", NickName: "刘洋威胁情报", Domain: "net"},
	{Username: "sunhao", NickName: "孙浩应急响应", Domain: "org"},
	{Username: "zhouxin", NickName: "周欣合规审计", Domain: "com"},
	{Username: "wujunhao", NickName: "吴俊安全运营", Domain: "net"},
	{Username: "xulimei", NickName: "徐丽威胁情报", Domain: "org"},
	{Username: "hepeng", NickName: "何鹏应急响应", Domain: "com"},
	{Username: "guoyan", NickName: "郭燕合规审计", Domain: "net"},
	{Username: "maochen", NickName: "毛晨安全运营", Domain: "org"},
}

// demoGroupProfile 描述一个自建用户组及其关联的自定义角色。
type demoGroupProfile struct {
	// Name 用户组名称。
	Name string
	// Description 用户组描述。
	Description string
	// RoleName 组内关联的自定义角色名。
	RoleName string
	// RoleDescription 自定义角色描述。
	RoleDescription string
	// CloneFrom 克隆权限来源的内置共享角色名。
	CloneFrom string
}

// demoGroupProfiles 演示自建用户组池，按顺序取前 N 个（2~3 个）。
var demoGroupProfiles = []demoGroupProfile{
	{
		Name:            "安全运营组",
		Description:     "负责日常安全告警研判、事件分级与值班处置",
		RoleName:        "安全运营角色",
		RoleDescription: "继承租户运维权限，覆盖流量检索、通知与数据源维护",
		CloneFrom:       "tenant-ops",
	},
	{
		Name:            "威胁情报组",
		Description:     "负责情报源维护、IOC 比对与攻击溯源分析",
		RoleName:        "威胁情报角色",
		RoleDescription: "继承租户运营权限，覆盖标签规则、告警规则与 AI 会话",
		CloneFrom:       "tenant-operation",
	},
	{
		Name:            "应急响应组",
		Description:     "负责重大安全事件的应急响应、处置与复盘",
		RoleName:        "应急响应角色",
		RoleDescription: "继承租户报告读者权限，覆盖报告、流量与系统知识库只读",
		CloneFrom:       "tenant-report-reader",
	},
}

// demoSharedGroupNames 共享内置用户组名，成员关系按租户绑定，用于覆盖校验。
var demoSharedGroupNames = []string{
	"tenant-admin",
	"tenant-ops",
	"tenant-operation",
	"tenant-report-reader",
	"traffic-collector",
}

// demoAccessKeyDescriptions 访问密钥描述池，按顺序取用。
// 描述均为中文且不少于 6 个字符，覆盖 web 与 reporter 两类领域。
var demoAccessKeyDescriptions = []string{
	"Web 控制台自动化调用密钥",
	"采集器上报专用密钥",
	"演示用已禁用密钥（保留凭据样例）",
	"已过期密钥（用于验证过期拒绝）",
	"报表导出服务调用密钥",
	"应急值班临时调用密钥",
}

// demoCapturerProfile 描述一个采集器样例。
type demoCapturerProfile struct {
	// Name 采集器名称。
	Name string
	// Version 采集器版本。
	Version string
	// Device 抓包网卡名。
	Device string
	// BPF 抓包过滤表达式。
	BPF string
	// Timeout 抓包读取超时。
	Timeout time.Duration
}

// demoCapturerProfiles 采集器样例池，按顺序取前 N 个（2~4 个）。
var demoCapturerProfiles = []demoCapturerProfile{
	{Name: "dmz-sensor-01", Version: "v1.8.3", Device: "eth0", BPF: "tcp port 80 or tcp port 443", Timeout: 5 * time.Second},
	{Name: "office-gw-02", Version: "v1.8.3", Device: "ens192", BPF: "tcp and (port 8080 or port 8443)", Timeout: 10 * time.Second},
	{Name: "cloud-edge-03", Version: "v1.9.0", Device: "eno1", BPF: "tcp port 443", Timeout: 15 * time.Second},
	{Name: "branch-tap-04", Version: "v1.7.12", Device: "eth1", BPF: "tcp and not port 22", Timeout: 20 * time.Second},
}

// demoChannelProfile 描述一个通知渠道样例。
type demoChannelProfile struct {
	// Name 渠道名称。
	Name string
	// Type 渠道类型（email / webhook）。
	Type string
	// Config 渠道配置 JSON 文本。
	Config string
	// Description 渠道描述。
	Description string
	// Enabled 是否启用。
	Enabled bool
}

// demoChannelProfiles 通知渠道样例：一个 SMTP 渠道与一个 Webhook 渠道。
var demoChannelProfiles = []demoChannelProfile{
	{
		Name:        "安全告警邮件渠道",
		Type:        "email",
		Config:      `{"host":"smtp.example.com","port":587,"username":"alert@example.com","password":"demo-smtp-secret","from":"alert@example.com"}`,
		Description: "演示用 SMTP 渠道，向安全值班邮箱发送告警邮件",
		Enabled:     true,
	},
	{
		Name:        "安全告警Webhook渠道",
		Type:        "webhook",
		Config:      "{}",
		Description: "演示用 Webhook 渠道，向企业内部协作平台推送告警消息",
		Enabled:     true,
	},
}

// demoTargetProfile 描述一个通知目标样例。
type demoTargetProfile struct {
	// Name 目标名称。
	Name string
	// ChannelName 所属渠道名称，引用 demoChannelProfiles。
	ChannelName string
	// Type 渠道类型快照。
	Type string
	// Config 目标配置 JSON 文本。
	Config string
	// Language 目标语言。
	Language string
	// Description 目标描述。
	Description string
	// Enabled 是否启用。
	Enabled bool
}

// demoTargetProfiles 通知目标样例池，按顺序取前 N 个（3~5 个）。
var demoTargetProfiles = []demoTargetProfile{
	{
		Name:        "安全运营值班邮箱",
		ChannelName: "安全告警邮件渠道",
		Type:        "email",
		Config:      `{"to":"soc@example.com"}`,
		Language:    "zh-Hans",
		Description: "安全运营组 7x24 值班收件箱",
		Enabled:     true,
	},
	{
		Name:        "值班经理邮箱",
		ChannelName: "安全告警邮件渠道",
		Type:        "email",
		Config:      `{"to":"oncall@example.com"}`,
		Language:    "zh-Hans",
		Description: "重大事件升级后的值班经理收件箱",
		Enabled:     true,
	},
	{
		Name:        "合规审计邮箱",
		ChannelName: "安全告警邮件渠道",
		Type:        "email",
		Config:      `{"to":"compliance@example.com"}`,
		Language:    "en",
		Description: "合规审计留档收件箱，接收高风险事件副本",
		Enabled:     true,
	},
	{
		Name:        "SOC 平台Webhook",
		ChannelName: "安全告警Webhook渠道",
		Type:        "webhook",
		Config:      `{"url":"https://hooks.example.com/soc/alert"}`,
		Language:    "zh-Hans",
		Description: "推送到 SOC 平台告警看板的 Webhook",
		Enabled:     true,
	},
	{
		Name:        "应急响应Webhook",
		ChannelName: "安全告警Webhook渠道",
		Type:        "webhook",
		Config:      `{"url":"https://hooks.example.com/ir/incident","headers":{"X-Demo-Token":"demo-webhook-token"}}`,
		Language:    "zh-Hans",
		Description: "推送到应急响应群的 Webhook，携带演示令牌",
		Enabled:     true,
	},
}

// demoNotificationGroupProfile 描述一个通知目标组样例。
type demoNotificationGroupProfile struct {
	// Name 组名称。
	Name string
	// Description 组描述。
	Description string
	// IsDefault 是否为租户默认组。
	IsDefault bool
	// TargetNames 组内目标名称列表。
	TargetNames []string
}

// demoNotificationGroupProfiles 通知目标组样例：恰好一个默认组。
var demoNotificationGroupProfiles = []demoNotificationGroupProfile{
	{
		Name:        "默认通知组",
		Description: "默认告警投递组，覆盖值班邮箱与 SOC 平台",
		IsDefault:   true,
		TargetNames: []string{"安全运营值班邮箱", "SOC 平台Webhook"},
	},
	{
		Name:        "应急响应通知组",
		Description: "重大事件升级组，覆盖值班经理、应急群与合规审计",
		IsDefault:   false,
		TargetNames: []string{"值班经理邮箱", "应急响应Webhook", "合规审计邮箱"},
	},
}

// demoDatasourceProfile 描述一个第三方数据源样例。
type demoDatasourceProfile struct {
	// Name 数据源名称，须为合法 SQL 标识符（vtable 裸名）。
	Name string
	// Type 数据源类型（redis / mysql）。
	Type string
	// Config 连接配置 JSON 文本，字段与数据源表单结构一致。
	Config string
	// Description 数据源描述，注明演示数据默认未启用。
	Description string
}

// demoDatasourceProfiles 数据源样例池，按顺序取前 N 个（4~6 个）。
var demoDatasourceProfiles = []demoDatasourceProfile{
	{
		Name:        "demo_threat_intel",
		Type:        "redis",
		Config:      `{"addr":"redis.internal.example.com","port":6379,"password":"demo-redis-secret","db":0,"struct":"hash"}`,
		Description: "演示数据，默认未启用：威胁情报 IOC 缓存（Redis Hash）",
	},
	{
		Name:        "demo_asset_inventory",
		Type:        "mysql",
		Config:      `{"addr":"mysql.internal.example.com","port":3306,"user":"demo_reader","password":"demo-mysql-secret","dbName":"asset","table":"hosts","schema":[{"name":"host_id","type":"integer"},{"name":"hostname","type":"string"},{"name":"owner","type":"string"}]}`,
		Description: "演示数据，默认未启用：主机资产清单（MySQL 单表）",
	},
	{
		Name:        "demo_session_cache",
		Type:        "redis",
		Config:      `{"addr":"redis-session.internal.example.com","port":6379,"password":"demo-redis-secret","db":1,"struct":"string"}`,
		Description: "演示数据，默认未启用：会话票据缓存（Redis String）",
	},
	{
		Name:        "demo_account_db",
		Type:        "mysql",
		Config:      `{"addr":"mysql-account.internal.example.com","port":3306,"user":"demo_reader","password":"demo-mysql-secret","dbName":"account","table":"accounts","schema":[{"name":"account_id","type":"integer"},{"name":"login_name","type":"string"},{"name":"status","type":"string"}]}`,
		Description: "演示数据，默认未启用：业务账号表（MySQL 单表）",
	},
	{
		Name:        "demo_blacklist",
		Type:        "redis",
		Config:      `{"addr":"redis-intel.internal.example.com","port":6379,"password":"demo-redis-secret","db":2,"struct":"set"}`,
		Description: "演示数据，默认未启用：恶意地址黑名单（Redis Set）",
	},
	{
		Name:        "demo_ticket_db",
		Type:        "mysql",
		Config:      `{"addr":"mysql-ops.internal.example.com","port":3306,"user":"demo_reader","password":"demo-mysql-secret","dbName":"ops","table":"tickets","schema":[{"name":"ticket_id","type":"integer"},{"name":"title","type":"string"},{"name":"severity","type":"string"}]}`,
		Description: "演示数据，默认未启用：安全工单表（MySQL 单表）",
	},
}

// demoTagRuleProfile 描述一条标签识别规则。
type demoTagRuleProfile struct {
	// Name 规则名称。
	Name string
	// Description 规则描述。
	Description string
	// Rego 规则正文，遵循 package zki + tags contains 契约。
	Rego string
	// Tags 规则可能产出的标签名，供事件规则与流量标签引用校验。
	Tags []string
}

// demoTagRuleProfiles 标签识别规则池，按顺序取前 N 条（4~6 条）。
// 规则只引用 HttpTransport 的 JSON 字段（method/path/scheme/rspStatusCode/reqHdrUserAgent 等），
// 标签值均为字符串字面量，不使用 crypto.reveal 与动态字段名。
var demoTagRuleProfiles = []demoTagRuleProfile{
	{
		Name:        "扫描器探测",
		Description: "依据 User-Agent 识别 sqlmap、nikto 等自动化扫描与漏洞探测工具",
		Tags:        []string{"扫描器探测"},
		Rego: `package zki

# 识别常见扫描器与自动化探测工具的 User-Agent。
tags contains "扫描器探测" if {
	regex.match("(?i)(sqlmap|nikto|nmap|gobuster|dirsearch|masscan|acunetix|nessus)", input.reqHdrUserAgent)
}
`,
	},
	{
		Name:        "敏感路径访问",
		Description: "访问管理后台、版本库、环境变量文件与运维端点等敏感路径",
		Tags:        []string{"敏感路径访问"},
		Rego: `package zki

# 命中管理后台、版本库与运维端点等高风险路径。
tags contains "敏感路径访问" if {
	regex.match("(?i)^/(admin|manage|console|actuator|server-status|[.]git|[.]env|wp-login|phpmyadmin)", input.path)
}
`,
	},
	{
		Name:        "大文件外传",
		Description: "POST 方式访问导出、下载、备份类接口，存在数据外传风险",
		Tags:        []string{"大文件外传"},
		Rego: `package zki

# 通过导出或备份接口以 POST 方式批量取数。
tags contains "大文件外传" if {
	input.method == "POST"
	regex.match("(?i)/(export|download|backup|dump)", input.path)
}
`,
	},
	{
		Name:        "弱加密传输",
		Description: "以明文 HTTP 提交表单或凭据，缺少传输层加密保护",
		Tags:        []string{"弱加密传输"},
		Rego: `package zki

# 明文协议下提交请求体，凭据与业务数据可被链路嗅探。
tags contains "弱加密传输" if {
	input.scheme == "http"
	input.method == "POST"
}
`,
	},
	{
		Name:        "异常请求方法",
		Description: "使用 TRACE、CONNECT、PUT、DELETE 等非只读或不常见方法访问业务接口",
		Tags:        []string{"异常请求方法"},
		Rego: `package zki

# 非常规或高权限方法访问业务接口。
tags contains "异常请求方法" if {
	some method in ["TRACE", "CONNECT", "PUT", "DELETE"]
	input.method == method
}
`,
	},
	{
		Name:        "服务端错误暴露",
		Description: "业务接口返回 5xx 状态码，可能暴露内部实现或触发信息泄露",
		Tags:        []string{"服务端错误暴露"},
		Rego: `package zki

# 业务接口 5xx 响应，提示内部故障或实现细节外泄。
tags contains "服务端错误暴露" if {
	input.rspStatusCode >= 500
	regex.match("(?i)^/api/", input.path)
}
`,
	},
}

// demoTagSampleInput 标签样例输入文档的关键字段，键名与 HttpTransport 的 json tag 一致。
type demoTagSampleInput struct {
	// Host 请求主机名。
	Host string
	// Path 请求路径。
	Path string
	// Method 请求方法。
	Method string
	// Scheme 协议方案。
	Scheme string
	// Status 响应状态码。
	Status int
	// UserAgent 请求 User-Agent。
	UserAgent string
	// ReqBodyLen 请求体长度。
	ReqBodyLen int64
	// RspBodyLen 响应体长度。
	RspBodyLen int64
	// FileExt 路径文件扩展名。
	FileExt string
	// HTTPVersion HTTP 协议版本。
	HTTPVersion string
	// DurationMs 事务耗时（毫秒）。
	DurationMs float64
	// ClientIP 客户端地址。
	ClientIP string
}

// demoTagSampleProfile 描述一条标签规则验证样例。
type demoTagSampleProfile struct {
	// Name 样例名称，同一租户同一模型内唯一。
	Name string
	// Description 样例说明。
	Description string
	// Input 样例输入文档的关键字段。
	Input demoTagSampleInput
}

// demoTagSampleProfiles 标签样例池，按顺序取前 N 个（5~10 个）。
var demoTagSampleProfiles = []demoTagSampleProfile{
	{
		Name:        "扫描器探测样例",
		Description: "sqlmap 扫描器访问业务接口的真实请求字段",
		Input: demoTagSampleInput{
			Host: "api.example.com", Path: "/api/v1/orders", Method: "GET", Scheme: "https", Status: 403,
			UserAgent: "sqlmap/1.8.7#stable (https://sqlmap.org)", HTTPVersion: "HTTP/1.1", DurationMs: 42.5, ClientIP: "10.20.30.41",
		},
	},
	{
		Name:        "敏感路径访问样例",
		Description: "访问版本库配置文件的高风险路径请求",
		Input: demoTagSampleInput{
			Host: "portal.example.net", Path: "/.git/config", Method: "GET", Scheme: "https", Status: 404,
			UserAgent: "curl/8.5.0", HTTPVersion: "HTTP/1.1", DurationMs: 18.2, ClientIP: "172.18.4.77",
		},
	},
	{
		Name:        "大文件外传样例",
		Description: "POST 调用导出接口批量取数的请求字段",
		Input: demoTagSampleInput{
			Host: "oa.example.net", Path: "/api/v1/export/orders", Method: "POST", Scheme: "https", Status: 200,
			UserAgent:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
			HTTPVersion: "HTTP/2", DurationMs: 1860.4, ClientIP: "192.168.36.19",
		},
	},
	{
		Name:        "弱加密传输样例",
		Description: "明文 HTTP 提交登录表单的请求字段",
		Input: demoTagSampleInput{
			Host: "sso.example.com", Path: "/login", Method: "POST", Scheme: "http", Status: 200,
			UserAgent:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15",
			HTTPVersion: "HTTP/1.1", DurationMs: 236.7, ClientIP: "10.8.12.5",
		},
	},
	{
		Name:        "异常请求方法样例",
		Description: "使用 PUT 方法修改用户资料的高权限请求",
		Input: demoTagSampleInput{
			Host: "api.example.com", Path: "/api/v1/users/1001", Method: "PUT", Scheme: "https", Status: 200,
			UserAgent:   "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0",
			HTTPVersion: "HTTP/2", DurationMs: 312.9, ClientIP: "10.20.31.88",
		},
	},
	{
		Name:        "服务端错误暴露样例",
		Description: "业务接口返回 500 的响应字段",
		Input: demoTagSampleInput{
			Host: "api.example.com", Path: "/api/v1/orders/settle", Method: "POST", Scheme: "https", Status: 500,
			UserAgent:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
			HTTPVersion: "HTTP/2", DurationMs: 5230.6, ClientIP: "172.20.9.14",
		},
	},
	{
		Name:        "正常 API 调用样例",
		Description: "业务系统正常查询资产列表的请求字段",
		Input: demoTagSampleInput{
			Host: "api.example.com", Path: "/api/v1/assets", Method: "GET", Scheme: "https", Status: 200,
			UserAgent:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
			HTTPVersion: "HTTP/2", DurationMs: 96.3, ClientIP: "10.20.30.12",
		},
	},
	{
		Name:        "静态资源缓存样例",
		Description: "CDN 命中缓存的静态脚本请求字段",
		Input: demoTagSampleInput{
			Host: "cdn.example.org", Path: "/static/js/app.4f9c2b.js", Method: "GET", Scheme: "https", Status: 200,
			UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15",
			FileExt:   "js", HTTPVersion: "HTTP/2", DurationMs: 12.4, ClientIP: "192.168.7.66",
		},
	},
	{
		Name:        "登录失败样例",
		Description: "账号口令错误导致 401 的登录请求字段",
		Input: demoTagSampleInput{
			Host: "sso.example.com", Path: "/api/v1/login", Method: "POST", Scheme: "https", Status: 401,
			UserAgent:   "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0",
			HTTPVersion: "HTTP/1.1", DurationMs: 188.1, ClientIP: "10.8.12.31",
		},
	},
	{
		Name:        "IPv6 访问样例",
		Description: "通过 IPv6 访问管理接口的请求字段",
		Input: demoTagSampleInput{
			Host: "api.example.com", Path: "/admin/config", Method: "GET", Scheme: "https", Status: 403,
			UserAgent: "curl/8.5.0", HTTPVersion: "HTTP/2", DurationMs: 64.8, ClientIP: "fd00:20:30::41",
		},
	},
}

// demoEventConditionProfile 描述事件规则中的一条条件。
type demoEventConditionProfile struct {
	// Name 条件名称。
	Name string
	// Expression 标签组合布尔表达式（AND / OR / NOT / 括号）。
	Expression string
	// Description 条件描述。
	Description string
	// Window 统计时间窗口。
	Window time.Duration
	// Threshold 触发阈值。
	Threshold int
}

// demoEventRuleProfile 描述一条标签事件规则：规则即主体，全部条件共用规则主体的判定口径。
type demoEventRuleProfile struct {
	// Name 规则名称。
	Name string
	// Description 规则描述。
	Description string
	// MatchAll 是否要求全部条件命中。
	MatchAll bool
	// SuppressWindow 规则级抑制窗口。
	SuppressWindow time.Duration
	// TargetGroupName 绑定的通知目标组名称。
	TargetGroupName string
	// Dimension 规则主体的标签维度。
	Dimension string
	// Item 规则主体的维度具体值，空串表示维度值不限。
	Item string
	// SubdivideClientID 是否按客户端标识细分事件实例。
	SubdivideClientID bool
	// SubdivideUserID 是否按用户标识细分事件实例。
	SubdivideUserID bool
	// Conditions 条件列表（1~2 条）。
	Conditions []demoEventConditionProfile
}

// demoEventRuleProfiles 事件规则样例池，按顺序取前 N 条（3~5 条）。
// 表达式只引用 demoTagRuleProfiles 中前若干条规则可能产出的标签名，
// 保证小规模数据集的标签集合也能覆盖。
// 同一租户内规则主体（维度、维度值、两个细分开关）互不相同，避免撞主体唯一索引。
var demoEventRuleProfiles = []demoEventRuleProfile{
	{
		Name:              "扫描器集中探测",
		Description:       "5 分钟内同一客户端指纹上出现大量扫描器探测标签",
		MatchAll:          false,
		SuppressWindow:    30 * time.Minute,
		TargetGroupName:   "默认通知组",
		Dimension:         "fpTcpClientSig",
		SubdivideClientID: true,
		Conditions: []demoEventConditionProfile{
			{
				Name:        "扫描器探测频次超限",
				Expression:  "扫描器探测",
				Description: "窗口内扫描器探测标签命中次数超过阈值",
				Window:      5 * time.Minute,
				Threshold:   10,
			},
		},
	},
	{
		Name:            "敏感路径批量探测",
		Description:     "10 分钟内敏感路径被批量访问，或同时命中扫描器探测",
		MatchAll:        false,
		SuppressWindow:  45 * time.Minute,
		TargetGroupName: "默认通知组",
		Dimension:       "fpTcpClientSig",
		SubdivideUserID: true,
		Conditions: []demoEventConditionProfile{
			{
				Name:        "敏感路径访问频次超限",
				Expression:  "敏感路径访问",
				Description: "窗口内敏感路径访问标签命中次数超过阈值",
				Window:      10 * time.Minute,
				Threshold:   20,
			},
			{
				Name:        "扫描器访问敏感路径",
				Expression:  "扫描器探测 AND 敏感路径访问",
				Description: "扫描器探测与敏感路径访问同时命中",
				Window:      5 * time.Minute,
				Threshold:   5,
			},
		},
	},
	{
		Name:            "数据外传风险",
		Description:     "15 分钟内出现大文件外传标签，需人工复核导出范围",
		MatchAll:        false,
		SuppressWindow:  1 * time.Hour,
		TargetGroupName: "应急响应通知组",
		Dimension:       "fpTcpClientSig",
		Conditions: []demoEventConditionProfile{
			{
				Name:        "导出接口批量取数",
				Expression:  "大文件外传",
				Description: "窗口内大文件外传标签命中次数超过阈值",
				Window:      15 * time.Minute,
				Threshold:   3,
			},
		},
	},
	{
		Name:              "明文凭据与扫描器",
		Description:       "10 分钟内明文协议提交凭据，且同源出现扫描器探测",
		MatchAll:          false,
		SuppressWindow:    30 * time.Minute,
		TargetGroupName:   "默认通知组",
		Dimension:         "fpTcpClientSig",
		SubdivideClientID: true,
		SubdivideUserID:   true,
		Conditions: []demoEventConditionProfile{
			{
				Name:        "弱加密传输频次超限",
				Expression:  "弱加密传输",
				Description: "窗口内明文协议提交请求体次数超过阈值",
				Window:      10 * time.Minute,
				Threshold:   8,
			},
			{
				Name:        "明文传输叠加扫描器",
				Expression:  "弱加密传输 AND 扫描器探测",
				Description: "明文传输与扫描器探测同时命中",
				Window:      10 * time.Minute,
				Threshold:   3,
			},
		},
	},
	{
		Name:            "综合高风险事件",
		Description:     "扫描器或敏感路径访问叠加数据外传，或业务接口持续 5xx",
		MatchAll:        false,
		SuppressWindow:  1 * time.Hour,
		TargetGroupName: "应急响应通知组",
		Dimension:       "api",
		Conditions: []demoEventConditionProfile{
			{
				Name:        "探测叠加外传",
				Expression:  "(扫描器探测 OR 敏感路径访问) AND 大文件外传",
				Description: "探测类标签与外传标签在同一窗口内同时命中",
				Window:      30 * time.Minute,
				Threshold:   2,
			},
			{
				Name:        "服务端错误集中",
				Expression:  "服务端错误暴露",
				Description: "业务接口 5xx 响应集中出现",
				Window:      10 * time.Minute,
				Threshold:   5,
			},
		},
	},
}

// demoSkillProfile 描述一个自定义技能。
type demoSkillProfile struct {
	// Name 技能名称，ASCII 短横线风格。
	Name string
	// Description 技能描述。
	Description string
	// Content 技能指令正文（Markdown）。
	Content string
	// PeriodicCapable 是否可周期执行。
	PeriodicCapable bool
}

// demoSkillProfiles 技能样例池，按顺序取前 N 个（2~4 个）。
var demoSkillProfiles = []demoSkillProfile{
	{
		Name:            "demo-traffic-triage",
		Description:     "按标签与指纹对 HTTP 流量做首轮研判，输出现象、影响与建议动作",
		PeriodicCapable: true,
		Content: `# 流量分诊技能

## 目标
对指定时间窗口内的 HTTP 流量做首轮研判，把海量记录收敛成少量可处置线索。

## 输入
- 租户名称与时间窗口（默认最近 24 小时）
- 可选的标签过滤条件（如「扫描器探测」「大文件外传」）

## 步骤
1. 按目标主机与状态码聚合请求量，找出异常峰值。
2. 按客户端指纹聚合标签命中，标记重复出现的来源。
3. 对每条高风险线索记录主机、路径、方法与命中标签。

## 输出
用中文输出三段：现象描述、影响判断、建议动作，并给出需要升级的事件清单。
`,
	},
	{
		Name:            "demo-threat-hunt",
		Description:     "基于 IOC 与行为特征在流量中主动搜索可疑活动",
		PeriodicCapable: true,
		Content: `# 威胁狩猎技能

## 目标
不等告警触发，主动在历史流量中寻找可疑活动痕迹。

## 假设清单
- 攻击者使用自动化工具扫描管理后台。
- 攻击者通过导出接口批量拉取业务数据。
- 内网主机以明文协议提交凭据。

## 步骤
1. 为每条假设构造标签组合表达式。
2. 在最近 72 小时的流量中检索命中的记录。
3. 对命中记录按来源地址与时间排序，识别成簇行为。

## 输出
输出假设、证据、结论三段，并对无法证实的假设注明观测盲区。
`,
	},
	{
		Name:            "demo-alert-summary",
		Description:     "把事件记录整理成可直接发送给值班群的安全摘要",
		PeriodicCapable: true,
		Content: `# 告警摘要技能

## 目标
把事件记录整理为值班群可直接阅读的中文摘要。

## 结构
1. 时间范围与租户。
2. 事件总数与状态分布（待处理、告警中、已抑制、已关闭）。
3. 高风险事件 Top 5，包含规则名、命中次数与来源指纹。
4. 通知投递情况：成功、失败、待发送数量。

## 要求
- 单条事件不超过两行。
- 失败通知必须给出原因摘要。
- 摘要末尾给出一条可执行的下一步建议。
`,
	},
	{
		Name:            "demo-compliance-check",
		Description:     "按等保检查清单核对流量与配置证据缺口",
		PeriodicCapable: false,
		Content: `# 等保合规自查技能

## 目标
按等保 2.0 三级要求核对平台安全审计与流量留存证据。

## 检查项
1. 流量采集是否覆盖核心业务域名，采集器状态是否在最近 5 分钟内上报。
2. 访问密钥是否区分 web 与 reporter 领域，是否存在过期未清理的凭据。
3. 高危事件是否配置通知渠道与目标组，是否存在投递失败的记录。
4. 标签规则是否覆盖扫描、敏感路径、外传与弱加密四类风险。

## 输出
按检查项逐条给出「符合 / 部分符合 / 不符合」，并列出补证材料清单。
`,
	},
}

// demoDocProfile 描述一篇知识库文档。
type demoDocProfile struct {
	// Title 文档标题，同一租户内唯一。
	Title string
	// Content 文档正文（中文 Markdown）。
	Content string
}

// demoKnowledgeDocs 知识库文档素材池，按顺序取前 N 篇（5~12 篇）。
var demoKnowledgeDocs = []demoDocProfile{
	{
		Title: "流量应急处置预案",
		Content: `# 流量应急处置预案

## 适用范围
本预案适用于平台监测到的 HTTP 流量异常，包括扫描器集中探测、敏感路径批量访问、大文件外传与弱加密传输等场景。值班人员在收到标签事件告警后，按本预案执行分级、取证与处置。

## 分级标准
一级事件：核心业务域名出现大文件外传或凭据明文传输，且影响面覆盖多个业务系统。二级事件：单一业务域名出现敏感路径批量访问，命中次数超过阈值十倍。三级事件：扫描器探测、异常请求方法等低危信号，仅需记录与观察。

## 处置流程
第一步确认事件所属租户、采集器与时间窗口，复核标签命中明细与原始流量记录。第二步对来源地址执行封禁或限速，同时在网关侧开启临时审计。第三步保留 HTTP 传输记录、网络协议栈与 TCP 报文证据，写入事件档案。第四步在事件关闭前完成复盘，输出改进项并跟踪闭环。

## 注意事项
处置动作必须记录操作人、时间与依据；涉及生产变更需双人复核；禁止在演示环境中使用真实凭据。
`,
	},
	{
		Title: "API 安全规范",
		Content: `# API 安全规范

## 传输层要求
所有对外 API 必须使用 HTTPS，禁止在明文 HTTP 上提交凭据或业务数据。内部服务间调用如必须使用明文协议，应限制在隔离网段并登记例外审批。

## 认证与授权
访问密钥必须区分 web 与 reporter 领域，按最小权限绑定租户。密钥应设置有效期，过期后自动失效；禁用密钥需保留记录以便审计。禁止在代码仓库与配置文件中硬编码密钥。

## 输入校验
对路径参数、查询参数与请求体做白名单校验；文件下载与导出接口必须校验资源归属，避免越权读取。错误响应不得回显堆栈、SQL 语句或内部主机名。

## 审计与监测
所有对外接口必须记录访问日志，并与流量标签关联。出现 5xx 集中响应、异常请求方法或敏感路径访问时，应在 5 分钟内产生事件。

## 应急约定
发现明文传输、凭据泄露或导出接口越权时，应立即轮换访问密钥、封禁来源地址，并留存原始流量记录用于复盘。处置完成后把新的检测条件补进标签规则，避免同类问题重复出现。
`,
	},
	{
		Title: "等保 2.0 检查清单",
		Content: `# 等保 2.0 检查清单

## 安全审计
- 是否记录网络流量、访问事件与安全事件，审计记录是否保留 180 天以上。
- 审计记录是否包含事件日期、时间、类型、主体、客体与结果。
- 是否对审计记录做完整性保护，防止未授权删除与修改。

## 访问控制
- 是否按最小权限分配用户组与角色，是否存在长期未使用的访问密钥。
- 是否限制管理后台的访问来源，是否启用多因素认证。
- 是否定期复核成员关系，离职人员是否及时移出用户组。

## 入侵防范
- 是否部署流量采集与标签识别能力，是否覆盖核心业务域名。
- 是否对扫描探测、敏感路径访问与数据外传配置告警规则。
- 是否配置通知渠道并验证投递成功率。

## 证据留存
检查项完成后，需留存规则配置、事件记录与通知记录截图，形成可追溯的证据包。

## 自查节奏
每季度执行一次自查，逐项留存配置截图与导出记录；对不符合项建立整改台账，明确责任人与完成时间，并在下次自查时复核闭环情况。
`,
	},
	{
		Title: "威胁狩猎手册",
		Content: `# 威胁狩猎手册

## 狩猎假设
狩猎从假设出发，而不是从告警出发。常见假设包括：攻击者使用自动化工具扫描管理后台；攻击者通过导出接口批量拉取数据；内网主机以明文协议提交凭据；异常请求方法被用于探测权限边界。

## 数据准备
确认流量采集覆盖目标域名，确认标签规则已启用并产出预期标签。检查时间窗口内的事件记录，避免重复狩猎已关闭的事件。

## 执行步骤
先用标签组合表达式收敛候选记录，再按来源地址、客户端指纹与时间聚类。对每一簇记录抽取原始 HTTP 传输详情，核对方法、路径、状态码与响应长度。必要时关联 TCP 报文与网络协议栈，确认连接方向与抓包点。

## 结论与沉淀
对证实的假设输出事件并升级处置；对未证实的假设记录观测盲区，转为新的标签规则或采集需求。狩猎结论应回写到知识库，形成可复用的检索表达式。

## 常见误区
只依赖告警会遗漏低频长期行为，只看单条记录会忽略成簇特征。狩猎时应同时关注时间分布与来源聚集度，并把每次结论沉淀为可复用的检索条件。
`,
	},
	{
		Title: "标签规则编写指南",
		Content: `# 标签规则编写指南

## 基本契约
规则包名必须为 zki，必须产出 tags 规则；标签值只能是字符串字面量，禁止使用函数调用、input 字段或 crypto.reveal 动态生成标签，以保证标签可静态审计。

## 字段引用
只引用目标模型输入文档中真实存在的字段。HttpTransport 常用字段包括 method、path、scheme、host、rspStatusCode、reqHdrUserAgent 与 fileExt；敏感字段不会出现在输入文档中，需经字段级明文权限才能查看。

## 表达习惯
优先使用单一条件描述一个清晰语义，避免一条规则同时覆盖多种风险。正则表达式尽量锚定开头，减少误命中；大小写通过内联标志控制。标签命名使用中文短语，长度控制在 12 个字符以内。

## 验证方法
保存规则前先用验证样例做 dry-run，确认样例命中的标签符合预期。新增规则后需检查事件规则表达式是否仍可解析，避免引用已被删除的标签。
`,
	},
	{
		Title: "HTTP 资产梳理方法",
		Content: `# HTTP 资产梳理方法

## 目标
通过流量侧数据还原对外暴露的 HTTP 资产清单，补齐资产台账中缺失的域名与端口。

## 数据来源
以 HTTP 传输记录为主，按 host 与 serverPort 聚合请求量、状态码分布与客户端指纹分布。结合 TCP 报文确认实际监听端口，结合网络协议栈确认链路与抓包点。

## 梳理步骤
第一步按域名聚合，排除 CDN 静态资源域名。第二步识别管理后台、登录入口与导出接口等高价值端点。第三步标注每个端点的责任团队与业务归属。第四步对未登记域名发起确认流程。

## 输出格式
输出表格包含域名、端口、协议、主要端点、责任团队与最近一次访问时间。对连续 30 天无访问的资产标记为待下线，交由资产责任人确认。

## 维护建议
资产清单应随流量自动刷新，每月与业务台账比对一次。对新增域名在一周内完成归属确认，对长期无访问的资产推动下线，避免清单随时间腐化。清单变更需记录来源与时间，便于追溯。
`,
	},
	{
		Title: "告警降噪与抑制策略",
		Content: `# 告警降噪与抑制策略

## 噪声来源
告警噪声主要来自三类：扫描器对全网的常态化探测、健康检查与监控探针的固定请求、以及同一事件在多个条件下重复命中。噪声会稀释值班人员对真实风险的注意力。

## 抑制手段
一是设置规则级抑制窗口，使同一事件键在窗口内不重复告警；二是把低危条件归入独立事件规则并降低通知级别；三是通过通知组区分值班邮箱与归档邮箱，避免全部消息进入同一个收件箱。

## 阈值设定
阈值应结合业务基线设定。扫描器探测在 5 分钟内超过 10 次即视为异常；敏感路径访问在 10 分钟内超过 20 次触发告警；大文件外传属于低频高危行为，3 次即可触发。

## 效果评估
每周统计事件数量、通知成功率与人工确认结论，把长期未被确认的低价值规则下线或合并，保持规则集精简有效。

## 责任分工
规则维护人负责阈值与抑制窗口，值班人员负责确认结论，平台管理员负责渠道与分组配置。三方每月对齐一次，确保降噪策略与业务变化同步。
`,
	},
	{
		Title: "弱加密与明文传输治理",
		Content: `# 弱加密与明文传输治理

## 风险描述
明文 HTTP 传输会使凭据、会话票据与业务数据在链路层可被直接读取。即使在隔离网络中，横向移动的攻击者也可以利用抓包获取敏感信息。

## 发现手段
通过标签规则识别 scheme 为 http 且方法为 POST 的请求，按来源地址与目标域名聚合。结合采集器覆盖范围确认是否存在未被监测的网段。

## 治理路径
第一步梳理明文端点清单，标注业务归属与改造难度。第二步为可改造端点启用 HTTPS 并配置证书自动续期。第三步对暂无法改造的端点限制访问来源并登记例外。第四步持续监测例外端点的访问量变化。

## 验收标准
治理完成后，明文提交类请求应从标签统计中消失；例外端点数量应逐月下降并有明确的责任人与下线时间。

## 例外管理
例外端点需登记业务原因、责任人、允许的访问来源与预计下线时间，并纳入每月复核。例外清单应与流量标签统计联动，一旦访问量异常增长立即复查，必要时收回例外。
`,
	},
	{
		Title: "数据外传监测方案",
		Content: `# 数据外传监测方案

## 监测对象
数据外传包括通过导出、下载、备份与转储接口批量取数，以及在非工作时段的大流量传输。监测重点是对外暴露的业务接口与高权限账号。

## 规则设计
以方法、路径与响应长度为组合条件。POST 请求访问包含 export、download、backup、dump 的路径时打上大文件外传标签；同一来源在短时间内重复命中则升级为事件。

## 事件处置
事件产生后先确认导出数据的业务合理性与审批记录。无审批记录的导出应即时阻断来源地址并通知业务责任人。确认为正常业务时，补充审批单据并调整规则白名单。

## 持续优化
按月统计外传事件的确认结论，把高频正常导出整理为白名单，把新的导出端点纳入规则覆盖范围，保持监测面与业务演进同步。

## 责任与留档
外传事件的确认结论需记录审批单号、数据范围与接收方。无法提供审批依据的导出按违规处理，并在事件关闭后同步更新规则白名单与监测范围。
`,
	},
	{
		Title: "值班交接与事件复盘",
		Content: `# 值班交接与事件复盘

## 交接内容
交接需覆盖未关闭事件清单、抑制中的事件、通知投递失败记录与待验证的规则变更。交接双方应在同一份清单上确认，避免信息丢失。

## 交接格式
清单包含事件编号、规则名称、当前状态、已执行动作与下一步计划。对一级事件额外记录影响范围与对外沟通口径。

## 复盘流程
事件关闭后 48 小时内完成复盘。复盘聚焦三个问题：事件为何未被更早发现、处置动作是否及时有效、规则与采集是否存在盲区。每个问题需给出可验证的改进项与责任人。

## 沉淀方式
复盘结论写入知识库，并把可复用的检索表达式转为标签规则或狩猎假设，使单次处置转化为长期能力。

## 交接检查表
交接前确认三件事：未关闭事件是否都有明确责任人，处于抑制中的事件是否仍在有效窗口内，通知投递失败是否已完成补发。三项确认完成后在交接记录上签字，接班人员对清单内容负责。交接记录保留至少一个季度，便于回溯处置过程与责任界定。交接中发现的信息缺口应即时补录，不得口头传递。
`,
	},
	{
		Title: "采集器部署与排障",
		Content: `# 采集器部署与排障

## 部署要点
采集器应部署在业务流量必经的镜像口或网关旁路，网卡需开启混杂模式。抓包过滤表达式应尽量精确，避免把存储与备份流量纳入分析范围，同时保证快照长度足以还原 HTTP 头部。

## 状态检查
采集器上报状态的时间应保持在最近 5 分钟内。出现状态中断时，依次检查网卡是否存在、过滤表达式是否合法、上报凭据是否过期以及到服务端的网络连通性。

## 常见问题
抓不到流量时优先确认镜像口方向与 VLAN 标签；只能看到单向流量时检查网卡是否开启了 offload 导致的包长度异常；时间戳漂移时校准主机时钟，避免事件窗口统计失真。

## 运维建议
为每个采集器配置独立的版本号与凭证，升级时保留旧版本记录，便于在数据异常时回溯到具体采集实例。

## 版本管理
采集器升级前先在测试环境验证过滤表达式与快照长度，升级后对比新旧版本的流量数量与标签分布，确认无异常后再全量替换，并保留旧版本配置备查。
`,
	},
	{
		Title: "通知渠道与模板配置",
		Content: `# 通知渠道与模板配置

## 渠道类型
平台支持邮件与 Webhook 两类渠道。邮件渠道需要配置 SMTP 服务器、端口、认证账号与发件人地址；Webhook 渠道仅需在目标级配置接收地址与可选请求头。

## 目标与分组
通知目标承载实际接收者，通知组把多个目标聚合，事件规则可绑定通知组。每个租户至多一个默认组，未绑定通知组的规则使用默认组投递。

## 模板要求
模板按事件与渠道类型分别配置，正文应包含事件名称、规则名称、命中次数与时间窗口。标题保持简短，正文避免包含敏感字段明文。

## 验证与排障
配置完成后先向测试目标发送一条消息，确认渠道连通。出现投递失败时查看通知记录的失败原因，常见原因是认证失败、地址格式错误或接收端返回非 2xx。

## 安全要求
渠道配置中的 SMTP 密码与 Webhook 令牌属于凭据，只能通过加密字段保存，查看明文需单独授权。更换接收方时应先停用旧目标，避免告警继续投递到失效地址。
`,
	},
}

// demoSessionProfile 描述一个 AI 会话样例，Messages 每项为「用户提问、助手回答」。
type demoSessionProfile struct {
	// Title 会话标题。
	Title string
	// Messages 多轮对话内容。
	Messages [][2]string
}

// demoSessionProfiles AI 会话素材池，按顺序取前 N 个（3~6 个）。
var demoSessionProfiles = []demoSessionProfile{
	{
		Title: "编写扫描器探测标签规则",
		Messages: [][2]string{
			{
				"我想为 HTTP 流量增加一条识别扫描器的标签规则，应该引用哪些字段？",
				"建议引用 reqHdrUserAgent，它是 HttpTransport 输入文档中可见的普通字段。用正则匹配 sqlmap、nikto、nmap 等工具名即可，注意加内联大小写标志，避免漏掉变体写法。",
			},
			{
				"规则里可以直接返回 User-Agent 原文作为标签吗？",
				"不可以。标签值必须是字符串字面量，不能由函数调用或 input 字段动态生成。这条约束保证标签可静态审计，也避免把敏感数据带进标签统计。",
			},
			{
				"如果扫描器伪装成浏览器怎么办？",
				"单看 User-Agent 会漏判，可以叠加行为条件，例如短时间访问大量敏感路径，或请求方法与路径组合异常。建议把 UA 规则作为第一层，再用事件规则做组合判定。",
			},
			{
				"能否给我一条可直接使用的规则骨架？",
				"规则包名写 zki，使用 tags contains 字符串字面量，正文用 regex.match 匹配 User-Agent，并且只引用 input 中真实存在的字段。保存前用验证样例跑一次 dry-run 确认命中。",
			},
		},
	},
	{
		Title: "分析敏感路径批量访问事件",
		Messages: [][2]string{
			{
				"昨天有一条敏感路径批量探测事件，命中了 37 次，应该怎么判断严重程度？",
				"先看来源数量与目标域名数量。单一来源、单一域名通常属于自动化扫描；多个来源覆盖多个核心域名时，说明可能在做资产测绘，应提升等级并安排封禁。",
			},
			{
				"命中明细里 Dimension 和 Item 分别代表什么？",
				"Dimension 是聚合维度，例如客户端指纹或 API；Item 是该维度的具体取值。通过它们可以快速定位到同一客户端指纹下的全部命中记录。",
			},
			{
				"需要保留哪些证据？",
				"保留事件记录、命中明细、原始 HTTP 传输详情与对应的网络协议栈。协议栈能说明抓包点与连接方向，便于在复盘时解释数据来源。",
			},
			{
				"处置完成后如何验证效果？",
				"观察同一指纹在后续窗口内的标签命中是否归零，并确认没有出现新的敏感路径访问事件。若仍有零星命中，检查是否存在未被封禁的备用出口地址。",
			},
		},
	},
	{
		Title: "梳理最近 72 小时流量异常",
		Messages: [][2]string{
			{
				"帮我梳理最近 72 小时里值得关注的流量异常。",
				"先看标签分布：扫描器探测、敏感路径访问、大文件外传与弱加密传输四类。再看状态码分布，5xx 集中出现通常意味着业务故障或探测触发了异常分支。",
			},
			{
				"哪些时间段最需要关注？",
				"工作时段请求量本身较高，需要结合基线判断；非工作时段出现导出类请求更可疑。建议按小时做非均匀分布观察，把夜间访问单独列出。",
			},
			{
				"如何区分正常业务爬取和恶意抓取？",
				"看目标端点与请求节奏。抓取通常覆盖大量不同端点且间隔均匀，业务调用集中在少数接口。结合客户端指纹与来源地址分布可以进一步区分。",
			},
			{
				"输出格式希望是清单，方便贴到值班群。",
				"可以按时间倒序列出异常线索，每条包含时间、域名、端点、命中标签与建议动作，最后附一行整体判断。清单控制在十条以内便于阅读。",
			},
		},
	},
	{
		Title: "设计通知组与告警抑制策略",
		Messages: [][2]string{
			{
				"现在告警全部发到一个邮箱，噪声太大，如何分组？",
				"建议至少分两组：默认组承接日常告警，应急组承接高风险事件。默认组放值班邮箱与平台看板，应急组放值班经理、应急群与合规归档邮箱。",
			},
			{
				"抑制窗口设置多长比较合适？",
				"扫描类规则建议 30 分钟，敏感路径批量访问建议 45 分钟，数据外传属于低频高危行为可以设为 1 小时。窗口过短会导致重复告警，过长可能掩盖持续攻击。",
			},
			{
				"通知失败怎么排查？",
				"先看通知记录里的错误信息，常见是 SMTP 认证失败、收件地址格式错误或 Webhook 返回非 2xx。确认渠道配置后用测试目标发送一条消息验证连通性。",
			},
			{
				"默认组只能有一个吗？",
				"是的，每个租户至多一个默认组，未绑定通知组的事件规则会使用默认组投递。创建第二个默认组会被唯一约束拒绝。",
			},
		},
	},
	{
		Title: "生成每日安全运营摘要",
		Messages: [][2]string{
			{
				"请把昨天的事件记录整理成一份值班摘要。",
				"摘要包含时间范围、事件总数与状态分布、高风险事件前五条、通知投递成功率。状态分布按待处理、告警中、已抑制、已关闭四类统计。",
			},
			{
				"高风险事件的排序依据是什么？",
				"优先按规则风险等级排序，其次按窗口内命中次数。外传与明文凭据类规则优先于扫描探测类规则，命中次数高的排在前面。",
			},
			{
				"通知失败需要写进摘要吗？",
				"需要。失败记录说明告警可能没有真正送达，应单列一段说明失败数量、涉及渠道与原因摘要，并给出补发建议。",
			},
			{
				"摘要太长没人看，怎么压缩？",
				"每条事件压缩成一行，只保留时间、规则名、命中次数与结论。整体控制在半屏以内，细节放到知识库链接里。",
			},
		},
	},
	{
		Title: "检查等保合规证据缺口",
		Messages: [][2]string{
			{
				"我们要做等保三级自查，平台侧需要准备哪些证据？",
				"需要流量采集覆盖证明、访问密钥清单与领域划分、事件规则与通知配置、审计记录留存周期说明。每项都要有可追溯的截图或导出文件。",
			},
			{
				"流量留存 180 天是怎么实现的？",
				"原始流量表按入库时间分区并设置 180 天 TTL，超出窗口的分区会被自动清理。需要确认分区创建正常，避免出现数据缺口。",
			},
			{
				"访问密钥方面常见的缺口是什么？",
				"常见问题是密钥长期不过期、已禁用密钥未清理、领域划分不清。建议按月导出密钥清单，核对启用状态、过期时间与绑定的租户范围。",
			},
			{
				"如何证明告警确实送达了？",
				"用通知记录证明。成功记录应包含消息 ID 与投递时间，失败记录应包含原因。抽查一段时间内的成功率，并对失败记录说明补发情况。",
			},
		},
	},
}

// demoMemoryProfile 描述一条长期记忆样例。
type demoMemoryProfile struct {
	// Kind 记忆类别：fact / preference / decision / artifact。
	Kind string
	// Title 记忆标题。
	Title string
	// Content 记忆内容，自包含可独立理解。
	Content string
}

// demoMemoryProfiles 长期记忆素材池，按会话顺序循环取用。
var demoMemoryProfiles = []demoMemoryProfile{
	{
		Kind:    "fact",
		Title:   "扫描器识别依赖 User-Agent 字段",
		Content: "HttpTransport 输入文档中可见 reqHdrUserAgent 字段，标签规则可用正则匹配工具名；该字段不是敏感字段，无需明文授权即可读取。",
	},
	{
		Kind:    "decision",
		Title:   "敏感路径事件采用 45 分钟抑制窗口",
		Content: "经值班评审，敏感路径批量探测事件的抑制窗口定为 45 分钟，既能覆盖单轮扫描周期，又不会掩盖持续攻击。",
	},
	{
		Kind:    "preference",
		Title:   "值班摘要偏好三段式结构",
		Content: "值班群偏好「现象、影响、建议动作」三段式摘要，单条事件不超过两行，细节通过知识库链接补充。",
	},
	{
		Kind:    "artifact",
		Title:   "大文件外传标签规则骨架",
		Content: "package zki 下使用 tags contains \"大文件外传\" if { input.method == \"POST\"; 路径正则匹配 export/download/backup/dump }，标签值为字符串字面量。",
	},
	{
		Kind:    "fact",
		Title:   "通知组默认组唯一",
		Content: "每个租户至多一个默认通知组，未绑定通知组的事件规则使用默认组投递；创建第二个默认组会被唯一约束拒绝。",
	},
	{
		Kind:    "decision",
		Title:   "合规自查按季度执行",
		Content: "等保三级自查调整为每季度执行一次，输出检查项结论与补证清单，并在下一次自查前完成上季度改进项闭环。",
	},
}

// demoPeriodicPlanProfile 描述一个周期计划样例。
type demoPeriodicPlanProfile struct {
	// Name 计划名称。
	Name string
	// Description 计划描述。
	Description string
	// Cron 周期表达式。
	Cron string
	// SkillName 引用的技能名称。
	SkillName string
	// InputValuesJSON 技能输入参数 JSON 文本。
	InputValuesJSON string
	// RetentionDays 报告保留天数。
	RetentionDays int
}

// demoPeriodicPlanProfiles 周期计划素材池，按顺序取前 N 个（2~3 个）。
var demoPeriodicPlanProfiles = []demoPeriodicPlanProfile{
	{
		Name:            "每日流量分诊",
		Description:     "每日 9 点对前一日流量做首轮分诊，输出待处置线索",
		Cron:            "0 9 * * 1",
		SkillName:       "demo-traffic-triage",
		InputValuesJSON: `{"window":"24h","severity":"high"}`,
		RetentionDays:   30,
	},
	{
		Name:            "每周威胁狩猎",
		Description:     "每周一对最近 72 小时流量执行一次假设驱动的狩猎",
		Cron:            "0 9 * * 1",
		SkillName:       "demo-threat-hunt",
		InputValuesJSON: `{"window":"72h","hypotheses":["扫描器探测","数据外传"]}`,
		RetentionDays:   90,
	},
	{
		Name:            "每日告警摘要",
		Description:     "每日 9 点汇总前一日事件与通知投递情况",
		Cron:            "0 9 * * 1",
		SkillName:       "demo-alert-summary",
		InputValuesJSON: `{"window":"24h","topN":5}`,
		RetentionDays:   60,
	},
}

// demoEndpointProfile 描述一个演示 HTTP 端点。
type demoEndpointProfile struct {
	// Host 该端点所属主机，同一路径固定由同一主机提供（贴近真实部署，也让 API 树按端点收敛）。
	Host string
	// Scheme 协议方案，空串表示 https。
	Scheme string
	// Method 请求方法。
	Method string
	// Path 请求路径。
	Path string
	// Status 响应状态码。
	Status int
	// Tags 该端点天然关联的标签（须属于标签规则产出集合）。
	Tags []string
	// ContentType 响应内容类型。
	ContentType string
	// Server 响应 Server 头。
	Server string
}

// demoEndpoints 演示端点目录：正常业务端点与若干高风险端点混合。
var demoEndpoints = []demoEndpointProfile{
	{Host: "api.example.com", Method: "GET", Path: "/api/v1/assets", Status: 200, ContentType: "application/json", Server: "nginx"},
	{Host: "api.example.com", Method: "GET", Path: "/api/v1/assets/1001", Status: 200, ContentType: "application/json", Server: "nginx"},
	{Host: "api.example.com", Method: "POST", Path: "/api/v1/login", Status: 200, ContentType: "application/json", Server: "nginx"},
	{Host: "api.example.com", Method: "GET", Path: "/api/v1/orders", Status: 200, ContentType: "application/json", Server: "nginx"},
	{Host: "api.example.com", Method: "GET", Path: "/api/v1/orders/8821", Status: 200, ContentType: "application/json", Server: "nginx"},
	{Host: "api.example.com", Method: "POST", Path: "/api/v1/orders", Status: 201, ContentType: "application/json", Server: "nginx"},
	{Host: "api.example.com", Method: "DELETE", Path: "/api/v1/orders/8821", Status: 204, ContentType: "", Server: "nginx", Tags: []string{"异常请求方法"}},
	{Host: "api.example.com", Method: "PUT", Path: "/api/v1/users/1001", Status: 200, ContentType: "application/json", Server: "nginx", Tags: []string{"异常请求方法"}},
	{Host: "oa.example.net", Method: "POST", Path: "/api/v1/export/orders", Status: 200, ContentType: "application/json", Server: "nginx", Tags: []string{"大文件外传"}},
	{Host: "portal.example.net", Method: "GET", Path: "/admin/config", Status: 403, ContentType: "text/html", Server: "nginx", Tags: []string{"敏感路径访问"}},
	{Host: "portal.example.net", Method: "GET", Path: "/.git/config", Status: 404, ContentType: "text/html", Server: "nginx", Tags: []string{"敏感路径访问"}},
	{Host: "portal.example.net", Method: "GET", Path: "/.env", Status: 404, ContentType: "text/html", Server: "nginx", Tags: []string{"敏感路径访问"}},
	{Host: "portal.example.net", Method: "POST", Path: "/login", Scheme: "http", Status: 200, ContentType: "text/html", Server: "Apache", Tags: []string{"弱加密传输"}},
	{Host: "portal.example.net", Method: "POST", Path: "/wp-login.php", Scheme: "http", Status: 404, ContentType: "text/html", Server: "Apache", Tags: []string{"敏感路径访问", "弱加密传输"}},
	{Host: "api.example.com", Method: "GET", Path: "/api/v1/orders/settle", Status: 500, ContentType: "application/json", Server: "nginx", Tags: []string{"服务端错误暴露"}},
	{Host: "oa.example.net", Method: "GET", Path: "/api/v1/reports/daily", Status: 502, ContentType: "text/html", Server: "nginx", Tags: []string{"服务端错误暴露"}},
	{Host: "cdn.example.org", Method: "GET", Path: "/static/js/app.4f9c2b.js", Status: 200, ContentType: "application/javascript", Server: "Caddy"},
	{Host: "portal.example.net", Method: "GET", Path: "/portal/index.html", Status: 301, ContentType: "text/html", Server: "Caddy"},
	{Host: "api.example.com", Method: "HEAD", Path: "/healthz", Status: 200, ContentType: "text/plain", Server: "nginx"},
	{Host: "mail.example.org", Method: "GET", Path: "/api/v1/notifications", Status: 429, ContentType: "application/json", Server: "nginx"},
}

// demoUserAgentProfile 描述一个浏览器类 User-Agent 及其指纹映射。
type demoUserAgentProfile struct {
	// UA User-Agent 原文。
	UA string
	// Browser 浏览器标识。
	Browser string
	// Device 设备类别，取值来自枚举类 deviceCategory。
	Device models.DeviceCategory
}

// demoBrowserUserAgents 浏览器类 User-Agent 池（正常流量使用）。
var demoBrowserUserAgents = []demoUserAgentProfile{
	{
		UA:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
		Browser: "Chrome 126",
		Device:  models.DeviceCategoryDesktop,
	},
	{
		UA:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15",
		Browser: "Safari 17",
		Device:  models.DeviceCategoryDesktop,
	},
	{
		UA:      "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0",
		Browser: "Firefox 128",
		Device:  models.DeviceCategoryDesktop,
	},
	{
		UA:      "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
		Browser: "Mobile Safari 17",
		Device:  models.DeviceCategoryMobile,
	},
	{
		UA:      "curl/8.5.0",
		Browser: "curl 8.5",
		Device:  models.DeviceCategoryServer,
	},
}

// demoScannerUserAgents 扫描器类 User-Agent 池（命中扫描器探测标签时使用）。
var demoScannerUserAgents = []demoUserAgentProfile{
	{UA: "sqlmap/1.8.7#stable (https://sqlmap.org)", Browser: "sqlmap", Device: models.DeviceCategoryUnknown},
	{UA: "Mozilla/5.00 (Nikto/2.5.0) (Evasions:None) (Test:0001)", Browser: "Nikto", Device: models.DeviceCategoryUnknown},
	{UA: "gobuster/3.6", Browser: "gobuster", Device: models.DeviceCategoryUnknown},
}

// demoClientSignatures 客户端 p0f 风格 TCP 指纹签名池。
var demoClientSignatures = []string{
	"65535:120:1:60:M1460,S,T,N,W8",
	"65535:64:1:60:M1460,S,T,N,W7",
	"65535:64:1:64:M1460,N,W8,N,N,S",
}

// demoServerSignatures 服务端 p0f 风格 TCP 指纹签名池。
var demoServerSignatures = []string{
	"65535:64:1:60:M1460,S,T,N,W7",
	"65535:255:1:64:M1460,N,W7,N,N,S",
	"65535:128:1:60:M1440,S,T,N,W9",
}

// demoClientOSs 客户端操作系统识别结果池。
var demoClientOSs = []string{"Windows 10", "macOS 14", "Linux 5.15"}

// demoServerOSs 服务端操作系统识别结果池。
var demoServerOSs = []string{"Linux 3.x", "Linux 5.x", "FreeBSD 13"}

// demoStatusTexts 响应状态码与原因短语的映射，与 HTTP 语义保持一致。
var demoStatusTexts = map[int]string{
	200: "OK",
	201: "Created",
	204: "No Content",
	301: "Moved Permanently",
	400: "Bad Request",
	401: "Unauthorized",
	403: "Forbidden",
	404: "Not Found",
	429: "Too Many Requests",
	500: "Internal Server Error",
	502: "Bad Gateway",
	504: "Gateway Timeout",
}
