package demo

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/open-policy-agent/opa/ast"
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/adapter/http/views/admin"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/user"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// Scale 演示数据规模。
type Scale string

const (
	// ScaleSmall 小规模：适合快速演示与本地开发。
	ScaleSmall Scale = "small"
	// ScaleMedium 中规模：默认规模，覆盖全部业务实体。
	ScaleMedium Scale = "medium"
	// ScaleLarge 大规模：用于容量与性能类演示。
	ScaleLarge Scale = "large"
)

// 列宽与取值上限，与数据库列定义保持一致，避免写入阶段被截断或拒绝。
const (
	// columnNameMax 名称类列宽（VARCHAR(128)）。
	columnNameMax = 128
	// columnDescMax 描述类列宽（VARCHAR(512)）。
	columnDescMax = 512
	// columnShortDescMax 短描述类列宽（VARCHAR(256)）。
	columnShortDescMax = 256
	// shortNameMax 短名称列宽（VARCHAR(32)）。
	shortNameMax = 32

	// passwordLength 演示用户明文密码长度。
	passwordLength = 16

	// httpHorizon 演示 HTTP 流量的时间跨度。
	httpHorizon = 72 * time.Hour
	// tcpFreshWindow TCP 报文样例的时间窗上限：明细表 TTL 为 24 小时，留出合并与时钟误差余量。
	tcpFreshWindow = 20 * time.Hour
	// httpMaxTags 单条 HTTP 流量允许携带的最大标签数。
	httpMaxTags = 4
	// demoTenantPrefix 演示租户名称前缀。
	demoTenantPrefix = "demo-"
)

// tenantNameProbeDescription 是仅校验租户名时填入的合法占位描述。
// 复用租户创建输入结构体意味着描述也必须通过校验，而本包只需要判定名称本身。
const tenantNameProbeDescription = "演示租户"

// regoModuleName 是解析 Rego 正文时使用的模块文件名，仅用于错误定位。
const regoModuleName = "rule.rego"

// Options 演示数据规划选项。
type Options struct {
	Tenant string    // 必须 demo- 前缀；为空时由 Now 生成
	Scale  Scale     // 空字符串按 ScaleMedium
	Seed   int64     // 随机种子
	Now    time.Time // 空值按 time.Now().UTC()
}

// Plan 演示数据规划结果，覆盖全部待写入实体。
type Plan struct {
	// Tenant 演示租户名称，恒为 demo- 前缀。
	Tenant string
	// Description 租户描述（中文）。
	Description string
	// Users 演示用户，第 1 位为租户管理员。
	Users []UserPlan
	// Groups 自建用户组。
	Groups []GroupPlan
	// Roles 自建用户组关联的自定义角色。
	Roles []RolePlan
	// Memberships 用户与用户组的成员关系。
	Memberships []MembershipPlan
	// AccessKeys 访问密钥。
	AccessKeys []AccessKeyPlan
	// Capturers 采集器。
	Capturers []CapturerPlan
	// Channels 通知渠道。
	Channels []ChannelPlan
	// Targets 通知目标。
	Targets []TargetPlan
	// TargetGroups 通知目标组。
	TargetGroups []TargetGroupPlan
	// NotificationRecords 通知发送记录。
	NotificationRecords []NotificationRecordPlan
	// Datasources 第三方数据源。
	Datasources []DatasourcePlan
	// TagRules 标签识别规则。
	TagRules []TagRulePlan
	// TagSamples 标签规则验证样例。
	TagSamples []TagSamplePlan
	// EventRules 标签事件规则。
	EventRules []EventRulePlan
	// EventRecords 标签事件记录。
	EventRecords []EventRecordPlan
	// Skills 自定义技能。
	Skills []SkillPlan
	// HTTP HTTP 传输样例。
	HTTP []*network.HttpTransport
	// HTTP2 明文 HTTP/2（h2c）流样例。
	HTTP2 []*network.Http2Transport
	// TCP TCP 报文样例（IPv4）。
	TCP []*network.PacketIPv4TCP
	// TCP6 IPv6 TCP 报文样例。
	TCP6 []*network.PacketIPv6TCP
	// Stacks 网络协议栈样例。
	Stacks []*network.NetworkStack
	// AIDocs 知识库文档。
	AIDocs []AIDocPlan
	// AISessions AI 会话。
	AISessions []AISessionPlan
	// AIMemories AI 长期记忆。
	AIMemories []AIMemoryPlan
	// PeriodicPlans 周期计划。
	PeriodicPlans []PeriodicPlanPlan
	// Counts 各类实体的数量统计，键名固定。
	Counts map[string]int
}

// UserPlan 演示用户。
type UserPlan struct {
	// Username 登录用户名，全小写 ASCII。
	Username string
	// NickName 中文昵称。
	NickName string
	// Email 邮箱地址，域名恒为 example.com / example.net / example.org。
	Email string
	// Password 明文随机密码，由写入阶段哈希。
	Password string
}

// GroupPlan 演示自建用户组。
type GroupPlan struct {
	// Name 用户组名称。
	Name string
	// Description 用户组描述。
	Description string
	// RoleNames 引用的自定义角色名，对应 Plan.Roles。
	RoleNames []string
}

// RolePlan 演示自定义角色。
type RolePlan struct {
	// Name 角色名称。
	Name string
	// Description 角色描述。
	Description string
	// CloneFrom 克隆权限来源的内置共享角色名。
	CloneFrom string
}

// MembershipPlan 用户与用户组的成员关系。
type MembershipPlan struct {
	// UserIndex Plan.Users 下标。
	UserIndex int
	// GroupOwner 组归属："*" 表示共享内置组，Plan.Tenant 表示自建组。
	GroupOwner string
	// GroupName 用户组名称。
	GroupName string
}

// AccessKeyPlan 访问密钥。
type AccessKeyPlan struct {
	// UserIndex Plan.Users 下标。
	UserIndex int
	// Description 密钥用途描述（中文）。
	Description string
	// Domains 可用领域，只允许 web / reporter。
	Domains []auth.Domain
	// Enabled 是否启用。
	Enabled bool
	// Expired 是否已过期。
	Expired bool
	// LastAccessOffset 最近一次使用的相对时间偏移，0 表示从未使用。
	LastAccessOffset time.Duration
}

// CapturerPlan 采集器。
type CapturerPlan struct {
	// Name 采集器名称。
	Name string
	// Version 采集器版本，形如 v1.8.3。
	Version string
	// Device 抓包网卡名。
	Device string
	// SnapLen 抓包快照长度。
	SnapLen uint32
	// Promisc 是否开启混杂模式。
	Promisc bool
	// BPF 抓包过滤表达式。
	BPF string
	// Timeout 抓包读取超时。
	Timeout time.Duration
	// SessionID 抓包会话 ID（UUID 字符串），HTTP / TCP 样例共用，
	// 表示这批流量来自同一次采集器会话；不用于伪造在线状态。
	SessionID string
}

// ChannelPlan 通知渠道。
type ChannelPlan struct {
	// Name 渠道名称。
	Name string
	// Type 渠道类型：email / webhook。
	Type string
	// ConfigJSON 渠道配置 JSON 文本。
	ConfigJSON string
	// Description 渠道描述。
	Description string
	// Enabled 是否启用。
	Enabled bool
}

// TargetPlan 通知目标。
type TargetPlan struct {
	// Name 目标名称。
	Name string
	// ChannelName 所属渠道名称。
	ChannelName string
	// Type 渠道类型快照。
	Type string
	// ConfigJSON 目标配置 JSON 文本。
	ConfigJSON string
	// Language 目标语言。
	Language string
	// Description 目标描述。
	Description string
	// Enabled 是否启用。
	Enabled bool
}

// TargetGroupPlan 通知目标组。
type TargetGroupPlan struct {
	// Name 组名称。
	Name string
	// Description 组描述。
	Description string
	// IsDefault 是否为租户默认组。
	IsDefault bool
	// TargetNames 组内目标名称列表。
	TargetNames []string
}

// NotificationRecordPlan 通知发送记录。
type NotificationRecordPlan struct {
	// EventRecordIndex Plan.EventRecords 下标，-1 表示与事件无关。
	EventRecordIndex int
	// TargetName 通知目标名称。
	TargetName string
	// ChannelName 通知渠道名称。
	ChannelName string
	// ChannelType 渠道类型快照。
	ChannelType string
	// Status 发送状态：pending / success / failed。
	Status models.NotificationRecordStatus
	// Err 失败原因。
	Err string
	// MessageID 渠道返回的消息 ID。
	MessageID string
	// Payload 通知负载 JSON 文本。
	Payload string
	// CreatedOffset 记录创建时间的相对偏移。
	CreatedOffset time.Duration
	// NotifiedOffset 投递成功时间的相对偏移，0 表示未投递。
	NotifiedOffset time.Duration
}

// DatasourcePlan 第三方数据源。
type DatasourcePlan struct {
	// Name 数据源名称（vtable 裸名）。
	Name string
	// Type 数据源类型：redis / mysql。
	Type vtab.DatasourceType
	// ConfigJSON 连接配置 JSON 文本。
	ConfigJSON string
	// Description 数据源描述。
	Description string
}

// TagRulePlan 标签识别规则。
type TagRulePlan struct {
	// Name 规则名称。
	Name string
	// Description 规则描述。
	Description string
	// Rego 规则正文。
	Rego string
	// Enabled 是否启用。
	Enabled bool
}

// TagSamplePlan 标签规则验证样例。
type TagSamplePlan struct {
	// Name 样例名称。
	Name string
	// InputJSON 样例输入文档 JSON 文本。
	InputJSON string
	// Description 样例说明。
	Description string
}

// EventRulePlan 标签事件规则：规则即主体，条件只描述在该主体上的判定口径。
type EventRulePlan struct {
	// Name 规则名称。
	Name string
	// Description 规则描述。
	Description string
	// Enabled 是否启用。
	Enabled bool
	// MatchAll 是否要求全部条件命中。
	MatchAll bool
	// SuppressWindow 规则级抑制窗口。
	SuppressWindow time.Duration
	// TargetGroupName 绑定的通知目标组名称。
	TargetGroupName string
	// Model 规则主体的可打标模型键，取值来自 models.TaggableModelKey 子集。
	Model models.TaggableModelKey
	// Dimension 规则主体的标签维度，取值来自枚举类 tagEventDimension。
	Dimension models.Dimension
	// Item 规则主体的维度具体值，空串表示维度值不限。
	Item string
	// SubdivideClientID 是否按客户端标识细分事件实例。
	SubdivideClientID bool
	// SubdivideUserID 是否按用户标识细分事件实例。
	SubdivideUserID bool
	// Conditions 触发条件列表。
	Conditions []EventConditionPlan
}

// EventConditionPlan 标签事件条件：只描述在规则主体上的判定口径。
type EventConditionPlan struct {
	// Name 条件名称。
	Name string
	// Window 统计时间窗口。
	Window time.Duration
	// Threshold 触发阈值。
	Threshold int
	// Expression 标签组合布尔表达式。
	Expression string
	// Enabled 是否启用。
	Enabled bool
	// Description 条件描述。
	Description string
}

// EventRecordPlan 标签事件记录。
type EventRecordPlan struct {
	// RuleIndex Plan.EventRules 下标。
	RuleIndex int
	// Status 事件状态：pending / alerting / suppressed / closed。
	Status models.AlertStatus
	// DetectedOffset 检测时间的相对偏移。
	DetectedOffset time.Duration
	// Hits 命中明细。
	Hits []EventHitPlan
}

// EventHitPlan 事件命中明细。
type EventHitPlan struct {
	// ConditionIndex 所属规则的条件下标。
	ConditionIndex int
	// Count 窗口内命中次数。
	Count int64
}

// SkillPlan 自定义技能。
type SkillPlan struct {
	// Name 技能名称（ASCII 短横线风格）。
	Name string
	// Description 技能描述。
	Description string
	// Content 技能指令正文（Markdown）。
	Content string
	// Enabled 是否启用。
	Enabled bool
	// PeriodicCapable 是否可周期执行。
	PeriodicCapable bool
}

// AIDocPlan 知识库文档。
type AIDocPlan struct {
	// Title 文档标题。
	Title string
	// Content 文档正文（中文 Markdown）。
	Content string
	// UseCount 被引用次数。
	UseCount int
	// LastUsedOffset 最近一次使用的相对偏移。
	LastUsedOffset time.Duration
}

// AISessionPlan AI 会话。
type AISessionPlan struct {
	// Title 会话标题。
	Title string
	// UserIndex Plan.Users 下标。
	UserIndex int
	// Messages 会话消息列表。
	Messages []AIMessagePlan
}

// AIMessagePlan AI 会话消息。
type AIMessagePlan struct {
	// Role 消息角色：user / assistant。
	Role string
	// Content 消息内容。
	Content string
	// Tokens 消耗的 token 数。
	Tokens int
	// ElapsedMs 生成耗时（毫秒）。
	ElapsedMs int64
	// CreatedOffset 创建时间的相对偏移。
	CreatedOffset time.Duration
}

// AIMemoryPlan AI 长期记忆。
type AIMemoryPlan struct {
	// SessionIndex Plan.AISessions 下标。
	SessionIndex int
	// Kind 记忆类别：fact / preference / decision / artifact。
	Kind string
	// Title 记忆标题。
	Title string
	// Content 记忆内容。
	Content string
	// CreatedOffset 创建时间的相对偏移。
	CreatedOffset time.Duration
}

// PeriodicPlanPlan 周期计划。
type PeriodicPlanPlan struct {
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
	// Enabled 是否启用。
	Enabled bool
	// RetentionDays 报告保留天数。
	RetentionDays int
	// NextRunOffset 下次执行时间的相对偏移。
	NextRunOffset time.Duration
}

// scaleShape 单一规模下各类实体的数量。
type scaleShape struct {
	users         int
	groups        int
	accessKeys    int
	capturers     int
	datasources   int
	tagRules      int
	tagSamples    int
	eventRules    int
	eventRecords  int
	notifications int
	skills        int
	http          int
	http2         int
	tcp           int
	tcp6          int
	aiDocs        int
	aiSessions    int
	periodicPlans int
}

// scaleShapes 规模与实体数量的映射表。
var scaleShapes = map[Scale]scaleShape{
	ScaleSmall: {
		users: 6, groups: 2, accessKeys: 4, capturers: 2, datasources: 4,
		tagRules: 4, tagSamples: 5, eventRules: 3, eventRecords: 30, notifications: 30,
		skills: 2, http: 200, http2: 60, tcp: 60, tcp6: 10, aiDocs: 5, aiSessions: 3, periodicPlans: 2,
	},
	ScaleMedium: {
		users: 8, groups: 3, accessKeys: 5, capturers: 3, datasources: 5,
		tagRules: 5, tagSamples: 8, eventRules: 4, eventRecords: 60, notifications: 50,
		skills: 3, http: 600, http2: 200, tcp: 200, tcp6: 30, aiDocs: 8, aiSessions: 4, periodicPlans: 2,
	},
	ScaleLarge: {
		users: 12, groups: 3, accessKeys: 6, capturers: 4, datasources: 6,
		tagRules: 6, tagSamples: 10, eventRules: 5, eventRecords: 120, notifications: 80,
		skills: 4, http: 1200, http2: 400, tcp: 400, tcp6: 60, aiDocs: 12, aiSessions: 6, periodicPlans: 3,
	},
}

// ParseScale 解析规模取值：空串按 ScaleMedium。
func ParseScale(s string) (Scale, error) {
	normalized := Scale(strings.ToLower(strings.TrimSpace(s)))
	switch normalized {
	case "":
		return ScaleMedium, nil
	case ScaleSmall, ScaleMedium, ScaleLarge:
		return normalized, nil
	default:
		return "", errors.Newf("unknown demo data scale %q", s)
	}
}

// GenerateTenantName 依据时间生成演示租户名，形如 demo-20261209-1030，长度不超过 32。
func GenerateTenantName(now time.Time) string {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return demoTenantPrefix + now.UTC().Format("20060102-1504")
}

// TenantNameValid 校验演示租户名：demo- 前缀、长度 3..32、仅小写字母/数字/连字符。
//
// 名称形状直接复用租户创建接口的入参结构体与 validator 规则（长度、字符集、
// 可作为 URL 路径参数），本函数只额外补充演示数据自身的约定：demo- 前缀、
// 前缀后至少一个字符、且全部小写。
func TenantNameValid(name string) bool {
	return validateDemoTenant(name, tenantNameProbeDescription) == nil
}

// validateDemoTenant 校验演示租户名与描述是否符合租户创建接口的约束。
func validateDemoTenant(name, description string) error {
	if !strings.HasPrefix(name, demoTenantPrefix) {
		return errors.Newf("tenant name %q must use the %q prefix", name, demoTenantPrefix)
	}
	if len(name) == len(demoTenantPrefix) {
		return errors.Newf("tenant name %q needs at least one character after the prefix", name)
	}
	// 演示租户名会被写进 etcd 键与 URL 路径，统一小写以免同一租户出现大小写两种写法
	if name != strings.ToLower(name) {
		return errors.Newf("tenant name %q must contain lowercase letters only", name)
	}
	in := admin.TenantCreateIn{
		TenantUpdateIn: admin.TenantUpdateIn{Description: description},
		Name:           name,
	}
	if err := validator.Check(&in); err != nil {
		return errors.Newf("tenant name or description violates creation constraints (%s)", validator.Describe(err))
	}
	return nil
}

// BuildPlan 依据选项确定性地规划全部演示数据，并在返回前完成合法性校验。
func BuildPlan(opts Options) (*Plan, error) {
	scale, err := ParseScale(string(opts.Scale))
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	tenant := opts.Tenant
	if tenant == "" {
		tenant = GenerateTenantName(now)
	}
	if !TenantNameValid(tenant) {
		return nil, errors.Newf("invalid demo tenant name %q: must use the demo- prefix and contain only lowercase letters, digits and hyphens", tenant)
	}
	shape := scaleShapes[scale]
	rng := rand.New(rand.NewSource(opts.Seed))

	plan := &Plan{
		Tenant:      tenant,
		Description: "演示租户：由 zki create demo 自动生成，包含用户、采集器、流量与告警样例数据",
	}
	plan.Users = buildUsers(shape.users, rng)
	plan.Groups, plan.Roles = buildGroupsAndRoles(shape.groups)
	plan.Memberships = buildMemberships(plan.Users, plan.Groups, tenant)
	plan.AccessKeys = buildAccessKeys(shape.accessKeys, len(plan.Users))
	plan.Capturers = buildCapturers(shape.capturers)
	plan.Channels = buildChannels()
	plan.Targets = buildTargets()
	plan.TargetGroups = buildTargetGroups()
	plan.Datasources = buildDatasources(shape.datasources)
	plan.TagRules = buildTagRules(shape.tagRules)
	if plan.TagSamples, err = buildTagSamples(shape.tagSamples, tenant); err != nil {
		return nil, err
	}
	plan.EventRules = buildEventRules(shape.eventRules)
	plan.EventRecords = buildEventRecords(shape.eventRecords, plan.EventRules)
	if plan.NotificationRecords, err = buildNotificationRecords(shape.notifications, plan.Channels, plan.Targets, plan.EventRecords); err != nil {
		return nil, err
	}
	plan.Skills = buildSkills(shape.skills)
	plan.AIDocs = buildAIDocs(shape.aiDocs)
	if plan.AISessions, err = buildAISessions(shape.aiSessions, len(plan.Users)); err != nil {
		return nil, err
	}
	plan.AIMemories = buildAIMemories(plan.AISessions)
	plan.PeriodicPlans = buildPeriodicPlans(shape.periodicPlans)
	if plan.HTTP, err = buildHTTPTransports(shape.http, tenant, plan.Capturers, producedTagNames(plan.TagRules), rng, now); err != nil {
		return nil, err
	}
	if plan.HTTP2, err = buildHTTP2Transports(shape.http2, tenant, plan.Capturers, producedTagNames(plan.TagRules), rng, now); err != nil {
		return nil, err
	}
	plan.TCP = buildTCPTransports(shape.tcp, plan.HTTP, plan.Capturers, rng, now)
	plan.TCP6 = buildTCP6Transports(shape.tcp6, plan.HTTP, plan.Capturers, rng, now)
	if plan.Stacks, err = buildNetworkStacks(plan.HTTP); err != nil {
		return nil, err
	}
	plan.Counts = plan.counts()
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	return plan, nil
}

// ---------- 用户与权限 ----------

// buildUsers 构造演示用户，第 1 位为租户管理员。
func buildUsers(count int, rng *rand.Rand) []UserPlan {
	users := make([]UserPlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoUserProfiles[i%len(demoUserProfiles)]
		users = append(users, UserPlan{
			Username: profile.Username,
			NickName: profile.NickName,
			Email:    profile.Username + "@example." + profile.Domain,
			Password: randomPassword(rng),
		})
	}
	return users
}

// randomPassword 生成 16 位随机明文密码：大小写字母、数字与符号混合。
//
// 符号只取 validator 强密码规则允许的字符集内的字符，保证生成结果必然通过
// 用户注册校验（strongPassword），不会出现演示账号无法按同规则重置密码的情况。
func randomPassword(rng *rand.Rand) string {
	const (
		upper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		lower   = "abcdefghijkmnopqrstuvwxyz"
		digits  = "23456789"
		symbols = "@%*?"
	)
	chars := make([]byte, 0, passwordLength)
	chars = append(chars,
		upper[rng.Intn(len(upper))],
		lower[rng.Intn(len(lower))],
		digits[rng.Intn(len(digits))],
		symbols[rng.Intn(len(symbols))],
	)
	all := upper + lower + digits + symbols
	for len(chars) < passwordLength {
		chars = append(chars, all[rng.Intn(len(all))])
	}
	rng.Shuffle(len(chars), func(i, j int) { chars[i], chars[j] = chars[j], chars[i] })
	return string(chars)
}

// buildGroupsAndRoles 构造自建用户组及其自定义角色。
func buildGroupsAndRoles(count int) ([]GroupPlan, []RolePlan) {
	if count > len(demoGroupProfiles) {
		count = len(demoGroupProfiles)
	}
	groups := make([]GroupPlan, 0, count)
	roles := make([]RolePlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoGroupProfiles[i]
		groups = append(groups, GroupPlan{
			Name:        clip(profile.Name, shortNameMax),
			Description: clip(profile.Description, columnShortDescMax),
			RoleNames:   []string{clip(profile.RoleName, shortNameMax)},
		})
		roles = append(roles, RolePlan{
			Name:        clip(profile.RoleName, shortNameMax),
			Description: clip(profile.RoleDescription, columnShortDescMax),
			CloneFrom:   profile.CloneFrom,
		})
	}
	return groups, roles
}

// buildMemberships 构造成员关系：覆盖共享组并让管理员兼任第一个自建组。
func buildMemberships(users []UserPlan, groups []GroupPlan, tenant string) []MembershipPlan {
	shared := []string{
		base.TenantAdminGroup,
		base.TenantOpsGroup,
		base.TenantOperationGroup,
		base.TenantReportReaderGroup,
	}
	memberships := make([]MembershipPlan, 0, len(users)+1)
	for i, name := range shared {
		if i >= len(users) {
			break
		}
		memberships = append(memberships, MembershipPlan{UserIndex: i, GroupOwner: "*", GroupName: name})
	}
	if len(users) > 0 && len(groups) > 0 {
		memberships = append(memberships, MembershipPlan{UserIndex: 0, GroupOwner: tenant, GroupName: groups[0].Name})
	}
	for i := len(shared); i < len(users); i++ {
		if len(groups) == 0 {
			break
		}
		group := groups[(i-len(shared))%len(groups)]
		memberships = append(memberships, MembershipPlan{UserIndex: i, GroupOwner: tenant, GroupName: group.Name})
	}
	return memberships
}

// accessKeyShape 访问密钥的形态样例：领域、启用状态、过期状态与最近访问。
type accessKeyShape struct {
	domains    []auth.Domain
	enabled    bool
	expired    bool
	lastAccess time.Duration
}

// accessKeyShapes 访问密钥形态序列，确保 enabled / disabled / expired 三态齐备。
var accessKeyShapes = []accessKeyShape{
	{domains: []auth.Domain{auth.DomainWeb}, enabled: true, lastAccess: 2 * time.Hour},
	{domains: []auth.Domain{auth.DomainReporter}, enabled: true, lastAccess: 30 * time.Minute},
	{domains: []auth.Domain{auth.DomainWeb, auth.DomainReporter}, enabled: false, lastAccess: 0},
	{domains: []auth.Domain{auth.DomainWeb}, enabled: true, expired: true, lastAccess: 30 * 24 * time.Hour},
	{domains: []auth.Domain{auth.DomainReporter}, enabled: true, lastAccess: 5 * time.Hour},
	{domains: []auth.Domain{auth.DomainWeb, auth.DomainReporter}, enabled: true, lastAccess: 15 * time.Minute},
}

// buildAccessKeys 构造访问密钥，分布在不同用户上。
func buildAccessKeys(count, userCount int) []AccessKeyPlan {
	if userCount == 0 {
		return nil
	}
	keys := make([]AccessKeyPlan, 0, count)
	for i := 0; i < count; i++ {
		shape := accessKeyShapes[i%len(accessKeyShapes)]
		keys = append(keys, AccessKeyPlan{
			UserIndex:        i % userCount,
			Description:      clip(demoAccessKeyDescriptions[i%len(demoAccessKeyDescriptions)], columnShortDescMax),
			Domains:          append([]auth.Domain(nil), shape.domains...),
			Enabled:          shape.enabled,
			Expired:          shape.expired,
			LastAccessOffset: shape.lastAccess,
		})
	}
	return keys
}

// ---------- 采集器与通知 ----------

// buildCapturers 构造采集器配置：只描述部署形态（网卡、快照长度、BPF 与超时），
// 不代表采集器在线；在线状态由真实采集器心跳写入 etcd，演示数据不伪造。
func buildCapturers(count int) []CapturerPlan {
	if count > len(demoCapturerProfiles) {
		count = len(demoCapturerProfiles)
	}
	capturers := make([]CapturerPlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoCapturerProfiles[i]
		capturers = append(capturers, CapturerPlan{
			Name:      clip(profile.Name, shortNameMax),
			Version:   clip(profile.Version, shortNameMax),
			Device:    clip(profile.Device, shortNameMax),
			SnapLen:   1600,
			Promisc:   true,
			BPF:       profile.BPF,
			Timeout:   profile.Timeout,
			SessionID: serializer.NewHexUUIDv4().String(),
		})
	}
	return capturers
}

// buildChannels 构造通知渠道。
func buildChannels() []ChannelPlan {
	channels := make([]ChannelPlan, 0, len(demoChannelProfiles))
	for _, profile := range demoChannelProfiles {
		channels = append(channels, ChannelPlan{
			Name:        clip(profile.Name, columnNameMax),
			Type:        profile.Type,
			ConfigJSON:  profile.Config,
			Description: clip(profile.Description, columnShortDescMax),
			Enabled:     profile.Enabled,
		})
	}
	return channels
}

// buildTargets 构造通知目标。
func buildTargets() []TargetPlan {
	targets := make([]TargetPlan, 0, len(demoTargetProfiles))
	for _, profile := range demoTargetProfiles {
		targets = append(targets, TargetPlan{
			Name:        clip(profile.Name, columnNameMax),
			ChannelName: clip(profile.ChannelName, columnNameMax),
			Type:        profile.Type,
			ConfigJSON:  profile.Config,
			Language:    profile.Language,
			Description: clip(profile.Description, columnShortDescMax),
			Enabled:     profile.Enabled,
		})
	}
	return targets
}

// buildTargetGroups 构造通知目标组，恰好一个默认组。
func buildTargetGroups() []TargetGroupPlan {
	groups := make([]TargetGroupPlan, 0, len(demoNotificationGroupProfiles))
	for _, profile := range demoNotificationGroupProfiles {
		groups = append(groups, TargetGroupPlan{
			Name:        clip(profile.Name, columnNameMax),
			Description: clip(profile.Description, columnShortDescMax),
			IsDefault:   profile.IsDefault,
			TargetNames: append([]string(nil), profile.TargetNames...),
		})
	}
	return groups
}

// buildDatasources 构造第三方数据源。
func buildDatasources(count int) []DatasourcePlan {
	if count > len(demoDatasourceProfiles) {
		count = len(demoDatasourceProfiles)
	}
	sources := make([]DatasourcePlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoDatasourceProfiles[i]
		sources = append(sources, DatasourcePlan{
			Name:        profile.Name,
			Type:        vtab.DatasourceType(profile.Type),
			ConfigJSON:  profile.Config,
			Description: clip(profile.Description, columnShortDescMax),
		})
	}
	return sources
}

// ---------- 标签规则与事件 ----------

// buildTagRules 构造标签识别规则。
func buildTagRules(count int) []TagRulePlan {
	if count > len(demoTagRuleProfiles) {
		count = len(demoTagRuleProfiles)
	}
	rules := make([]TagRulePlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoTagRuleProfiles[i]
		rules = append(rules, TagRulePlan{
			Name:        clip(profile.Name, columnNameMax),
			Description: clip(profile.Description, columnDescMax),
			Rego:        profile.Rego,
			Enabled:     true,
		})
	}
	return rules
}

// buildTagSamples 构造标签规则验证样例，输入文档为一条真实 HttpTransport JSON。
func buildTagSamples(count int, tenant string) ([]TagSamplePlan, error) {
	if count > len(demoTagSampleProfiles) {
		count = len(demoTagSampleProfiles)
	}
	samples := make([]TagSamplePlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoTagSampleProfiles[i]
		doc, err := buildTagSampleDoc(tenant, profile.Input)
		if err != nil {
			return nil, err
		}
		samples = append(samples, TagSamplePlan{
			Name:        clip(profile.Name, columnNameMax),
			InputJSON:   doc,
			Description: clip(profile.Description, columnDescMax),
		})
	}
	return samples, nil
}

// buildTagSampleDoc 把样例关键字段展开为完整的目标模型输入文档 JSON。
func buildTagSampleDoc(tenant string, input demoTagSampleInput) (string, error) {
	statusText := demoStatusTexts[input.Status]
	if statusText == "" {
		statusText = "OK"
	}
	serverPort := 443
	if input.Scheme == base.SchemeHTTP {
		serverPort = 80
	}
	version := input.HTTPVersion
	if version == "" {
		version = string(models.HTTPVersion11)
	}
	doc := map[string]any{
		"tenant":            tenant,
		"capture":           demoCapturerProfiles[0].Name,
		"version":           demoCapturerProfiles[0].Version,
		"sessionID":         "c81d4e2e-bcf2-11e6-869b-7df92533d2db",
		"traceID":           "f47ac10b-58cc-4372-a567-0e02b2c3d479",
		"timestamp":         "2026-12-08T10:00:00Z",
		"createdAt":         "2026-12-08T10:00:01Z",
		"clientIp":          input.ClientIP,
		"clientPort":        53452,
		"serverIp":          "203.0.113.10",
		"serverPort":        serverPort,
		"ipVersion":         4,
		"httpVersion":       version,
		"rspStatusCode":     input.Status,
		"rspStatusText":     statusText,
		"rspHttpVersion":    version,
		"url":               fmt.Sprintf("%s://%s%s", input.Scheme, input.Host, input.Path),
		"scheme":            input.Scheme,
		"host":              input.Host,
		"path":              input.Path,
		"fileExt":           input.FileExt,
		"queries":           "{}",
		"method":            input.Method,
		"reqBodyLength":     input.ReqBodyLen,
		"rspBodyLength":     input.RspBodyLen,
		"durationMs":        input.DurationMs,
		"ttfbMs":            input.DurationMs / 3,
		"timingValid":       true,
		"reqHdrUserAgent":   input.UserAgent,
		"reqHdrHost":        input.Host,
		"reqHdrContentType": "",
		"rspHdrContentType": base.MediaTypeJSON,
		"rspHdrServer":      "nginx",
		"tags":              []string{},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", errors.WithStack(err)
	}
	return string(raw), nil
}

// buildEventRules 构造标签事件规则：主体取自规则画像，条件只携带自身字段。
func buildEventRules(count int) []EventRulePlan {
	if count > len(demoEventRuleProfiles) {
		count = len(demoEventRuleProfiles)
	}
	rules := make([]EventRulePlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoEventRuleProfiles[i]
		conditions := make([]EventConditionPlan, 0, len(profile.Conditions))
		for _, condition := range profile.Conditions {
			conditions = append(conditions, EventConditionPlan{
				Name:        clip(condition.Name, columnShortDescMax),
				Window:      condition.Window,
				Threshold:   condition.Threshold,
				Expression:  clip(condition.Expression, 1024),
				Enabled:     true,
				Description: clip(condition.Description, columnShortDescMax),
			})
		}
		rules = append(rules, EventRulePlan{
			Name:              clip(profile.Name, columnShortDescMax),
			Description:       clip(profile.Description, columnShortDescMax),
			Enabled:           true,
			MatchAll:          profile.MatchAll,
			SuppressWindow:    profile.SuppressWindow,
			TargetGroupName:   clip(profile.TargetGroupName, columnNameMax),
			Model:             models.TaggableModelKeyHttpTransport,
			Dimension:         models.Dimension(clip(profile.Dimension, columnNameMax)),
			Item:              clip(profile.Item, columnShortDescMax),
			SubdivideClientID: profile.SubdivideClientID,
			SubdivideUserID:   profile.SubdivideUserID,
			Conditions:        conditions,
		})
	}
	return rules
}

// buildEventRecords 构造事件记录，覆盖四种状态。
func buildEventRecords(count int, rules []EventRulePlan) []EventRecordPlan {
	if len(rules) == 0 || count <= 0 {
		return nil
	}
	step := httpHorizon / time.Duration(count)
	records := make([]EventRecordPlan, 0, count)
	for i := 0; i < count; i++ {
		rule := rules[i%len(rules)]
		status := eventRecordStatus(i)
		first := i % len(rule.Conditions)
		hits := []EventHitPlan{{ConditionIndex: first, Count: eventHitCount(rule.Conditions[first], status, i)}}
		if len(rule.Conditions) > 1 && i%3 == 0 {
			second := (first + 1) % len(rule.Conditions)
			hits = append(hits, EventHitPlan{ConditionIndex: second, Count: eventHitCount(rule.Conditions[second], status, i)})
		}
		records = append(records, EventRecordPlan{
			RuleIndex:      i % len(rules),
			Status:         status,
			DetectedOffset: time.Duration(i+1) * step,
			Hits:           hits,
		})
	}
	return records
}

// eventRecordStatus 按固定比例分配事件状态：约 50% 告警中、30% 已关闭、10% 待处理、10% 已抑制。
func eventRecordStatus(index int) models.AlertStatus {
	switch index % 20 {
	case 10, 11, 12, 13, 14, 15:
		return models.EventStatusClosed
	case 16, 17:
		return models.EventStatusPending
	case 18, 19:
		return models.EventStatusSuppressed
	default:
		return models.EventStatusAlerting
	}
}

// eventHitCount 计算命中次数：非抑制状态需达到阈值以上，抑制状态可低于阈值。
func eventHitCount(condition EventConditionPlan, status models.AlertStatus, index int) int64 {
	if status == models.EventStatusSuppressed {
		if condition.Threshold <= 1 {
			return 0
		}
		return int64(condition.Threshold - 1)
	}
	return int64(condition.Threshold + 1 + index%10)
}

// demoNotificationPayload 通知负载快照的结构。
type demoNotificationPayload struct {
	Event    string `json:"event"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Target   string `json:"target"`
	Channel  string `json:"channel"`
	HitCount int64  `json:"hitCount"`
	Summary  string `json:"summary"`
}

// buildNotificationRecords 构造通知记录，状态比例约为 70% success、15% failed、15% pending。
func buildNotificationRecords(count int, channels []ChannelPlan, targets []TargetPlan, records []EventRecordPlan) ([]NotificationRecordPlan, error) {
	if len(channels) == 0 || len(targets) == 0 || count <= 0 {
		return nil, nil
	}
	channelTypes := make(map[string]string, len(channels))
	for _, channel := range channels {
		channelTypes[channel.Name] = channel.Type
	}
	step := httpHorizon / time.Duration(count)
	out := make([]NotificationRecordPlan, 0, count)
	for i := 0; i < count; i++ {
		target := targets[i%len(targets)]
		channelType := channelTypes[target.ChannelName]
		status := notificationStatus(i)
		eventIndex := -1
		if len(records) > 0 && i%13 != 0 {
			eventIndex = i % len(records)
		}
		hitCount := int64(0)
		title := target.Name
		if eventIndex >= 0 {
			title = string(records[eventIndex].Status)
			for _, hit := range records[eventIndex].Hits {
				hitCount += hit.Count
			}
		}
		payload, err := json.Marshal(demoNotificationPayload{
			Event:    "tag_event_record",
			Title:    clip(fmt.Sprintf("安全事件通知：%s", target.Name), columnNameMax),
			Status:   title,
			Target:   target.Name,
			Channel:  target.ChannelName,
			HitCount: hitCount,
			Summary:  clip("演示数据：该记录由演练脚本生成，仅用于展示通知投递状态", columnShortDescMax),
		})
		if err != nil {
			return nil, errors.WithStack(err)
		}
		created := time.Duration(i+1) * step
		var notified time.Duration
		messageID := ""
		errText := ""
		switch status {
		case "success":
			if created > time.Minute {
				notified = created - time.Minute
			} else {
				notified = created / 2
			}
			if channelType == "email" {
				digest := strings.ReplaceAll(serializer.NewHexUUIDv4().String(), "-", "")
				messageID = fmt.Sprintf("<demo-%s@example.com>", digest[:12])
			}
		case "failed":
			errText = notificationFailureReason(i)
		}
		out = append(out, NotificationRecordPlan{
			EventRecordIndex: eventIndex,
			TargetName:       target.Name,
			ChannelName:      target.ChannelName,
			ChannelType:      channelType,
			Status:           status,
			Err:              errText,
			MessageID:        messageID,
			Payload:          string(payload),
			CreatedOffset:    created,
			NotifiedOffset:   notified,
		})
	}
	return out, nil
}

// notificationStatus 按固定比例分配通知状态：约 70% 成功、15% 失败、15% 待发送。
func notificationStatus(index int) models.NotificationRecordStatus {
	switch index % 20 {
	case 14, 15, 16:
		return models.RecordStatusFailed
	case 17, 18, 19:
		return models.RecordStatusPending
	default:
		return models.RecordStatusSuccess
	}
}

// notificationFailureReason 返回失败通知的中英文错误原因。
func notificationFailureReason(index int) string {
	switch index % 3 {
	case 0:
		return "smtp: 550 mailbox unavailable（收件人邮箱不存在）"
	case 1:
		return "webhook: receiver returned 503 Service Unavailable"
	default:
		return "smtp: authentication failed（SMTP 认证失败，请检查账号密码）"
	}
}

// ---------- 技能、知识库与 AI ----------

// buildSkills 构造自定义技能。
func buildSkills(count int) []SkillPlan {
	if count > len(demoSkillProfiles) {
		count = len(demoSkillProfiles)
	}
	skills := make([]SkillPlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoSkillProfiles[i]
		skills = append(skills, SkillPlan{
			Name:            profile.Name,
			Description:     clip(profile.Description, columnShortDescMax),
			Content:         profile.Content,
			Enabled:         true,
			PeriodicCapable: profile.PeriodicCapable,
		})
	}
	return skills
}

// buildAIDocs 构造知识库文档。
func buildAIDocs(count int) []AIDocPlan {
	if count > len(demoKnowledgeDocs) {
		count = len(demoKnowledgeDocs)
	}
	docs := make([]AIDocPlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoKnowledgeDocs[i]
		docs = append(docs, AIDocPlan{
			Title:          clip(profile.Title, columnNameMax),
			Content:        profile.Content,
			UseCount:       1 + i%7,
			LastUsedOffset: time.Duration(i+1) * 3 * time.Hour,
		})
	}
	return docs
}

// buildAISessions 构造 AI 会话：每会话 4~8 条消息，用户与助手交替。
func buildAISessions(count, userCount int) ([]AISessionPlan, error) {
	if userCount == 0 {
		return nil, errors.New("demo data has no users, cannot build AI sessions")
	}
	sessions := make([]AISessionPlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoSessionProfiles[i%len(demoSessionProfiles)]
		pairs := 2 + i%3 // 2~4 轮对话，对应 4~8 条消息
		if pairs > len(profile.Messages) {
			pairs = len(profile.Messages)
		}
		sessionStart := time.Duration(i+1) * 6 * time.Hour
		messages := make([]AIMessagePlan, 0, pairs*2)
		for j := 0; j < pairs; j++ {
			question := profile.Messages[j][0]
			answer := profile.Messages[j][1]
			messages = append(messages,
				AIMessagePlan{
					Role:          "user",
					Content:       question,
					Tokens:        estimateTokens(question),
					CreatedOffset: sessionStart - time.Duration(j*2)*time.Minute,
				},
				AIMessagePlan{
					Role:          "assistant",
					Content:       answer,
					Tokens:        estimateTokens(answer),
					ElapsedMs:     420 + int64(i*37+j*53),
					CreatedOffset: sessionStart - time.Duration(j*2+1)*time.Minute,
				},
			)
		}
		sessions = append(sessions, AISessionPlan{
			Title:     clip(profile.Title, columnNameMax),
			UserIndex: (i + 1) % userCount,
			Messages:  messages,
		})
	}
	return sessions, nil
}

// estimateTokens 粗略估算文本的 token 数：中文按约两 token 每字计算。
func estimateTokens(text string) int {
	tokens := utf8.RuneCountInString(text) * 2
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}

// buildAIMemories 构造 AI 长期记忆：每会话 1~2 条。
func buildAIMemories(sessions []AISessionPlan) []AIMemoryPlan {
	memories := make([]AIMemoryPlan, 0, len(sessions)*2)
	for i := range sessions {
		count := 1
		if i%2 == 1 {
			count = 2
		}
		for j := 0; j < count; j++ {
			profile := demoMemoryProfiles[(i+j)%len(demoMemoryProfiles)]
			memories = append(memories, AIMemoryPlan{
				SessionIndex:  i,
				Kind:          profile.Kind,
				Title:         clip(profile.Title, columnNameMax),
				Content:       clip(profile.Content, columnDescMax),
				CreatedOffset: time.Duration(i+1)*6*time.Hour + time.Duration(j)*time.Minute,
			})
		}
	}
	return memories
}

// buildPeriodicPlans 构造周期计划，一律默认不启用。
func buildPeriodicPlans(count int) []PeriodicPlanPlan {
	if count > len(demoPeriodicPlanProfiles) {
		count = len(demoPeriodicPlanProfiles)
	}
	plans := make([]PeriodicPlanPlan, 0, count)
	for i := 0; i < count; i++ {
		profile := demoPeriodicPlanProfiles[i]
		plans = append(plans, PeriodicPlanPlan{
			Name:            clip(profile.Name, columnNameMax),
			Description:     clip(profile.Description, columnShortDescMax),
			Cron:            profile.Cron,
			SkillName:       profile.SkillName,
			InputValuesJSON: profile.InputValuesJSON,
			Enabled:         false,
			RetentionDays:   profile.RetentionDays,
			NextRunOffset:   time.Duration(i+1) * 90 * time.Minute,
		})
	}
	return plans
}

// ---------- 流量样例 ----------

// demoTimestamps 生成按时间升序排列的采集时间：最近 72 小时内、按小时非均匀分布（工作时段更密集）。
func demoTimestamps(rng *rand.Rand, now time.Time, count int) []time.Time {
	const hours = 72
	starts := make([]time.Time, 0, hours)
	weights := make([]int, 0, hours)
	base := now.UTC().Add(-httpHorizon).Truncate(time.Hour)
	total := 0
	for h := 0; h < hours; h++ {
		at := base.Add(time.Duration(h) * time.Hour)
		weight := 1
		switch hour := at.Hour(); {
		case hour >= 9 && hour <= 18:
			weight = 9
		case hour >= 19 && hour <= 22:
			weight = 4
		case hour >= 7 && hour < 9:
			weight = 3
		}
		starts = append(starts, at)
		weights = append(weights, weight)
		total += weight
	}
	timestamps := make([]time.Time, count)
	for i := 0; i < count; i++ {
		pick := rng.Intn(total)
		var chosen time.Time
		for idx, weight := range weights {
			if pick < weight {
				chosen = starts[idx]
				break
			}
			pick -= weight
		}
		timestamps[i] = chosen.Add(time.Duration(rng.Intn(3600)) * time.Second)
	}
	sort.SliceStable(timestamps, func(i, j int) bool { return timestamps[i].Before(timestamps[j]) })
	return timestamps
}

// buildHTTPTransports 构造 HTTP 传输样例，字段严格自洽。
func buildHTTPTransports(count int, tenant string, capturers []CapturerPlan, tagNames []string, rng *rand.Rand, now time.Time) ([]*network.HttpTransport, error) {
	if len(capturers) == 0 {
		return nil, errors.New("demo data has no capturers, cannot build HTTP transport samples")
	}
	sessions := make([]serializer.HexUUID, len(capturers))
	for i, capturer := range capturers {
		id, err := serializer.HexUUIDv4FromString(capturer.SessionID)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		sessions[i] = id
	}
	timestamps := demoTimestamps(rng, now, count)
	// API 树的学习窗口是「上一整点小时」，只有落在该窗口内的流量会被学进树。
	// 因此最近一批样例固定放进该窗口，且逐个覆盖全部端点（每个 host+path+method+status
	// 组合至少一条）：否则演示租户的端点在树里不存在，流量识别与 API 维度标签统计都会为空。
	hourStart := now.UTC().Truncate(time.Hour)
	recentCount := len(demoEndpoints)
	if recentCount > count {
		recentCount = count
	}
	rows := make([]*network.HttpTransport, 0, count)
	for i := 0; i < count; i++ {
		var endpoint demoEndpointProfile
		var timestamp time.Time
		if i < recentCount {
			endpoint = demoEndpoints[i]
			timestamp = hourStart.Add(-time.Duration(1+rng.Intn(55)) * time.Minute)
		} else {
			endpoint = demoEndpoints[rng.Intn(len(demoEndpoints))]
			timestamp = timestamps[i]
		}
		host := endpoint.Host
		if host == "" {
			return nil, errors.Newf("demo endpoint %d is missing a host name", i)
		}
		scheme := endpoint.Scheme
		if scheme == "" {
			scheme = base.SchemeHTTPS
		}
		port := 443
		if scheme == base.SchemeHTTP {
			port = 80
			if i%3 == 0 {
				port = 8080
			}
		}
		urlHost := host
		if port != 443 && port != 80 {
			urlHost = fmt.Sprintf("%s:%d", host, port)
		}
		rawURL := fmt.Sprintf("%s://%s%s", scheme, urlHost, endpoint.Path)

		ipv6 := rng.Intn(100) < 12
		var clientIPText, serverIPText string
		ipVersion := layers.IPProtocolIPv4
		if ipv6 {
			clientIPText = randomIPv6Client(rng)
			serverIPText = randomIPv6Server(rng)
			ipVersion = layers.IPProtocolIPv6
		} else {
			clientIPText = randomPrivateIPv4(rng)
			serverIPText = randomDocumentIPv4(rng)
		}
		clientIP, err := serializer.NewIPAddr(clientIPText)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		serverIP, err := serializer.NewIPAddr(serverIPText)
		if err != nil {
			return nil, errors.WithStack(err)
		}

		tags := selectHTTPTags(rng, endpoint.Tags, tagNames)
		userAgent := chooseUserAgent(rng, tags)
		clientPort := layers.TCPPort(32768 + rng.Intn(28231))
		serverPort := layers.TCPPort(port)
		traceID := serializer.NewHexUUIDv4()

		reqDuration := float64(1 + rng.Intn(30))
		ttfb := reqDuration + float64(5+rng.Intn(400))
		rspDuration := float64(2 + rng.Intn(200))
		duration := ttfb + rspDuration

		ingestDelay := time.Duration(1+rng.Intn(90)) * time.Second
		createdAt := timestamp.Add(ingestDelay)
		if createdAt.After(now) {
			// 最近一批样例贴近整点，入库延迟可能越过当前时刻，此时回落为采集时间
			createdAt = timestamp
		}

		clientSig := demoClientSignatures[rng.Intn(len(demoClientSignatures))]
		serverSig := demoServerSignatures[rng.Intn(len(demoServerSignatures))]
		clientOS := demoClientOSs[rng.Intn(len(demoClientOSs))]
		serverOS := demoServerOSs[rng.Intn(len(demoServerOSs))]
		statusText := demoStatusTexts[endpoint.Status]
		if statusText == "" {
			statusText = "OK"
		}
		version := models.HTTPVersion11
		if rng.Intn(100) < 30 {
			version = models.HTTPVersion2
		}
		requestID := serializer.NewHexUUIDv4().String()
		traceHex := strings.ReplaceAll(traceID.String(), "-", "")

		reqBytes := uint64(640 + rng.Intn(900))
		rspBytes := uint64(420 + rng.Intn(1800))
		if endpoint.ContentType == "" {
			rspBytes = 180
		}

		row := &network.HttpTransport{
			RowMeta: network.RowMeta{ID: serializer.NewHexUUIDv4()},
			BaseMeta: network.BaseMeta{
				Tenant:    tenant,
				Capture:   capturers[i%len(capturers)].Name,
				Version:   capturers[i%len(capturers)].Version,
				SessionID: sessions[i%len(capturers)],
			},
			TimestampMeta: network.TimestampMeta{Timestamp: timestamp, CreatedAt: createdAt},
			TraceMeta:     network.TraceMeta{TraceID: traceID},
			HttpBase: network.HttpBase{
				ClientIP:    *clientIP,
				ClientPort:  clientPort,
				ClientISN:   rng.Uint32(),
				ServerIP:    *serverIP,
				ServerPort:  serverPort,
				ServerISN:   rng.Uint32(),
				IPVersion:   ipVersion,
				HttpVersion: version,
				StreamIndex: uint32(i % 4),
				TCPStreamID: network.TCPStreamID(net.IP(*clientIP), net.IP(*serverIP), clientPort, serverPort),
			},
			TcpFingerprint: network.TcpFingerprint{
				ClientOS:          clientOS,
				ClientOSQuality:   0.62 + float64(rng.Intn(30))/100,
				ClientSig:         clientSig,
				ServerOS:          serverOS,
				ServerOSQuality:   0.66 + float64(rng.Intn(28))/100,
				ServerSig:         serverSig,
				MTU:               1460,
				HandshakeCaptured: true,
			},
			HttpURI: network.HttpURI{
				URL:      rawURL,
				Scheme:   scheme,
				Host:     host,
				Path:     endpoint.Path,
				FileExt:  pathFileExt(endpoint.Path),
				Queries:  datatypes.JSON("{}"),
				Fragment: "",
			},
			HttpResponseLine: network.HttpResponseLine{
				RspStatusCode:  uint16(endpoint.Status),
				RspStatusText:  statusText,
				RspHttpVersion: version,
			},
			HttpTiming: network.HttpTiming{
				RequestTimestamp: timestamp,
				ReqDurationMs:    reqDuration,
				RspDurationMs:    rspDuration,
				TTFBMs:           ttfb,
				DurationMs:       duration,
				TimingValid:      true,
			},
			HttpRequestBody: network.HttpRequestBody{
				Method:        models.HTTPMethod(endpoint.Method),
				ReqBody:       serializer.NewS3Crypto(""),
				ReqBodyHash:   serializer.NewHashDigest(""),
				ReqBodyLength: 0,
			},
			HttpRequestHeaders: network.HttpRequestHeaders{
				ReqHdrAccept:         base.MediaTypeJSON,
				ReqHdrAcceptEncoding: "gzip, br",
				ReqHdrAcceptLanguage: "zh-CN,zh;q=0.9,en;q=0.8",
				ReqHdrConnection:     "keep-alive",
				ReqHdrHost:           urlHost,
				ReqHdrUserAgent:      userAgent.UA,
				ReqHdrXRequestID:     requestID,
				ReqHdrXRealIP:        clientIPText,
				ReqHdrXForwardedFor:  clientIPText,
				ReqHdrTraceparent:    fmt.Sprintf("00-%s-%s-01", traceHex, traceHex[:16]),
				ReqHdrSecFetchSite:   "same-origin",
				ReqHdrSecFetchMode:   "cors",
				ReqHdrSecFetchDest:   "empty",
			},
			HttpResponseBody: network.HttpResponseBody{
				RspBody:       serializer.NewS3Crypto(""),
				RspBodyHash:   serializer.NewHashDigest(""),
				RspBodyLength: 0,
			},
			HttpResponseHeaders: network.HttpResponseHeaders{
				RspHdrContentType:             endpoint.ContentType,
				RspHdrContentEncoding:         "gzip",
				RspHdrDate:                    timestamp.Format(time.RFC1123),
				RspHdrServer:                  endpoint.Server,
				RspHdrXRequestID:              requestID,
				RspHdrCacheControl:            "no-store",
				RspHdrStrictTransportSecurity: "max-age=31536000; includeSubDomains",
				RspHdrXContentTypeOptions:     "nosniff",
				RspHdrXFrameOptions:           "DENY",
			},
			HttpFingerprint: network.HttpFingerprint{
				Browser:        userAgent.Browser,
				BrowserQuality: 0.7 + float64(rng.Intn(25))/100,
				Server:         endpoint.Server,
				ServerQuality:  0.75,
				Language:       "zh-Hans",
				DeviceGuess:    userAgent.Device,
			},
			// 标识列带非空 CHECK：演示数据不模拟身份规则提取，统一按匿名标识落库
			IdentityMeta: network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
			AppTailer: network.AppTailer{
				ClientConsumed:           reqBytes,
				ClientStartPayloadOffset: 0,
				ClientEndPayloadOffset:   reqBytes,
				ClientStartTimestamp:     timestamp,
				ClientEndTimestamp:       timestamp.Add(time.Duration(reqDuration * float64(time.Millisecond))),
				ServerConsumed:           rspBytes,
				ServerStartPayloadOffset: 0,
				ServerEndPayloadOffset:   rspBytes,
				ServerStartTimestamp:     timestamp.Add(time.Duration(reqDuration * float64(time.Millisecond))),
				ServerEndTimestamp:       timestamp.Add(time.Duration(duration * float64(time.Millisecond))),
			},
			TagsMeta: network.TagsMeta{Tags: tags},
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// buildHTTP2Transports 构造明文 HTTP/2（h2c）流样例。
//
// 采集链路只解码明文 h2，因此 scheme 固定为 http、服务端端口取 80 或 8080，
// authority 在非默认端口时携带端口。一条流一行，连接级字段冗余到行上；
// 头/尾按 h2 语义以「名称 → 取值数组」JSON 对象加密存储（复用 network.NewHttp2Headers，
// 与线上解析器同源）；时序取请求/响应方向帧级首末时刻，耗时由 network.NewHttp2Timing 推导。
func buildHTTP2Transports(count int, tenant string, capturers []CapturerPlan, tagNames []string, rng *rand.Rand, now time.Time) ([]*network.Http2Transport, error) {
	if len(capturers) == 0 {
		return nil, errors.New("demo data has no capturers, cannot build HTTP/2 transport samples")
	}
	sessions := make([]serializer.HexUUID, len(capturers))
	for i, capturer := range capturers {
		id, err := serializer.HexUUIDv4FromString(capturer.SessionID)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		sessions[i] = id
	}
	timestamps := demoTimestamps(rng, now, count)
	millis := func(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

	rows := make([]*network.Http2Transport, 0, count)
	for i := 0; i < count; i++ {
		endpoint := demoEndpoints[rng.Intn(len(demoEndpoints))]
		timestamp := timestamps[i]

		// h2c 为明文协议：端口取 80/8080，非默认端口写入 authority。
		port := 8080
		if i%4 == 0 {
			port = 80
		}
		authority := endpoint.Host
		if port != 80 {
			authority = fmt.Sprintf("%s:%d", endpoint.Host, port)
		}
		rawURL := fmt.Sprintf("%s://%s%s", base.SchemeHTTP, authority, endpoint.Path)

		ipv6 := rng.Intn(100) < 10
		var clientIPText, serverIPText string
		ipVersion := layers.IPProtocolIPv4
		if ipv6 {
			clientIPText = randomIPv6Client(rng)
			serverIPText = randomIPv6Server(rng)
			ipVersion = layers.IPProtocolIPv6
		} else {
			clientIPText = randomPrivateIPv4(rng)
			serverIPText = randomDocumentIPv4(rng)
		}
		clientIP, err := serializer.NewIPAddr(clientIPText)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		serverIP, err := serializer.NewIPAddr(serverIPText)
		if err != nil {
			return nil, errors.WithStack(err)
		}

		tags := selectHTTPTags(rng, endpoint.Tags, tagNames)
		userAgent := chooseUserAgent(rng, tags)
		clientPort := layers.TCPPort(32768 + rng.Intn(28231))
		serverPort := layers.TCPPort(port)
		traceID := serializer.NewHexUUIDv4()
		requestID := serializer.NewHexUUIDv4().String()
		traceHex := strings.ReplaceAll(traceID.String(), "-", "")

		reqDuration := float64(1 + rng.Intn(18))
		gap := float64(5 + rng.Intn(320))
		rspDuration := float64(2 + rng.Intn(160))
		reqStart := timestamp
		reqEnd := reqStart.Add(millis(reqDuration))
		rspStart := reqEnd.Add(millis(gap))
		rspEnd := rspStart.Add(millis(rspDuration))

		ingestDelay := time.Duration(1+rng.Intn(60)) * time.Second
		createdAt := timestamp.Add(ingestDelay)
		if createdAt.After(now) {
			createdAt = timestamp
		}

		method := models.HTTPMethod(endpoint.Method)
		hasReqBody := method == models.HTTPMethodPost || method == models.HTTPMethodPut || method == models.HTTPMethodPatch
		var reqBodyLength, rspBodyLength int64
		if hasReqBody {
			reqBodyLength = int64(120 + rng.Intn(900))
		}
		if endpoint.ContentType != "" {
			rspBodyLength = int64(320 + rng.Intn(1700))
		}

		reqHeaders := map[string][]string{
			"accept":          {base.MediaTypeJSON},
			"accept-encoding": {"gzip, br"},
			"accept-language": {"zh-CN,zh;q=0.9,en;q=0.8"},
			"user-agent":      {userAgent.UA},
			"x-request-id":    {requestID},
			"x-real-ip":       {clientIPText},
			"x-forwarded-for": {clientIPText},
			"traceparent":     {fmt.Sprintf("00-%s-%s-01", traceHex, traceHex[:16])},
		}
		if hasReqBody {
			reqHeaders["content-type"] = []string{base.MediaTypeJSON}
		}
		contentType := endpoint.ContentType
		if contentType == "" {
			contentType = "text/plain"
		}
		rspHeaders := map[string][]string{
			"content-type":           {contentType},
			"date":                   {timestamp.Format(time.RFC1123)},
			"server":                 {endpoint.Server},
			"cache-control":          {"no-store"},
			"x-content-type-options": {"nosniff"},
			"traceparent":            {fmt.Sprintf("00-%s-%s-01", traceHex, traceHex[:16])},
		}

		dataFrames := uint32(0)
		if hasReqBody {
			dataFrames++
		}
		if rspBodyLength > 0 {
			dataFrames++
		}
		frameCount := 3 + dataFrames + uint32(rng.Intn(3))

		row := &network.Http2Transport{
			RowMeta: network.RowMeta{ID: serializer.NewHexUUIDv4()},
			BaseMeta: network.BaseMeta{
				Tenant:    tenant,
				Capture:   capturers[i%len(capturers)].Name,
				Version:   capturers[i%len(capturers)].Version,
				SessionID: sessions[i%len(capturers)],
			},
			TimestampMeta: network.TimestampMeta{Timestamp: timestamp, CreatedAt: createdAt},
			TraceMeta:     network.TraceMeta{TraceID: traceID},
			Http2Connection: network.Http2Connection{
				ClientIP:    *clientIP,
				ClientPort:  clientPort,
				ClientISN:   rng.Uint32(),
				ServerIP:    *serverIP,
				ServerPort:  serverPort,
				ServerISN:   rng.Uint32(),
				IPVersion:   ipVersion,
				TCPStreamID: network.TCPStreamID(net.IP(*clientIP), net.IP(*serverIP), clientPort, serverPort),
			},
			Http2Stream: network.Http2Stream{
				// 客户端发起的流为奇数；同一连接内按序号递增取 1/3/5...
				StreamID:     uint32(2*(i%9) + 1),
				Weight:       16,
				ReqEndStream: true,
				RspEndStream: true,
			},
			Http2Request: network.Http2Request{
				Method:      models.HTTPMethod(endpoint.Method),
				Scheme:      base.SchemeHTTP,
				Authority:   authority,
				Path:        endpoint.Path,
				URL:         rawURL,
				Queries:     datatypes.JSON("{}"),
				FileExt:     pathFileExt(endpoint.Path),
				ReqHeaders:  network.NewHttp2Headers(reqHeaders),
				ReqTrailers: network.NewHttp2Headers(nil),
				Http2RequestBody: network.Http2RequestBody{
					ReqBodyLength:    reqBodyLength,
					ReqBodyTruncated: false,
					ReqBodySkipped:   reqBodyLength > 0,
				},
			},
			Http2Response: network.Http2Response{
				RspStatusCode: uint16(endpoint.Status),
				RspHeaders:    network.NewHttp2Headers(rspHeaders),
				RspTrailers:   network.NewHttp2Headers(nil),
				Http2ResponseBody: network.Http2ResponseBody{
					RspBodyLength:    rspBodyLength,
					RspBodyTruncated: false,
					RspBodySkipped:   rspBodyLength > 0,
				},
			},
			Http2Timing: network.NewHttp2Timing(reqStart, reqEnd, rspStart, rspEnd, true),
			Http2FrameStats: network.Http2FrameStats{
				FrameCount:       frameCount,
				DataFrameCount:   dataFrames,
				HeaderBlockCount: 2,
				ClientSettings: network.NewHttp2Settings(map[string][]uint32{
					"HEADER_TABLE_SIZE":    {4096},
					"ENABLE_PUSH":          {0},
					"INITIAL_WINDOW_SIZE":  {65535},
					"MAX_HEADER_LIST_SIZE": {262144},
				}),
				ServerSettings: network.NewHttp2Settings(map[string][]uint32{
					"HEADER_TABLE_SIZE":      {4096},
					"INITIAL_WINDOW_SIZE":    {65535},
					"MAX_CONCURRENT_STREAMS": {100},
				}),
			},
			// 标识列带非空 CHECK：演示数据不模拟身份规则提取，统一按匿名标识落库
			IdentityMeta: network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
			TcpFingerprint: network.TcpFingerprint{
				ClientOS:          demoClientOSs[rng.Intn(len(demoClientOSs))],
				ClientOSQuality:   0.62 + float64(rng.Intn(30))/100,
				ClientSig:         demoClientSignatures[rng.Intn(len(demoClientSignatures))],
				ServerOS:          demoServerOSs[rng.Intn(len(demoServerOSs))],
				ServerOSQuality:   0.66 + float64(rng.Intn(28))/100,
				ServerSig:         demoServerSignatures[rng.Intn(len(demoServerSignatures))],
				MTU:               1460,
				HandshakeCaptured: true,
			},
			HttpFingerprint: network.HttpFingerprint{
				Browser:        userAgent.Browser,
				BrowserQuality: 0.7 + float64(rng.Intn(25))/100,
				Server:         endpoint.Server,
				ServerQuality:  0.75,
				Language:       "zh-Hans",
				DeviceGuess:    userAgent.Device,
			},
			TagsMeta: network.TagsMeta{Tags: tags},
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// selectHTTPTags 选中本条流量的标签：优先使用端点天然关联的标签，保证 1~4 个、去重且有序。
func selectHTTPTags(rng *rand.Rand, endpointTags, tagNames []string) []string {
	allowed := make(map[string]struct{}, len(tagNames))
	for _, name := range tagNames {
		allowed[name] = struct{}{}
	}
	selected := make([]string, 0, httpMaxTags)
	seen := make(map[string]struct{}, httpMaxTags)
	for _, name := range endpointTags {
		if _, ok := allowed[name]; !ok {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		selected = append(selected, name)
		if len(selected) >= httpMaxTags {
			break
		}
	}
	if len(selected) == 0 && len(tagNames) > 0 {
		name := tagNames[rng.Intn(len(tagNames))]
		seen[name] = struct{}{}
		selected = append(selected, name)
	}
	sort.Strings(selected)
	return selected
}

// chooseUserAgent 依据标签选择 User-Agent：命中扫描器类标签时使用扫描器 UA。
func chooseUserAgent(rng *rand.Rand, tags []string) demoUserAgentProfile {
	scanner := false
	for _, name := range tags {
		if name == "扫描器探测" || name == "敏感路径访问" {
			scanner = true
			break
		}
	}
	if scanner {
		return demoScannerUserAgents[rng.Intn(len(demoScannerUserAgents))]
	}
	return demoBrowserUserAgents[rng.Intn(len(demoBrowserUserAgents))]
}

// pathFileExt 提取路径的文件扩展名（不含点号、统一小写），无扩展名时返回空串。
func pathFileExt(path string) string {
	last := path
	if idx := strings.LastIndex(last, "/"); idx >= 0 {
		last = last[idx+1:]
	}
	dot := strings.LastIndex(last, ".")
	if dot <= 0 || dot == len(last)-1 {
		return ""
	}
	ext := last[dot+1:]
	for _, r := range ext {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return strings.ToLower(ext)
}

// randomPrivateIPv4 生成一个私网 IPv4 地址（10/8、172.16/12、192.168/16）。
func randomPrivateIPv4(rng *rand.Rand) string {
	switch rng.Intn(3) {
	case 0:
		return fmt.Sprintf("10.%d.%d.%d", rng.Intn(255), rng.Intn(255), 1+rng.Intn(254))
	case 1:
		return fmt.Sprintf("172.%d.%d.%d", 16+rng.Intn(16), rng.Intn(255), 1+rng.Intn(254))
	default:
		return fmt.Sprintf("192.168.%d.%d", rng.Intn(255), 1+rng.Intn(254))
	}
}

// randomDocumentIPv4 生成一个文档示例地址（TEST-NET-1/2/3）。
func randomDocumentIPv4(rng *rand.Rand) string {
	switch rng.Intn(3) {
	case 0:
		return fmt.Sprintf("203.0.113.%d", 1+rng.Intn(254))
	case 1:
		return fmt.Sprintf("198.51.100.%d", 1+rng.Intn(254))
	default:
		return fmt.Sprintf("192.0.2.%d", 1+rng.Intn(254))
	}
}

// randomIPv6Client 生成一个 IPv6 客户端地址（ULA 网段）。
func randomIPv6Client(rng *rand.Rand) string {
	return fmt.Sprintf("fd00:%x:%x::%x", rng.Intn(65535), rng.Intn(65535), 1+rng.Intn(65534))
}

// randomIPv6Server 生成一个 IPv6 服务端地址（2001:db8::/32 文档网段）。
func randomIPv6Server(rng *rand.Rand) string {
	return fmt.Sprintf("2001:db8:%x::%x", rng.Intn(65535), 1+rng.Intn(65534))
}

// buildTCPTransports 构造 TCP 报文样例：复用 HTTP 记录的地址与端口。
// TCP 明细表（packet_ipv4_tcps）的 TTL 为 created_at + INTERVAL 24 HOUR DELETE，样例必须落在窗口内才可见，
// 故对超过 20 小时的历史时间做夹紧：来源 HTTP 记录不早于 now-20h 时沿用其时间以保持关联，
// 否则在最近 20 小时内重新生成替代时间。
func buildTCPTransports(count int, http []*network.HttpTransport, capturers []CapturerPlan, rng *rand.Rand, now time.Time) []*network.PacketIPv4TCP {
	now = now.UTC()
	freshFrom := now.Add(-tcpFreshWindow)
	candidates := make([]*network.HttpTransport, 0, len(http))
	for _, row := range http {
		if row.IPVersion == layers.IPProtocolIPv4 {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 || len(capturers) == 0 {
		return nil
	}
	rows := make([]*network.PacketIPv4TCP, 0, count)
	for i := 0; i < count; i++ {
		source := candidates[i%len(candidates)]
		capturer := capturers[i%len(capturers)]
		clientIP := net.IP(source.ClientIP).To4()
		serverIP := net.IP(source.ServerIP).To4()
		if clientIP == nil || serverIP == nil {
			continue
		}
		clientPort := source.ClientPort
		serverPort := source.ServerPort
		timestamp, createdAt := tcpSampleTime(source, rng, now, freshFrom)
		row := &network.PacketIPv4TCP{
			PacketIPv4: network.PacketIPv4{
				PacketLink: network.PacketLink{
					AsPacket: network.AsPacket{
						BaseMeta: network.BaseMeta{
							Tenant:    source.Tenant,
							Capture:   capturer.Name,
							Version:   capturer.Version,
							SessionID: source.SessionID,
						},
						LinkMeta:      network.LinkMeta{LinkType: layers.LinkTypeEthernet},
						TimestampMeta: network.TimestampMeta{Timestamp: timestamp, CreatedAt: createdAt},
						CaptureMeta:   network.CaptureMeta{CaptureLength: uint32(74 + rng.Intn(400))},
						PacketMeta:    network.PacketMeta{LayerStack: demoPacketLayerStack(layers.LayerTypeIPv4)},
					},
					RowMeta: network.RowMeta{ID: serializer.NewHexUUIDv4()},
				},
				LinkSlots: network.LinkSlots{Link1: randomMac(rng), Link2: randomMac(rng)},
				IPv4Headers: network.IPv4Headers{
					IPv4Version:    4,
					IPv4IHL:        5,
					IPv4TOS:        0,
					IPv4Length:     uint16(40 + rng.Intn(1200)),
					IPv4ID:         uint16(rng.Intn(65535)),
					IPv4Flags:      layers.IPv4DontFragment,
					IPv4FragOffset: 0,
					IPv4TTL:        64,
					IPv4IPProtocol: layers.IPProtocolTCP,
					IPv4Checksum:   uint16(rng.Intn(65535)),
					IPv4Src:        serializer.IPv4Addr(clientIP),
					IPv4Dst:        serializer.IPv4Addr(serverIP),
				},
			},
			TCPHeaders: network.TCPHeaders{
				TCPSrcPort:    clientPort,
				TCPDstPort:    serverPort,
				TCPSeq:        rng.Uint32(),
				TCPAck:        rng.Uint32(),
				TCPDataOffset: 8,
				TCPBitPSH:     true,
				TCPBitACK:     true,
				TCPWindow:     502,
				TCPChecksum:   uint16(rng.Intn(65535)),
			},
			PacketTCPFingerprint: network.PacketTCPFingerprint{
				OS:        source.ClientOS,
				OSQuality: source.ClientOSQuality,
				Sig:       source.ClientSig,
				MTU:       1460,
			},
			TCPStreamID: network.TCPStreamID(clientIP, serverIP, clientPort, serverPort),
		}
		rows = append(rows, row)
	}
	return rows
}

// tcpSampleTime 计算 TCP 样例的采集时间与入库时间。
//
// TCP 明细表的 TTL 为 created_at + INTERVAL 24 HOUR DELETE，样例早于窗口会在合并时
// 被删除而不可见，故把采集时间夹紧到 freshFrom 之后：来源 HTTP 记录仍在窗口内时沿用
// 其时间以保持关联，否则在最近 20 小时内重新生成；入库时间不早于采集时间且不晚于 now。
func tcpSampleTime(source *network.HttpTransport, rng *rand.Rand, now, freshFrom time.Time) (time.Time, time.Time) {
	timestamp := source.Timestamp.UTC()
	if timestamp.Before(freshFrom) {
		timestamp = now.Add(-time.Duration(1+rng.Intn(19)) * time.Hour).
			Add(time.Duration(rng.Intn(60)) * time.Minute).
			Add(time.Duration(rng.Intn(60)) * time.Second)
	}
	createdAt := timestamp
	if ingested := timestamp.Add(time.Duration(1+rng.Intn(90)) * time.Second); !ingested.After(now) {
		createdAt = ingested
	}
	return timestamp, createdAt
}

// buildTCP6Transports 构造 IPv6 TCP 报文样例：复用 HTTP 记录中的 IPv6 地址与端口，
// 时间处理与 IPv4 样例一致（同样夹紧在明细表 24 小时 TTL 窗口内）。
// 没有 IPv6 传输样例或采集器时返回 nil。
func buildTCP6Transports(count int, http []*network.HttpTransport, capturers []CapturerPlan, rng *rand.Rand, now time.Time) []*network.PacketIPv6TCP {
	now = now.UTC()
	freshFrom := now.Add(-tcpFreshWindow)
	candidates := make([]*network.HttpTransport, 0, len(http))
	for _, row := range http {
		if row.IPVersion == layers.IPProtocolIPv6 {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 || len(capturers) == 0 {
		return nil
	}
	rows := make([]*network.PacketIPv6TCP, 0, count)
	for i := 0; i < count; i++ {
		source := candidates[i%len(candidates)]
		capturer := capturers[i%len(capturers)]
		clientIP := net.IP(source.ClientIP).To16()
		serverIP := net.IP(source.ServerIP).To16()
		if clientIP == nil || serverIP == nil {
			continue
		}
		clientPort := source.ClientPort
		serverPort := source.ServerPort
		timestamp, createdAt := tcpSampleTime(source, rng, now, freshFrom)
		row := &network.PacketIPv6TCP{
			PacketIPv6: network.PacketIPv6{
				PacketLink: network.PacketLink{
					AsPacket: network.AsPacket{
						BaseMeta: network.BaseMeta{
							Tenant:    source.Tenant,
							Capture:   capturer.Name,
							Version:   capturer.Version,
							SessionID: source.SessionID,
						},
						LinkMeta:      network.LinkMeta{LinkType: layers.LinkTypeEthernet},
						TimestampMeta: network.TimestampMeta{Timestamp: timestamp, CreatedAt: createdAt},
						// IPv6 头部固定 40 字节，比 IPv4 的 20 字节多，抓取长度相应抬高
						CaptureMeta: network.CaptureMeta{CaptureLength: uint32(94 + rng.Intn(400))},
						PacketMeta:  network.PacketMeta{LayerStack: demoPacketLayerStack(layers.LayerTypeIPv6)},
					},
					RowMeta: network.RowMeta{ID: serializer.NewHexUUIDv4()},
				},
				LinkSlots: network.LinkSlots{Link1: randomMac(rng), Link2: randomMac(rng)},
				IPv6Headers: network.IPv6Headers{
					IPv6Base: network.IPv6Base{
						IPv6Version:      6,
						IPv6TrafficClass: 0,
						IPv6FlowLabel:    rng.Uint32() & 0xFFFFF,
						IPv6Length:       uint16(20 + rng.Intn(1200)),
						IPv6NextHeader:   layers.IPProtocolTCP,
						IPv6HopLimit:     64,
						IPv6Src:          serializer.IPv6Addr(clientIP),
						IPv6Dst:          serializer.IPv6Addr(serverIP),
					},
					IPv6LastHeader: layers.IPProtocolTCP,
				},
			},
			TCPHeaders: network.TCPHeaders{
				TCPSrcPort:    clientPort,
				TCPDstPort:    serverPort,
				TCPSeq:        rng.Uint32(),
				TCPAck:        rng.Uint32(),
				TCPDataOffset: 8,
				TCPBitPSH:     true,
				TCPBitACK:     true,
				TCPWindow:     502,
				TCPChecksum:   uint16(rng.Intn(65535)),
			},
			PacketTCPFingerprint: network.PacketTCPFingerprint{
				OS:        source.ClientOS,
				OSQuality: source.ClientOSQuality,
				Sig:       source.ClientSig,
				MTU:       1460,
			},
			TCPStreamID: network.TCPStreamID(clientIP, serverIP, clientPort, serverPort),
		}
		rows = append(rows, row)
	}
	return rows
}

// demoPacketLayerStack 构造 TCP 报文的协议层堆栈描述。
func demoPacketLayerStack(networkProto gopacket.LayerType) network.LayerStack {
	return network.LayerStack{
		&network.LayerInfo{Level: models.LayerLevelLink, Proto: layers.LayerTypeEthernet},
		&network.LayerInfo{Level: models.LayerLevelNetwork, Proto: networkProto},
		&network.LayerInfo{Level: models.LayerLevelTransport, Proto: layers.LayerTypeTCP},
	}
}

// randomMac 生成一个本地管理地址段的 MAC 字符串。
func randomMac(rng *rand.Rand) string {
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x",
		rng.Intn(256), rng.Intn(256), rng.Intn(256), rng.Intn(256), rng.Intn(256))
}

// TCP 会话样例的固定参数：单个段可承载的最大应用层字节数与双方接收窗口。
const (
	// stackMSS 单个 TCP 段可承载的最大应用层字节数。
	stackMSS = 1460
	// stackClientWindow / stackServerWindow 双方通告的接收窗口大小。
	stackClientWindow = 64240
	stackServerWindow = 65535
)

// stackTCPHeader 描述报文 TCP 头部中随报文变化的字段。
type stackTCPHeader struct {
	// seqNum / ackNum TCP 序号与确认号。
	seqNum uint32
	ackNum uint32
	// window 接收窗口。
	window uint16
	// dataOffset TCP 头部长度（32 位字数）。
	dataOffset uint8
	// syn / ackFlag / psh / fin 标志位。
	syn     bool
	ackFlag bool
	psh     bool
	fin     bool
	// options TCP 选项列表。
	options []map[string]any
}

// stackSegment 描述 TCP 会话中的单个报文，展开后对应 3~4 条协议栈记录。
type stackSegment struct {
	// cli2Srv 报文方向。
	cli2Srv bool
	// seq 该方向内的报文序号（从 0 开始）：前端按「方向 + seq」把记录分组为包。
	seq uint32
	// at 报文采集时间。
	at time.Time
	// payloadFrom / payloadTo 该报文在所属方向字节流中的载荷区间（空载荷时相等）。
	payloadFrom uint64
	payloadTo   uint64
	// tcp TCP 头部中随报文变化的字段。
	tcp stackTCPHeader
}

// stackRenderContext 汇总渲染一条传输的协议栈记录所需的固定字段。
type stackRenderContext struct {
	// ipv6 是否为 IPv6 传输。
	ipv6 bool
	// etherType 以太网类型（IPv4 / IPv6）。
	etherType uint16
	// networkProto 网络层协议类型（IPv4 / IPv6）。
	networkProto gopacket.LayerType
	// clientMac / serverMac 两端链路层地址，按方向互换。
	clientMac string
	serverMac string
	// flowLabel 该流的 IPv6 流标签（IPv4 忽略）。
	flowLabel uint32
}

// buildNetworkStacks 为每条 HTTP 传输构造一次完整的 TCP 会话协议栈记录。
//
// 传输详情页以 traceId 关联协议栈，并按「方向 + seq」把记录分组为包：两个方向各自从
// seq=0 连续编号，因此这里按真实抓包的顺序生成三次握手、请求/响应的数据分包与结束的
// FIN；每个报文展开为链路 / 网络 / 传输三层，数据报文再带应用层。载荷偏移与 HTTP 传输
// 的 AppTailer 完全一致，前端据此把包标记为请求包或响应包；头部字段名与 gopacket 的
// JSON 键一致（如 ipv4Src、bitSyn），详情页可逐字段可读化展示。
func buildNetworkStacks(http []*network.HttpTransport) ([]*network.NetworkStack, error) {
	stacks := make([]*network.NetworkStack, 0, len(http)*24)
	for _, source := range http {
		if source == nil {
			continue
		}
		rows, err := buildTransportStacks(source)
		if err != nil {
			return nil, err
		}
		stacks = append(stacks, rows...)
	}
	return stacks, nil
}

// buildTransportStacks 展开单条 HTTP 传输对应的全部协议栈记录。
func buildTransportStacks(t *network.HttpTransport) ([]*network.NetworkStack, error) {
	ipv6 := t.IPVersion == layers.IPProtocolIPv6
	etherType := uint16(layers.EthernetTypeIPv4)
	networkProto := gopacket.LayerType(layers.LayerTypeIPv4)
	if ipv6 {
		etherType = uint16(layers.EthernetTypeIPv6)
		networkProto = layers.LayerTypeIPv6
	}
	rc := stackRenderContext{
		ipv6:         ipv6,
		etherType:    etherType,
		networkProto: networkProto,
		clientMac:    randomMacFromSeed(t.TraceID.String(), 0),
		serverMac:    randomMacFromSeed(t.TraceID.String(), 1),
		flowLabel:    uint32(len(t.Path)*977) & 0xFFFFF,
	}

	// 载荷区间与时间锚点全部取自传输自身的 AppTailer，保证与 HTTP 明细自洽
	reqLen := t.ClientEndPayloadOffset - t.ClientStartPayloadOffset
	rspLen := t.ServerEndPayloadOffset - t.ServerStartPayloadOffset
	clientStart, clientEnd := t.ClientStartTimestamp, t.ClientEndTimestamp
	serverStart, serverEnd := t.ServerStartTimestamp, t.ServerEndTimestamp
	if clientEnd.Before(clientStart) {
		clientEnd = clientStart
	}
	if serverEnd.Before(serverStart) {
		serverEnd = serverStart
	}
	// 握手略早于请求数据，FIN 略晚于响应结束，时间线符合一次真实请求的先后顺序
	synAt := clientStart.Add(-2 * time.Millisecond)
	synAckAt := synAt.Add(time.Millisecond)
	ackAt := synAckAt.Add(time.Millisecond)
	finAt := serverEnd.Add(time.Millisecond)
	clientISN, serverISN := t.ClientISN, t.ServerISN

	reqChunks := splitStackPayload(reqLen)
	rspChunks := splitStackPayload(rspLen)
	segments := make([]stackSegment, 0, 6+len(reqChunks)+len(rspChunks))

	// 客户端方向：SYN → ACK → 请求数据分包 → FIN
	segments = append(segments,
		stackSegment{cli2Srv: true, seq: 0, at: synAt, tcp: stackTCPHeader{
			seqNum: clientISN, window: stackClientWindow, dataOffset: 11, syn: true,
			options: stackSYNOptions(),
		}},
		stackSegment{cli2Srv: true, seq: 1, at: ackAt, tcp: stackTCPHeader{
			seqNum: clientISN + 1, ackNum: serverISN + 1, window: stackClientWindow,
			dataOffset: 8, ackFlag: true, options: stackDataOptions(),
		}},
	)
	offset := uint64(0)
	for i, size := range reqChunks {
		segments = append(segments, stackSegment{
			cli2Srv: true, seq: uint32(2 + i),
			at:          spreadStackTime(clientStart, clientEnd, i, len(reqChunks)),
			payloadFrom: offset, payloadTo: offset + size,
			tcp: stackTCPHeader{
				seqNum: clientISN + 1 + uint32(offset), ackNum: serverISN + 1,
				window: stackClientWindow, dataOffset: 8, ackFlag: true, psh: true,
				options: stackDataOptions(),
			},
		})
		offset += size
	}
	segments = append(segments, stackSegment{
		cli2Srv: true, seq: uint32(2 + len(reqChunks)),
		at: finAt, payloadFrom: reqLen, payloadTo: reqLen,
		tcp: stackTCPHeader{
			seqNum: clientISN + 1 + uint32(reqLen), ackNum: serverISN + 1 + uint32(rspLen),
			window: stackClientWindow, dataOffset: 8, ackFlag: true, fin: true,
		},
	})

	// 服务端方向：SYN-ACK → 响应数据分包 → FIN
	segments = append(segments, stackSegment{cli2Srv: false, seq: 0, at: synAckAt, tcp: stackTCPHeader{
		seqNum: serverISN, ackNum: clientISN + 1, window: stackServerWindow,
		dataOffset: 11, syn: true, ackFlag: true, options: stackSYNOptions(),
	}})
	offset = 0
	for i, size := range rspChunks {
		segments = append(segments, stackSegment{
			cli2Srv: false, seq: uint32(1 + i),
			at:          spreadStackTime(serverStart, serverEnd, i, len(rspChunks)),
			payloadFrom: offset, payloadTo: offset + size,
			tcp: stackTCPHeader{
				seqNum: serverISN + 1 + uint32(offset), ackNum: clientISN + 1 + uint32(reqLen),
				window: stackServerWindow, dataOffset: 8, ackFlag: true, psh: true,
				options: stackDataOptions(),
			},
		})
		offset += size
	}
	segments = append(segments, stackSegment{
		cli2Srv: false, seq: uint32(1 + len(rspChunks)),
		at: finAt.Add(time.Millisecond), payloadFrom: rspLen, payloadTo: rspLen,
		tcp: stackTCPHeader{
			seqNum: serverISN + 1 + uint32(rspLen), ackNum: clientISN + 2 + uint32(reqLen),
			window: stackServerWindow, dataOffset: 8, ackFlag: true, fin: true,
		},
	})

	// 按采集时间排序，模拟抓包顺序（页面同样按时间升序展示）
	sort.SliceStable(segments, func(i, j int) bool { return segments[i].at.Before(segments[j].at) })
	return renderStackSegments(t, segments, rc)
}

// renderStackSegments 把报文展开为协议栈记录：链路 / 网络 / 传输三层，数据报文再加应用层。
func renderStackSegments(t *network.HttpTransport, segments []stackSegment, rc stackRenderContext) ([]*network.NetworkStack, error) {
	rows := make([]*network.NetworkStack, 0, len(segments)*4)
	ipID := uint16(len(t.Path)*13 + len(t.Host))
	for _, seg := range segments {
		srcMac, dstMac := rc.clientMac, rc.serverMac
		srcIP, dstIP := t.ClientIP.String(), t.ServerIP.String()
		srcPort, dstPort := uint16(t.ClientPort), uint16(t.ServerPort)
		// 服务端回包经过若干跳，TTL 略低于客户端的初始值，接近真实抓包
		ttl := uint8(64)
		if !seg.cli2Srv {
			srcMac, dstMac = rc.serverMac, rc.clientMac
			srcIP, dstIP = dstIP, srcIP
			srcPort, dstPort = dstPort, srcPort
			ttl = 57
		}
		payloadLen := seg.payloadTo - seg.payloadFrom
		ipPayloadLen := uint64(seg.tcp.dataOffset)*4 + payloadLen

		linkHeaders := map[string]any{
			"ethSrcMac": srcMac,
			"ethDstMac": dstMac,
			"ethType":   rc.etherType,
		}
		var networkHeaders map[string]any
		if rc.ipv6 {
			networkHeaders = map[string]any{
				"ipv6Version":      6,
				"ipv6TrafficClass": 0,
				"ipv6FlowLabel":    rc.flowLabel,
				"ipv6Length":       ipPayloadLen,
				"ipv6NextHeader":   uint8(layers.IPProtocolTCP),
				"ipv6HopLimit":     ttl,
				"ipv6Src":          srcIP,
				"ipv6Dst":          dstIP,
				"ipv6LastHeader":   uint8(layers.IPProtocolTCP),
			}
		} else {
			networkHeaders = map[string]any{
				"ipv4Version":    4,
				"ipv4Ihl":        5,
				"ipv4Tos":        0,
				"ipv4Length":     20 + ipPayloadLen,
				"ipv4ID":         ipID,
				"ipv4Flags":      uint8(layers.IPv4DontFragment),
				"ipv4FragOffset": uint16(0),
				"ipv4Ttl":        ttl,
				"ipv4IpProtocol": uint8(layers.IPProtocolTCP),
				"ipv4Checksum":   uint16((len(t.URL)*131 + int(ipID)*17) % 65536),
				"ipv4Src":        srcIP,
				"ipv4Dst":        dstIP,
			}
			ipID++
		}
		transportHeaders := map[string]any{
			"srcPort":    srcPort,
			"dstPort":    dstPort,
			"seq":        seg.tcp.seqNum,
			"ack":        seg.tcp.ackNum,
			"dataOffset": seg.tcp.dataOffset,
			"bitSyn":     seg.tcp.syn,
			"bitAck":     seg.tcp.ackFlag,
			"bitPsh":     seg.tcp.psh,
			"bitFin":     seg.tcp.fin,
			"bitRst":     false,
			"bitUrg":     false,
			"bitEce":     false,
			"bitCwr":     false,
			"bitNs":      false,
			"window":     seg.tcp.window,
			"urgent":     uint16(0),
			"checksum":   uint16((len(t.URL)*31 + int(payloadLen) + int(seg.tcp.seqNum%997)) % 65536),
		}
		if len(seg.tcp.options) > 0 {
			transportHeaders["options"] = seg.tcp.options
		}

		type renderedLayer struct {
			level   models.LayerLevel
			proto   gopacket.LayerType
			headers map[string]any
		}
		// 与真实抓包一致：协议栈只到传输层，应用层内容由 HTTP 明细承载
		layerRows := []renderedLayer{
			{level: models.LayerLevelLink, proto: layers.LayerTypeEthernet, headers: linkHeaders},
			{level: models.LayerLevelNetwork, proto: rc.networkProto, headers: networkHeaders},
			{level: models.LayerLevelTransport, proto: layers.LayerTypeTCP, headers: transportHeaders},
		}
		for _, layer := range layerRows {
			encoded, err := json.Marshal(layer.headers)
			if err != nil {
				return nil, errors.WithStack(err)
			}
			rows = append(rows, &network.NetworkStack{
				RowMeta:       network.RowMeta{ID: serializer.NewHexUUIDv4()},
				BaseMeta:      t.BaseMeta,
				TraceMeta:     network.TraceMeta{TraceID: t.TraceID},
				TimestampMeta: network.TimestampMeta{Timestamp: seg.at, CreatedAt: t.CreatedAt},
				DirectionMeta: network.DirectionMeta{Cli2Srv: seg.cli2Srv},
				TopProto:      layers.LayerTypeTCP,
				Proto:         layer.proto,
				Seq:           seg.seq,
				Level:         layer.level,
				Headers:       string(encoded),
				// 同一报文的各层记录共享该报文的载荷区间，空载荷报文 start == end
				PayloadStartOffset: seg.payloadFrom,
				PayloadEndOffset:   seg.payloadTo,
			})
		}
	}
	return rows, nil
}

// splitStackPayload 按 MSS 把单方向载荷切分为若干段；空载荷返回空切片。
func splitStackPayload(total uint64) []uint64 {
	chunks := make([]uint64, 0, int(total/stackMSS)+1)
	for remaining := total; remaining > 0; {
		size := uint64(stackMSS)
		if remaining < size {
			size = remaining
		}
		chunks = append(chunks, size)
		remaining -= size
	}
	return chunks
}

// spreadStackTime 在 [from, to) 内按序号均匀分布报文时间，窗口非法时回退到起点。
func spreadStackTime(from, to time.Time, index, total int) time.Time {
	if total <= 0 || !to.After(from) {
		return from
	}
	step := to.Sub(from) / time.Duration(total)
	return from.Add(step * time.Duration(index))
}

// stackSYNOptions 返回 SYN / SYN-ACK 的常见 TCP 选项（MSS、SACK、时间戳、窗口缩放）。
func stackSYNOptions() []map[string]any {
	return []map[string]any{
		{"type": 2, "length": 4},  // MSS
		{"type": 4, "length": 2},  // SACK permitted
		{"type": 8, "length": 10}, // Timestamps
		{"type": 1, "length": 1},  // NOP
		{"type": 1, "length": 1},  // NOP
		{"type": 3, "length": 3},  // Window scale
	}
}

// stackDataOptions 返回数据报文的 TCP 选项（NOP、NOP、时间戳，头部共 32 字节）。
func stackDataOptions() []map[string]any {
	return []map[string]any{
		{"type": 1, "length": 1},
		{"type": 1, "length": 1},
		{"type": 8, "length": 10},
	}
}

// randomMacFromSeed 由固定种子文本生成稳定的本地管理 MAC 地址。
func randomMacFromSeed(seed string, salt int) string {
	sum := 0
	for _, r := range seed {
		sum = (sum*31 + int(r) + salt) % 251
	}
	return fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x",
		(sum+11)%256, (sum+37)%256, (sum+73)%256, (sum+109)%256, (sum+151)%256)
}

// ---------- 聚合与统计 ----------

// counts 汇总各类实体数量，键名固定，供后续阶段核对写入结果。
func (p *Plan) counts() map[string]int {
	hits := 0
	for _, record := range p.EventRecords {
		hits += len(record.Hits)
	}
	messages := 0
	for _, session := range p.AISessions {
		messages += len(session.Messages)
	}
	return map[string]int{
		"users":               len(p.Users),
		"groups":              len(p.Groups),
		"roles":               len(p.Roles),
		"memberships":         len(p.Memberships),
		"accessKeys":          len(p.AccessKeys),
		"capturers":           len(p.Capturers),
		"channels":            len(p.Channels),
		"targets":             len(p.Targets),
		"targetGroups":        len(p.TargetGroups),
		"notificationRecords": len(p.NotificationRecords),
		"datasources":         len(p.Datasources),
		"tagRules":            len(p.TagRules),
		"tagSamples":          len(p.TagSamples),
		"eventRules":          len(p.EventRules),
		"eventRecords":        len(p.EventRecords),
		"eventHits":           hits,
		"skills":              len(p.Skills),
		"httpTransports":      len(p.HTTP),
		"http2Transports":     len(p.HTTP2),
		"tcpTransports":       len(p.TCP),
		"tcp6Transports":      len(p.TCP6),
		"networkStacks":       len(p.Stacks),
		"aiDocs":              len(p.AIDocs),
		"aiSessions":          len(p.AISessions),
		"aiMessages":          messages,
		"aiMemories":          len(p.AIMemories),
		"periodicPlans":       len(p.PeriodicPlans),
	}
}

// producedTagNames 提取全部标签规则可能产出的标签名（去重且有序）。
func producedTagNames(rules []TagRulePlan) []string {
	seen := make(map[string]struct{})
	for _, rule := range rules {
		for _, name := range tagsOfRego(rule.Rego) {
			seen[name] = struct{}{}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// tagsOfRego 解析 Rego 模块并提取 tags contains 的字面量标签名。
//
// 用 OPA AST 解析而不是正则：规则正文允许换行、缩进与注释，正则容易漏匹配；
// 正文在此之前已经过 tagengine.ValidateRego 编译校验，解析失败时返回空集合，
// 由调用方以「未声明任何标签」的错误暴露。
func tagsOfRego(rego string) []string {
	module, err := ast.ParseModuleWithOpts(regoModuleName, rego, ast.ParserOptions{RegoVersion: ast.RegoV1})
	if err != nil || module == nil {
		return nil
	}
	names := make([]string, 0, len(module.Rules))
	for _, rule := range module.Rules {
		head := rule.Head
		if head == nil || head.Name.String() != "tags" {
			continue
		}
		// Rego v1 解析后，`tags contains "x"` 的标签值落在 Head.Key，整体赋值的落在 Head.Value。
		var term *ast.Term
		switch {
		case head.Key != nil && head.Value == nil:
			term = head.Key
		case head.Value != nil:
			term = head.Value
		}
		if term == nil {
			continue
		}
		if literal, ok := term.Value.(ast.String); ok {
			names = append(names, string(literal))
		}
	}
	return names
}

// clip 将字符串按字符数截断到上限，避免超出数据库列宽。
func clip(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

// ---------- 校验 ----------

// Validate 校验计划的真实性与合法性约束。
func (p *Plan) Validate() error {
	if p == nil {
		return errors.New("demo plan is empty")
	}
	if err := validateDemoTenant(p.Tenant, p.Description); err != nil {
		return err
	}
	if err := validateUsers(p.Users); err != nil {
		return err
	}
	roleNames := make(map[string]struct{}, len(p.Roles))
	if err := validateRoles(p.Roles, roleNames); err != nil {
		return err
	}
	groupNames := make(map[string]struct{}, len(p.Groups))
	if err := validateGroups(p.Groups, roleNames, groupNames); err != nil {
		return err
	}
	if err := validateMemberships(p.Memberships, len(p.Users), groupNames, p.Tenant); err != nil {
		return err
	}
	if err := validateAccessKeys(p.AccessKeys, len(p.Users)); err != nil {
		return err
	}
	if err := validateCapturers(p.Capturers); err != nil {
		return err
	}
	channelTypes := make(map[string]string, len(p.Channels))
	if err := validateChannels(p.Channels, channelTypes); err != nil {
		return err
	}
	targetNames := make(map[string]struct{}, len(p.Targets))
	if err := validateTargets(p.Targets, channelTypes, targetNames); err != nil {
		return err
	}
	groupTargetNames := make(map[string]struct{}, len(p.TargetGroups))
	if err := validateTargetGroups(p.TargetGroups, targetNames, groupTargetNames); err != nil {
		return err
	}
	if err := validateDatasources(p.Datasources); err != nil {
		return err
	}
	tagNames := make(map[string]struct{})
	if err := validateTagRules(p.TagRules, tagNames); err != nil {
		return err
	}
	if err := validateTagSamples(p.TagSamples); err != nil {
		return err
	}
	if err := validateEventRules(p.EventRules, tagNames, groupTargetNames); err != nil {
		return err
	}
	if err := validateEventRecords(p.EventRecords, p.EventRules); err != nil {
		return err
	}
	if err := validateNotificationRecords(p.NotificationRecords, p.EventRecords, targetNames, channelTypes); err != nil {
		return err
	}
	skillNames := make(map[string]bool, len(p.Skills))
	if err := validateSkills(p.Skills, skillNames); err != nil {
		return err
	}
	if err := validatePeriodicPlans(p.PeriodicPlans, skillNames); err != nil {
		return err
	}
	if err := validateAIDocs(p.AIDocs); err != nil {
		return err
	}
	if err := validateAISessions(p.AISessions, len(p.Users)); err != nil {
		return err
	}
	if err := validateAIMemories(p.AIMemories, len(p.AISessions)); err != nil {
		return err
	}
	if err := validateHTTPTransports(p.HTTP, tagNames); err != nil {
		return err
	}
	if err := validateHTTP2Transports(p.HTTP2, tagNames); err != nil {
		return err
	}
	if err := validateTCPTransports(p.TCP); err != nil {
		return err
	}
	if err := validateTCP6Transports(p.TCP6); err != nil {
		return err
	}
	if err := validateNetworkStacks(p.Stacks); err != nil {
		return err
	}
	expected := p.counts()
	for key, want := range expected {
		got, ok := p.Counts[key]
		if !ok {
			return errors.Newf("missing count key %q", key)
		}
		if got != want {
			return errors.Newf("count key %q mismatch: Counts=%d, actual=%d", key, got, want)
		}
	}
	return nil
}

// validateUsers 校验用户是否符合用户注册接口的约束，并检查用户名与邮箱的唯一性。
//
// 昵称、邮箱、用户名与密码的形状全部复用用户注册入参结构体（含昵称与用户名的
// Unicode 字母约束、邮箱格式、强密码规则），避免演示数据出现接口无法创建的账号。
func validateUsers(users []UserPlan) error {
	if len(users) == 0 {
		return errors.New("demo users must not be empty")
	}
	usernames := make(map[string]struct{}, len(users))
	emails := make(map[string]struct{}, len(users))
	for i, u := range users {
		in := user.UserRegisterIn{
			UserProfileChangeIn: user.UserProfileChangeIn{NickleName: u.NickName, Email: u.Email},
			UserPasswordLoginIn: user.UserPasswordLoginIn{Username: u.Username, Password: u.Password},
		}
		if err := validator.Check(&in); err != nil {
			return errors.Newf("user %d violates registration constraints (%s)", i, validator.Describe(err))
		}
		if _, ok := usernames[u.Username]; ok {
			return errors.Newf("duplicate username %q", u.Username)
		}
		usernames[u.Username] = struct{}{}
		if _, ok := emails[u.Email]; ok {
			return errors.Newf("duplicate user email %q", u.Email)
		}
		emails[u.Email] = struct{}{}
	}
	return nil
}

// validateRoles 校验角色名称唯一、克隆来源合法。
func validateRoles(roles []RolePlan, names map[string]struct{}) error {
	allowedClone := map[string]struct{}{
		base.TenantOpsGroup:          {},
		base.TenantOperationGroup:    {},
		base.TenantReportReaderGroup: {},
	}
	for i, role := range roles {
		if role.Name == "" {
			return errors.Newf("role %d has an empty name", i)
		}
		if _, ok := names[role.Name]; ok {
			return errors.Newf("duplicate role name %q", role.Name)
		}
		names[role.Name] = struct{}{}
		if _, ok := allowedClone[role.CloneFrom]; !ok {
			return errors.Newf("role %q has invalid clone source %q: only tenant-ops / tenant-operation / tenant-report-reader are supported", role.Name, role.CloneFrom)
		}
	}
	return nil
}

// validateGroups 校验用户组名称唯一、引用的角色存在。
func validateGroups(groups []GroupPlan, roleNames, names map[string]struct{}) error {
	for i, group := range groups {
		if group.Name == "" {
			return errors.Newf("group %d has an empty name", i)
		}
		if _, ok := names[group.Name]; ok {
			return errors.Newf("duplicate group name %q", group.Name)
		}
		names[group.Name] = struct{}{}
		if len(group.RoleNames) == 0 {
			return errors.Newf("group %q has no roles", group.Name)
		}
		for _, roleName := range group.RoleNames {
			if _, ok := roleNames[roleName]; !ok {
				return errors.Newf("group %q references unknown role %q", group.Name, roleName)
			}
		}
	}
	return nil
}

// validateMemberships 校验成员关系，并要求覆盖至少 3 个共享内置组。
func validateMemberships(memberships []MembershipPlan, userCount int, groupNames map[string]struct{}, tenant string) error {
	shared := make(map[string]struct{}, len(demoSharedGroupNames))
	for _, name := range demoSharedGroupNames {
		shared[name] = struct{}{}
	}
	covered := make(map[string]struct{}, len(shared))
	for i, membership := range memberships {
		if membership.UserIndex < 0 || membership.UserIndex >= userCount {
			return errors.Newf("membership %d has out-of-range user index %d", i, membership.UserIndex)
		}
		if membership.GroupName == "" {
			return errors.Newf("membership %d has an empty group name", i)
		}
		switch membership.GroupOwner {
		case "*":
			if _, ok := shared[membership.GroupName]; !ok {
				return errors.Newf("membership %d references unknown shared group %q", i, membership.GroupName)
			}
			covered[membership.GroupName] = struct{}{}
		case tenant:
			if _, ok := groupNames[membership.GroupName]; !ok {
				return errors.Newf("membership %d references unknown custom group %q", i, membership.GroupName)
			}
		default:
			return errors.Newf("membership %d has invalid group owner %q: only * or %q are supported", i, membership.GroupOwner, tenant)
		}
	}
	if len(covered) < 3 {
		return errors.Newf("memberships cover only %d shared builtin groups, at least 3 are required", len(covered))
	}
	return nil
}

// validateAccessKeys 校验访问密钥的用户下标、领域、描述与三态覆盖。
func validateAccessKeys(keys []AccessKeyPlan, userCount int) error {
	if len(keys) == 0 {
		return errors.New("access keys must not be empty")
	}
	hasEnabled, hasDisabled, hasExpired := false, false, false
	for i, key := range keys {
		if key.UserIndex < 0 || key.UserIndex >= userCount {
			return errors.Newf("access key %d has out-of-range user index %d", i, key.UserIndex)
		}
		if len(key.Domains) == 0 {
			return errors.Newf("access key %d has no domains", i)
		}
		for _, domain := range key.Domains {
			if domain != auth.DomainWeb && domain != auth.DomainReporter {
				return errors.Newf("access key %d has invalid domain %q: only web / reporter are supported", i, domain)
			}
		}
		if utf8.RuneCountInString(key.Description) < 6 {
			return errors.Newf("access key %d has a too-short description: %q", i, key.Description)
		}
		switch {
		case key.Expired:
			hasExpired = true
		case key.Enabled:
			hasEnabled = true
		default:
			hasDisabled = true
		}
	}
	if !hasEnabled || !hasDisabled || !hasExpired {
		return errors.New("access keys do not cover all enabled / disabled / expired states")
	}
	return nil
}

// validateCapturers 校验采集器字段与状态时间。
func validateCapturers(capturers []CapturerPlan) error {
	if len(capturers) == 0 {
		return errors.New("capturers must not be empty")
	}
	names := make(map[string]struct{}, len(capturers))
	for i, capturer := range capturers {
		if capturer.Name == "" || capturer.Version == "" || capturer.Device == "" {
			return errors.Newf("capturer %d must have a name, version and device", i)
		}
		if _, ok := names[capturer.Name]; ok {
			return errors.Newf("duplicate capturer name %q", capturer.Name)
		}
		names[capturer.Name] = struct{}{}
		if capturer.SnapLen == 0 {
			return errors.Newf("capturer %q snapshot length must not be 0", capturer.Name)
		}
		if capturer.Timeout < 5*time.Second || capturer.Timeout > 30*time.Second {
			return errors.Newf("capturer %q timeout %s is not within 5~30s", capturer.Name, capturer.Timeout)
		}
		if _, err := serializer.HexUUIDv4FromString(capturer.SessionID); err != nil {
			return errors.Newf("capturer %q has an invalid session ID: %s", capturer.Name, capturer.SessionID)
		}
	}
	return nil
}

// validateChannels 校验渠道名称唯一、类型合法，并输出名称到类型的映射。
func validateChannels(channels []ChannelPlan, types map[string]string) error {
	if len(channels) == 0 {
		return errors.New("notification channels must not be empty")
	}
	for i, channel := range channels {
		if channel.Name == "" {
			return errors.Newf("notification channel %d has an empty name", i)
		}
		if _, ok := types[channel.Name]; ok {
			return errors.Newf("duplicate notification channel name %q", channel.Name)
		}
		if channel.Type != "email" && channel.Type != "webhook" {
			return errors.Newf("notification channel %q has an invalid type %q", channel.Name, channel.Type)
		}
		if !json.Valid([]byte(channel.ConfigJSON)) {
			return errors.Newf("notification channel %q config is not valid JSON", channel.Name)
		}
		types[channel.Name] = channel.Type
	}
	return nil
}

// validateTargets 校验通知目标名称、渠道引用与类型一致性。
func validateTargets(targets []TargetPlan, channelTypes map[string]string, names map[string]struct{}) error {
	if len(targets) == 0 {
		return errors.New("notification targets must not be empty")
	}
	for i, target := range targets {
		if target.Name == "" {
			return errors.Newf("notification target %d has an empty name", i)
		}
		if _, ok := names[target.Name]; ok {
			return errors.Newf("duplicate notification target name %q", target.Name)
		}
		names[target.Name] = struct{}{}
		channelType, ok := channelTypes[target.ChannelName]
		if !ok {
			return errors.Newf("notification target %q references unknown channel %q", target.Name, target.ChannelName)
		}
		if channelType != target.Type {
			return errors.Newf("notification target %q type %q does not match channel type %q", target.Name, target.Type, channelType)
		}
		if !json.Valid([]byte(target.ConfigJSON)) {
			return errors.Newf("notification target %q config is not valid JSON", target.Name)
		}
	}
	return nil
}

// validateTargetGroups 校验目标组名称、默认组唯一与目标引用。
func validateTargetGroups(groups []TargetGroupPlan, targetNames, names map[string]struct{}) error {
	if len(groups) == 0 {
		return errors.New("notification target groups must not be empty")
	}
	defaultCount := 0
	for i, group := range groups {
		if group.Name == "" {
			return errors.Newf("notification target group %d has an empty name", i)
		}
		if _, ok := names[group.Name]; ok {
			return errors.Newf("duplicate notification target group name %q", group.Name)
		}
		names[group.Name] = struct{}{}
		if group.IsDefault {
			defaultCount++
		}
		if len(group.TargetNames) == 0 {
			return errors.Newf("notification target group %q contains no targets", group.Name)
		}
		for _, targetName := range group.TargetNames {
			if _, ok := targetNames[targetName]; !ok {
				return errors.Newf("notification target group %q references unknown target %q", group.Name, targetName)
			}
		}
	}
	if defaultCount != 1 {
		return errors.Newf("exactly one default notification target group is required, got %d", defaultCount)
	}
	return nil
}

// validateDatasources 校验数据源名称、类型与配置结构。
func validateDatasources(sources []DatasourcePlan) error {
	if len(sources) == 0 {
		return errors.New("datasources must not be empty")
	}
	names := make(map[string]struct{}, len(sources))
	for i, source := range sources {
		if source.Name == "" {
			return errors.Newf("datasource %d has an empty name", i)
		}
		if _, ok := names[source.Name]; ok {
			return errors.Newf("duplicate datasource name %q", source.Name)
		}
		names[source.Name] = struct{}{}
		if source.Type != "redis" && source.Type != "mysql" {
			return errors.Newf("datasource %q has an invalid type %q", source.Name, source.Type)
		}
		if !json.Valid([]byte(source.ConfigJSON)) {
			return errors.Newf("datasource %q config is not valid JSON", source.Name)
		}
		if source.Description == "" {
			return errors.Newf("datasource %q is missing a description", source.Name)
		}
	}
	return nil
}

// validateTagRules 校验标签规则名称唯一、Rego 合法（包名 zki 且产出 tags）。
func validateTagRules(rules []TagRulePlan, tagNames map[string]struct{}) error {
	if len(rules) == 0 {
		return errors.New("tag rules must not be empty")
	}
	names := make(map[string]struct{}, len(rules))
	for i, rule := range rules {
		if rule.Name == "" {
			return errors.Newf("tag rule %d has an empty name", i)
		}
		if _, ok := names[rule.Name]; ok {
			return errors.Newf("duplicate tag rule name %q", rule.Name)
		}
		names[rule.Name] = struct{}{}
		if err := tagengine.ValidateRego(rule.Rego); err != nil {
			return errors.Newf("tag rule %q has invalid Rego: %v", rule.Name, err)
		}
		for _, name := range tagsOfRego(rule.Rego) {
			tagNames[name] = struct{}{}
		}
	}
	if len(tagNames) == 0 {
		return errors.New("tag rules produce no tags")
	}
	return nil
}

// validateTagSamples 校验样例名称唯一、模型一致且输入为合法 JSON。
func validateTagSamples(samples []TagSamplePlan) error {
	if len(samples) == 0 {
		return errors.New("tag samples must not be empty")
	}
	names := make(map[string]struct{}, len(samples))
	for i, sample := range samples {
		if sample.Name == "" {
			return errors.Newf("tag sample %d has an empty name", i)
		}
		if _, ok := names[sample.Name]; ok {
			return errors.Newf("duplicate tag sample name %q", sample.Name)
		}
		names[sample.Name] = struct{}{}
		if !json.Valid([]byte(sample.InputJSON)) {
			return errors.Newf("tag sample %q input is not valid JSON", sample.Name)
		}
	}
	return nil
}

// validateEventRules 校验事件规则名称、主体、窗口、阈值、表达式标签与通知组引用。
// 同一租户内规则主体（模型、维度、维度值、两个细分开关）必须互不相同，
// 否则写入会撞 uq_tag_event_rules_tenant_subject 唯一索引。
func validateEventRules(rules []EventRulePlan, tagNames, groupNames map[string]struct{}) error {
	if len(rules) == 0 {
		return errors.New("event rules must not be empty")
	}
	names := make(map[string]struct{}, len(rules))
	subjects := make(map[string]struct{}, len(rules))
	for i, rule := range rules {
		if rule.Name == "" {
			return errors.Newf("event rule %d has an empty name", i)
		}
		if _, ok := names[rule.Name]; ok {
			return errors.Newf("duplicate event rule name %q", rule.Name)
		}
		names[rule.Name] = struct{}{}
		if _, ok := groupNames[rule.TargetGroupName]; !ok {
			return errors.Newf("event rule %q references unknown notification group %q", rule.Name, rule.TargetGroupName)
		}
		if rule.Model != models.TaggableModelKeyHttpTransport {
			return errors.Newf("event rule %q has an invalid model %q", rule.Name, rule.Model)
		}
		if rule.Dimension == "" {
			return errors.Newf("event rule %q has an empty dimension", rule.Name)
		}
		subject := fmt.Sprintf("%s|%s|%s|%t|%t",
			rule.Model, rule.Dimension, rule.Item, rule.SubdivideClientID, rule.SubdivideUserID)
		if _, ok := subjects[subject]; ok {
			return errors.Newf("duplicate event rule subject %q (rule %q)", subject, rule.Name)
		}
		subjects[subject] = struct{}{}
		if rule.SuppressWindow < 0 {
			return errors.Newf("event rule %q has a negative suppression window", rule.Name)
		}
		if len(rule.Conditions) == 0 || len(rule.Conditions) > 2 {
			return errors.Newf("event rule %q has %d conditions, not within 1~2", rule.Name, len(rule.Conditions))
		}
		for j, condition := range rule.Conditions {
			if condition.Name == "" {
				return errors.Newf("event rule %q condition %d has an empty name", rule.Name, j)
			}
			if condition.Window <= 0 {
				return errors.Newf("event rule %q condition %d window must be positive", rule.Name, j)
			}
			if condition.Threshold <= 0 {
				return errors.Newf("event rule %q condition %d threshold must be positive", rule.Name, j)
			}
			exprTags, err := expressionTags(condition.Expression)
			if err != nil {
				return errors.Newf("event rule %q condition %d has invalid expression %q: %v", rule.Name, j, condition.Expression, err)
			}
			for _, name := range exprTags {
				if _, ok := tagNames[name]; !ok {
					return errors.Newf("event rule %q condition %d references tag %q that the rules do not produce", rule.Name, j, name)
				}
			}
		}
	}
	return nil
}

// expressionTags 解析标签组合布尔表达式并收集其中的标签标识符。
func expressionTags(expression string) ([]string, error) {
	parsed, err := tag.ParseBoolExpr(expression)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	var names []string
	var walk func(expr *tag.BoolExpr)
	walk = func(expr *tag.BoolExpr) {
		if expr == nil {
			return
		}
		for _, andTerm := range expr.Or {
			if andTerm == nil {
				continue
			}
			for _, factor := range andTerm.Not {
				if factor == nil || factor.Atom == nil {
					continue
				}
				if factor.Atom.Label != "" {
					names = append(names, factor.Atom.Label)
					continue
				}
				walk(factor.Atom.Expr)
			}
		}
	}
	walk(parsed)
	return names, nil
}

// validateEventRecords 校验事件记录的规则下标、状态与命中明细。
func validateEventRecords(records []EventRecordPlan, rules []EventRulePlan) error {
	if len(records) == 0 {
		return errors.New("event records must not be empty")
	}
	for i, record := range records {
		if record.RuleIndex < 0 || record.RuleIndex >= len(rules) {
			return errors.Newf("event record %d has out-of-range rule index %d", i, record.RuleIndex)
		}
		switch record.Status {
		case models.EventStatusPending, models.EventStatusAlerting, models.EventStatusSuppressed, models.EventStatusClosed:
		default:
			return errors.Newf("event record %d has an invalid status %q", i, record.Status)
		}
		if len(record.Hits) == 0 {
			return errors.Newf("event record %d is missing hit details", i)
		}
		rule := rules[record.RuleIndex]
		for j, hit := range record.Hits {
			if hit.ConditionIndex < 0 || hit.ConditionIndex >= len(rule.Conditions) {
				return errors.Newf("event record %d hit %d has out-of-range condition index %d", i, j, hit.ConditionIndex)
			}
			if hit.Count < 0 {
				return errors.Newf("event record %d hit %d has a negative count", i, j)
			}
			if record.Status != models.EventStatusSuppressed && hit.Count < int64(rule.Conditions[hit.ConditionIndex].Threshold) {
				return errors.Newf("event record %d hit %d count %d is below threshold %d", i, j, hit.Count, rule.Conditions[hit.ConditionIndex].Threshold)
			}
		}
	}
	return nil
}

// validateNotificationRecords 校验通知记录的状态与引用完整性。
func validateNotificationRecords(records []NotificationRecordPlan, eventRecords []EventRecordPlan, targetNames map[string]struct{}, channelTypes map[string]string) error {
	if len(records) == 0 {
		return errors.New("notification records must not be empty")
	}
	for i, record := range records {
		if record.EventRecordIndex < -1 || record.EventRecordIndex >= len(eventRecords) {
			return errors.Newf("notification record %d has out-of-range event index %d", i, record.EventRecordIndex)
		}
		if _, ok := targetNames[record.TargetName]; !ok {
			return errors.Newf("notification record %d references unknown target %q", i, record.TargetName)
		}
		channelType, ok := channelTypes[record.ChannelName]
		if !ok {
			return errors.Newf("notification record %d references unknown channel %q", i, record.ChannelName)
		}
		if channelType != record.ChannelType {
			return errors.Newf("notification record %d channel type %q does not match type %q of channel %q", i, record.ChannelType, record.ChannelName, channelType)
		}
		switch record.Status {
		case "pending", "success", "failed":
		default:
			return errors.Newf("notification record %d has an invalid status %q", i, record.Status)
		}
		if !json.Valid([]byte(record.Payload)) {
			return errors.Newf("notification record %d payload is not valid JSON", i)
		}
		if record.Status == "failed" && record.Err == "" {
			return errors.Newf("notification record %d is failed but has no error reason", i)
		}
		if record.CreatedOffset < 0 || record.NotifiedOffset < 0 {
			return errors.Newf("notification record %d time offset must not be negative", i)
		}
	}
	return nil
}

// validateSkills 校验技能名称唯一并输出名称到可周期执行的映射。
func validateSkills(skills []SkillPlan, names map[string]bool) error {
	if len(skills) == 0 {
		return errors.New("skills must not be empty")
	}
	periodic := false
	for i, skill := range skills {
		if skill.Name == "" {
			return errors.Newf("skill %d has an empty name", i)
		}
		if _, ok := names[skill.Name]; ok {
			return errors.Newf("duplicate skill name %q", skill.Name)
		}
		names[skill.Name] = skill.PeriodicCapable
		if skill.Content == "" {
			return errors.Newf("skill %q content must not be empty", skill.Name)
		}
		if skill.PeriodicCapable {
			periodic = true
		}
	}
	if !periodic {
		return errors.New("at least one periodic-capable skill is required")
	}
	return nil
}

// validatePeriodicPlans 校验周期计划引用与保留天数。
func validatePeriodicPlans(plans []PeriodicPlanPlan, skills map[string]bool) error {
	if len(plans) == 0 {
		return errors.New("periodic plans must not be empty")
	}
	for i, plan := range plans {
		if plan.Name == "" || plan.Cron == "" {
			return errors.Newf("periodic plan %d has an empty name or Cron", i)
		}
		capable, ok := skills[plan.SkillName]
		if !ok {
			return errors.Newf("periodic plan %q references unknown skill %q", plan.Name, plan.SkillName)
		}
		if !capable {
			return errors.Newf("periodic plan %q references skill %q that is not periodic-capable", plan.Name, plan.SkillName)
		}
		if plan.RetentionDays < 30 || plan.RetentionDays > 90 {
			return errors.Newf("periodic plan %q retention days %d is not within 30~90", plan.Name, plan.RetentionDays)
		}
		if !json.Valid([]byte(plan.InputValuesJSON)) {
			return errors.Newf("periodic plan %q input values are not valid JSON", plan.Name)
		}
	}
	return nil
}

// validateAIDocs 校验知识库文档标题唯一与内容长度。
func validateAIDocs(docs []AIDocPlan) error {
	if len(docs) == 0 {
		return errors.New("knowledge documents must not be empty")
	}
	titles := make(map[string]struct{}, len(docs))
	for i, doc := range docs {
		if doc.Title == "" {
			return errors.Newf("knowledge document %d has an empty title", i)
		}
		if _, ok := titles[doc.Title]; ok {
			return errors.Newf("duplicate knowledge document title %q", doc.Title)
		}
		titles[doc.Title] = struct{}{}
		if utf8.RuneCountInString(doc.Content) < 400 {
			return errors.Newf("knowledge document %q has fewer than 400 characters", doc.Title)
		}
	}
	return nil
}

// validateAISessions 校验会话用户下标、消息角色交替与条数。
func validateAISessions(sessions []AISessionPlan, userCount int) error {
	if len(sessions) == 0 {
		return errors.New("AI sessions must not be empty")
	}
	for i, session := range sessions {
		if session.Title == "" {
			return errors.Newf("AI session %d has an empty title", i)
		}
		if session.UserIndex < 0 || session.UserIndex >= userCount {
			return errors.Newf("AI session %d has out-of-range user index %d", i, session.UserIndex)
		}
		if len(session.Messages) < 4 || len(session.Messages) > 8 {
			return errors.Newf("AI session %d has %d messages, not within 4~8", i, len(session.Messages))
		}
		for j, message := range session.Messages {
			want := "user"
			if j%2 == 1 {
				want = "assistant"
			}
			if message.Role != want {
				return errors.Newf("AI session %d message %d role should be %q, got %q", i, j, want, message.Role)
			}
			if message.Content == "" {
				return errors.Newf("AI session %d message %d has empty content", i, j)
			}
		}
	}
	return nil
}

// validateAIMemories 校验记忆的会话下标与类别。
func validateAIMemories(memories []AIMemoryPlan, sessionCount int) error {
	if len(memories) == 0 {
		return errors.New("AI memories must not be empty")
	}
	allowed := map[string]struct{}{"fact": {}, "preference": {}, "decision": {}, "artifact": {}}
	for i, memory := range memories {
		if memory.SessionIndex < 0 || memory.SessionIndex >= sessionCount {
			return errors.Newf("AI memory %d has out-of-range session index %d", i, memory.SessionIndex)
		}
		if _, ok := allowed[memory.Kind]; !ok {
			return errors.Newf("AI memory %d has an invalid kind %q", i, memory.Kind)
		}
		if memory.Title == "" || memory.Content == "" {
			return errors.Newf("AI memory %d has an empty title or content", i)
		}
	}
	return nil
}

// validateHTTPTransports 逐条校验 HTTP 传输样例的字段自洽性。
func validateHTTPTransports(rows []*network.HttpTransport, tagNames map[string]struct{}) error {
	if len(rows) == 0 {
		return errors.New("HTTP transport samples must not be empty")
	}
	for i, row := range rows {
		if row == nil {
			return errors.Newf("HTTP transport %d is nil", i)
		}
		if row.Tenant == "" || row.Capture == "" || row.Version == "" {
			return errors.Newf("HTTP transport %d is missing tenant, capture or version", i)
		}
		if row.Timestamp.IsZero() || row.CreatedAt.IsZero() {
			return errors.Newf("HTTP transport %d is missing a timestamp", i)
		}
		if row.CreatedAt.Before(row.Timestamp) {
			return errors.Newf("HTTP transport %d created time is before capture time", i)
		}
		parsed, err := url.Parse(row.URL)
		if err != nil {
			return errors.Newf("HTTP transport %d has an invalid URL %q: %v", i, row.URL, err)
		}
		if parsed.Scheme != row.Scheme {
			return errors.Newf("HTTP transport %d URL scheme %q does not match Scheme %q", i, parsed.Scheme, row.Scheme)
		}
		if row.Scheme != base.SchemeHTTP && row.Scheme != base.SchemeHTTPS {
			return errors.Newf("HTTP transport %d has an invalid protocol %q", i, row.Scheme)
		}
		if parsed.Hostname() != row.Host {
			return errors.Newf("HTTP transport %d URL host %q does not match Host %q", i, parsed.Hostname(), row.Host)
		}
		if parsed.Path != row.Path {
			return errors.Newf("HTTP transport %d URL path %q does not match Path %q", i, parsed.Path, row.Path)
		}
		expectedPort := 443
		if row.Scheme == base.SchemeHTTP {
			expectedPort = 80
		}
		if rawPort := parsed.Port(); rawPort != "" {
			port, convErr := strconv.Atoi(rawPort)
			if convErr != nil {
				return errors.Newf("HTTP transport %d has an invalid URL port %q", i, rawPort)
			}
			expectedPort = port
		}
		if expectedPort != int(row.ServerPort) {
			return errors.Newf("HTTP transport %d server port %d does not match port %d derived from the URL", i, row.ServerPort, expectedPort)
		}
		if row.Scheme == base.SchemeHTTPS && expectedPort != 443 {
			return errors.Newf("HTTPS transport %d port %d is not 443", i, expectedPort)
		}
		if row.Scheme == base.SchemeHTTP && expectedPort != 80 && expectedPort != 8080 {
			return errors.Newf("HTTP transport %d port %d is not 80 or 8080", i, expectedPort)
		}
		if !validHTTPMethod(string(row.Method)) {
			return errors.Newf("HTTP transport %d has an invalid method %q", i, row.Method)
		}
		if !row.TimingValid {
			return errors.Newf("HTTP transport %d has timing marked as invalid", i)
		}
		if row.ReqDurationMs < 0 || row.RspDurationMs < 0 || row.TTFBMs < 0 || row.DurationMs < 0 {
			return errors.Newf("HTTP transport %d has a negative duration field", i)
		}
		if row.DurationMs < row.TTFBMs {
			return errors.Newf("HTTP transport %d total duration %v is less than TTFB %v", i, row.DurationMs, row.TTFBMs)
		}
		if row.ReqBodyLength != 0 || row.RspBodyLength != 0 {
			return errors.Newf("HTTP transport %d body length must be 0", i)
		}
		if row.ReqBody.Key() != "" || row.RspBody.Key() != "" {
			return errors.Newf("HTTP transport %d must not carry a body field", i)
		}
		if row.ReqBodyHash.Digest() != "" || row.RspBodyHash.Digest() != "" {
			return errors.Newf("HTTP transport %d must not carry a body digest", i)
		}
		statusText, ok := demoStatusTexts[int(row.RspStatusCode)]
		if !ok {
			return errors.Newf("HTTP transport %d status code %d is not in the demo mapping", i, row.RspStatusCode)
		}
		if row.RspStatusText != statusText {
			return errors.Newf("HTTP transport %d status code %d does not match reason phrase %q", i, row.RspStatusCode, row.RspStatusText)
		}
		if len(row.Tags) == 0 || len(row.Tags) > httpMaxTags {
			return errors.Newf("HTTP transport %d tag count %d is not within 1~%d", i, len(row.Tags), httpMaxTags)
		}
		for j, name := range row.Tags {
			if j > 0 && row.Tags[j-1] >= name {
				return errors.Newf("HTTP transport %d tags are not deduplicated and sorted: %v", i, row.Tags)
			}
			if _, ok := tagNames[name]; !ok {
				return errors.Newf("HTTP transport %d uses tag %q that the rules do not produce", i, name)
			}
		}
		if !row.ApiID.IsNil() || row.Api != "" || row.ApiConfidence != 0 || row.ApiBatch != 0 {
			return errors.Newf("HTTP transport %d API attribution fields must be empty", i)
		}
		if !json.Valid(row.Queries) {
			return errors.Newf("HTTP transport %d query params are not valid JSON", i)
		}
	}
	return nil
}

// validateHTTP2Transports 逐条校验明文 HTTP/2 流样例的字段自洽性。
func validateHTTP2Transports(rows []*network.Http2Transport, tagNames map[string]struct{}) error {
	if len(rows) == 0 {
		return errors.New("HTTP/2 transport samples must not be empty")
	}
	for i, row := range rows {
		if row == nil {
			return errors.Newf("HTTP/2 transport %d is nil", i)
		}
		if row.Tenant == "" || row.Capture == "" || row.Version == "" {
			return errors.Newf("HTTP/2 transport %d is missing tenant, capture or version", i)
		}
		if row.Timestamp.IsZero() || row.CreatedAt.IsZero() {
			return errors.Newf("HTTP/2 transport %d is missing a timestamp", i)
		}
		if row.CreatedAt.Before(row.Timestamp) {
			return errors.Newf("HTTP/2 transport %d created time is before capture time", i)
		}
		if row.Scheme != base.SchemeHTTP {
			return errors.Newf("HTTP/2 transport %d must use the cleartext http scheme, got %q", i, row.Scheme)
		}
		if row.Authority == "" || !strings.HasPrefix(row.Path, "/") {
			return errors.Newf("HTTP/2 transport %d is missing authority or has an invalid path", i)
		}
		parsed, err := url.Parse(row.URL)
		if err != nil {
			return errors.Newf("HTTP/2 transport %d has an invalid URL %q: %v", i, row.URL, err)
		}
		if parsed.Scheme != row.Scheme || parsed.Host != row.Authority || parsed.Path != row.Path {
			return errors.Newf("HTTP/2 transport %d URL does not match scheme, authority or path", i)
		}
		if row.ServerPort != 80 && row.ServerPort != 8080 {
			return errors.Newf("HTTP/2 transport %d server port %d is not 80 or 8080", i, row.ServerPort)
		}
		if !validHTTPMethod(string(row.Method)) {
			return errors.Newf("HTTP/2 transport %d has an invalid method %q", i, row.Method)
		}
		if row.StreamID == 0 || row.StreamID%2 == 0 {
			return errors.Newf("HTTP/2 transport %d stream ID %d must be a positive odd number", i, row.StreamID)
		}
		if !row.ReqEndStream || !row.RspEndStream {
			return errors.Newf("HTTP/2 transport %d request and response must end with END_STREAM", i)
		}
		if !row.TimingValid {
			return errors.Newf("HTTP/2 transport %d has timing marked as invalid", i)
		}
		if row.ReqDurationMs < 0 || row.RspDurationMs < 0 || row.TTFBMs < 0 || row.DurationMs < 0 {
			return errors.Newf("HTTP/2 transport %d has a negative duration field", i)
		}
		if row.RspStart.Before(row.ReqEnd) || row.RspEnd.Before(row.RspStart) {
			return errors.Newf("HTTP/2 transport %d timing timestamps are out of order", i)
		}
		if _, ok := demoStatusTexts[int(row.RspStatusCode)]; !ok {
			return errors.Newf("HTTP/2 transport %d status code %d is not in the demo mapping", i, row.RspStatusCode)
		}
		if len(row.TCPStreamID) != 16 {
			return errors.Newf("HTTP/2 transport %d has an invalid stream ID length: %q", i, row.TCPStreamID)
		}
		if row.FrameCount == 0 || row.HeaderBlockCount < 2 || row.DataFrameCount > row.FrameCount {
			return errors.Newf("HTTP/2 transport %d frame statistics are inconsistent", i)
		}
		if err := validateHTTP2HeaderPairs(row.ReqHeaders, "request", i); err != nil {
			return err
		}
		if err := validateHTTP2HeaderPairs(row.RspHeaders, "response", i); err != nil {
			return err
		}
		if !json.Valid([]byte(row.ClientSettings)) || !json.Valid([]byte(row.ServerSettings)) {
			return errors.Newf("HTTP/2 transport %d settings are not valid JSON", i)
		}
		if !json.Valid(row.Queries) {
			return errors.Newf("HTTP/2 transport %d query params are not valid JSON", i)
		}
		if row.ReqBodyLength > 0 && !row.ReqBodySkipped {
			return errors.Newf("HTTP/2 transport %d request body must be marked skipped when not stored", i)
		}
		if row.RspBodyLength > 0 && !row.RspBodySkipped {
			return errors.Newf("HTTP/2 transport %d response body must be marked skipped when not stored", i)
		}
		if row.ReqBody.Key() != "" || row.RspBody.Key() != "" || row.ReqBodyHash.Digest() != "" || row.RspBodyHash.Digest() != "" {
			return errors.Newf("HTTP/2 transport %d must not carry body storage keys or digests", i)
		}
		if len(row.Tags) == 0 || len(row.Tags) > httpMaxTags {
			return errors.Newf("HTTP/2 transport %d tag count %d is not within 1~%d", i, len(row.Tags), httpMaxTags)
		}
		for j, name := range row.Tags {
			if j > 0 && row.Tags[j-1] >= name {
				return errors.Newf("HTTP/2 transport %d tags are not deduplicated and sorted: %v", i, row.Tags)
			}
			if _, ok := tagNames[name]; !ok {
				return errors.Newf("HTTP/2 transport %d uses tag %q that the rules do not produce", i, name)
			}
		}
		if !row.ApiID.IsNil() || row.Api != "" || row.ApiConfidence != 0 || row.ApiBatch != 0 {
			return errors.Newf("HTTP/2 transport %d API attribution fields must be empty", i)
		}
	}
	return nil
}

// validateHTTP2HeaderPairs 校验 h2 头字段：明文必须是「名称 → 取值数组」映射且非空。
func validateHTTP2HeaderPairs(field *serializer.Crypto, side string, index int) error {
	if field == nil {
		return errors.Newf("HTTP/2 transport %d is missing %s headers", index, side)
	}
	var headers map[string][]string
	if err := json.Unmarshal(field.Value(), &headers); err != nil {
		return errors.Newf("HTTP/2 transport %d %s headers are not a valid header map: %v", index, side, err)
	}
	if len(headers) == 0 {
		return errors.Newf("HTTP/2 transport %d %s headers must not be empty", index, side)
	}
	return nil
}

// validHTTPMethod 判断请求方法是否为合法 HTTP 方法。
func validHTTPMethod(method string) bool {
	switch models.HTTPMethod(method) {
	case models.HTTPMethodGet, models.HTTPMethodPost, models.HTTPMethodPut,
		models.HTTPMethodDelete, models.HTTPMethodPatch, models.HTTPMethodHead,
		models.HTTPMethodOptions, models.HTTPMethodTrace, models.HTTPMethodConnect:
		return true
	default:
		return false
	}
}

// validateTCPTransports 校验 TCP 报文的地址、端口与流标识。
func validateTCPTransports(rows []*network.PacketIPv4TCP) error {
	if len(rows) == 0 {
		return errors.New("TCP packet samples must not be empty")
	}
	for i, row := range rows {
		if row == nil {
			return errors.Newf("TCP packet %d is nil", i)
		}
		if row.Tenant == "" || row.Capture == "" || row.Version == "" {
			return errors.Newf("TCP packet %d is missing tenant, capture or version", i)
		}
		if row.IPv4Src == nil || row.IPv4Dst == nil {
			return errors.Newf("TCP packet %d is missing source or destination address", i)
		}
		if row.TCPSrcPort == 0 || row.TCPDstPort == 0 {
			return errors.Newf("TCP packet %d ports must not be 0", i)
		}
		if len(row.TCPStreamID) != 16 {
			return errors.Newf("TCP packet %d has an invalid stream ID length: %q", i, row.TCPStreamID)
		}
		if row.Timestamp.IsZero() {
			return errors.Newf("TCP packet %d is missing capture time", i)
		}
	}
	return nil
}

// validateTCP6Transports 校验 IPv6 TCP 报文的地址、端口与流标识。
//
// 允许为空：IPv6 样例从 HTTP 传输中的 IPv6 记录派生，若这批样例恰好没有 IPv6 记录，
// 则无从派生（概率极低），此时统计值同样为 0，不视为错误。
func validateTCP6Transports(rows []*network.PacketIPv6TCP) error {
	for i, row := range rows {
		if row == nil {
			return errors.Newf("IPv6 TCP packet %d is nil", i)
		}
		if row.Tenant == "" || row.Capture == "" || row.Version == "" {
			return errors.Newf("IPv6 TCP packet %d is missing tenant, capture or version", i)
		}
		if net.IP(row.IPv6Src).To16() == nil || net.IP(row.IPv6Dst).To16() == nil {
			return errors.Newf("IPv6 TCP packet %d is missing source or destination address", i)
		}
		if row.IPv6Version != 6 || row.IPv6NextHeader != layers.IPProtocolTCP {
			return errors.Newf("IPv6 TCP packet %d has an invalid version or next header", i)
		}
		if row.TCPSrcPort == 0 || row.TCPDstPort == 0 {
			return errors.Newf("IPv6 TCP packet %d ports must not be 0", i)
		}
		if len(row.TCPStreamID) != 16 {
			return errors.Newf("IPv6 TCP packet %d has an invalid stream ID length: %q", i, row.TCPStreamID)
		}
		if row.Timestamp.IsZero() || row.CreatedAt.Before(row.Timestamp) {
			return errors.Newf("IPv6 TCP packet %d has an invalid capture or created time", i)
		}
	}
	return nil
}

// validateNetworkStacks 校验网络协议栈记录的层级顺序与头部 JSON。
func validateNetworkStacks(stacks []*network.NetworkStack) error {
	if len(stacks) == 0 {
		return errors.New("network stacks must not be empty")
	}
	wantLevels := []models.LayerLevel{
		models.LayerLevelLink,
		models.LayerLevelNetwork,
		models.LayerLevelTransport,
	}
	wantProtos := []gopacket.LayerType{
		layers.LayerTypeEthernet,
		layers.LayerTypeIPv4,
		layers.LayerTypeTCP,
	}
	// 两个方向各自从包序号 0 开始，载荷偏移在同一方向内连续推进；
	// 不同 trace 的记录彼此独立，遇到新的 trace 时重置计数。
	nextSeq := map[bool]uint32{}
	lastEnd := map[bool]uint64{}
	var currentTrace serializer.HexUUID
	for i := 0; i < len(stacks); {
		first := stacks[i]
		if first == nil {
			return errors.Newf("network stack record %d is nil", i)
		}
		if first.TraceID != currentTrace {
			currentTrace = first.TraceID
			nextSeq = map[bool]uint32{}
			lastEnd = map[bool]uint64{}
		}
		cli2Srv := first.Cli2Srv
		if want := nextSeq[cli2Srv]; first.Seq != want {
			return errors.Newf("direction cli2Srv=%t packet sequence %d is not contiguous, expected %d", cli2Srv, first.Seq, want)
		}
		if first.PayloadEndOffset < first.PayloadStartOffset {
			return errors.Newf("direction cli2Srv=%t packet %d has an invalid payload range", cli2Srv, first.Seq)
		}
		if first.PayloadStartOffset != lastEnd[cli2Srv] {
			return errors.Newf("direction cli2Srv=%t packet %d payload start %d does not connect to previous end %d",
				cli2Srv, first.Seq, first.PayloadStartOffset, lastEnd[cli2Srv])
		}
		// 同一包的记录连续排列：链路 / 网络 / 传输三层
		group := make([]*network.NetworkStack, 0, 3)
		for i < len(stacks) && stacks[i] != nil && stacks[i].TraceID == first.TraceID &&
			stacks[i].Cli2Srv == cli2Srv && stacks[i].Seq == first.Seq {
			group = append(group, stacks[i])
			i++
		}
		if len(group) != 3 {
			return errors.Newf("direction cli2Srv=%t packet %d has %d layer records, expected 3", cli2Srv, first.Seq, len(group))
		}
		for layerIndex, row := range group {
			if row.Level != wantLevels[layerIndex] {
				return errors.Newf("direction cli2Srv=%t packet %d layer %d is %d, expected %d",
					cli2Srv, first.Seq, layerIndex, row.Level, wantLevels[layerIndex])
			}
			if layerIndex == 1 {
				// 网络层可能是 IPv4 或 IPv6
				if row.Proto != layers.LayerTypeIPv4 && row.Proto != layers.LayerTypeIPv6 {
					return errors.Newf("direction cli2Srv=%t packet %d has an incorrect network layer protocol %d", cli2Srv, first.Seq, row.Proto)
				}
			} else if layerIndex < 3 && row.Proto != wantProtos[layerIndex] {
				return errors.Newf("direction cli2Srv=%t packet %d layer %d has an incorrect protocol %d",
					cli2Srv, first.Seq, layerIndex, row.Proto)
			}
			if !json.Valid([]byte(row.Headers)) {
				return errors.Newf("direction cli2Srv=%t packet %d layer %d headers are not valid JSON", cli2Srv, first.Seq, layerIndex)
			}
			if row.Timestamp.IsZero() || row.TraceID.IsNil() {
				return errors.Newf("direction cli2Srv=%t packet %d layer %d is missing a timestamp or trace ID", cli2Srv, first.Seq, layerIndex)
			}
			if row.PayloadStartOffset != first.PayloadStartOffset || row.PayloadEndOffset != first.PayloadEndOffset {
				return errors.Newf("direction cli2Srv=%t packet %d layers have inconsistent payload ranges", cli2Srv, first.Seq)
			}
		}
		lastEnd[cli2Srv] = first.PayloadEndOffset
		nextSeq[cli2Srv] = first.Seq + 1
	}
	return nil
}
