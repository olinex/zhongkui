package tag

import (
	"strings"

	"github.com/alecthomas/participle/v2"
	"github.com/alecthomas/participle/v2/lexer"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// 布尔表达式解析器，用于解析标签事件条件中的标签组合表达式
// 支持 AND、OR、NOT 操作符和括号分组

var (
	// parser 是布尔表达式的解析器实例，用于解析标签事件条件的标签组合表达式
	parser *participle.Parser[BoolExpr]
)

// BoolExpr 表示一个布尔表达式，由多个用 OR 连接的子项组成
// 例如: "A AND B OR C AND D"
type BoolExpr struct {
	Or []*AndTerm `parser:"@@ ( 'OR' @@ )*"` // 用 OR 连接的子项
}

// String 将 BoolExpr 序列化为标准化的字符串表示
// 去除多余的空格，使用统一的格式
func (e *BoolExpr) String() string {
	if e == nil {
		return ""
	}

	result := ""
	for i, term := range e.Or {
		if i > 0 {
			result += " OR "
		}
		result += term.String()
	}
	return result
}

// AndTerm 表示一个 AND 项，由多个用 AND 连接的因子组成
// 例如: "A AND B AND C"
type AndTerm struct {
	Not []*NotFactor `parser:"@@ ( 'AND' @@ )*"` // 用 AND 连接的因子
}

// String 将 AndTerm 序列化为标准化的字符串表示
func (t *AndTerm) String() string {
	if t == nil || len(t.Not) == 0 {
		return ""
	}

	var result strings.Builder
	for i, factor := range t.Not {
		if i > 0 {
			result.WriteString(" AND ")
		}
		result.WriteString(factor.String())
	}
	return result.String()
}

// NotFactor 表示一个 NOT 因子，包含可选的 NOT 操作符和一个原子项
// 例如: "NOT A" 或 "A"
type NotFactor struct {
	Not  bool  `parser:"@'NOT'?"` // 可选 NOT 操作符
	Atom *Atom `parser:"@@"`      // 原子项（标签标识符或括号子表达式）
}

// String 将 NotFactor 序列化为标准化的字符串表示
func (f *NotFactor) String() string {
	if f == nil || f.Atom == nil {
		return ""
	}

	result := ""
	if f.Not {
		result += "NOT "
	}
	result += f.Atom.String()
	return result
}

// Atom 表示一个原子项，可以是标签标识符或括号内的布尔表达式
// 例如: "tag_name" 或 "(A OR B)"
// Label 为值类型 string，标识符分支未匹配时保持零值空串，与 Expr 分支由 nil 区分
type Atom struct {
	Label string    `parser:"@Ident"`       // 标签标识符，如 "tag_name"、"登录失败"（支持中文）
	Expr  *BoolExpr `parser:"| '(' @@ ')'"` // 括号内的布尔表达式
}

// String 将 Atom 序列化为标准化的字符串表示
func (a *Atom) String() string {
	if a == nil {
		return ""
	}

	if a.Label != "" {
		return a.Label
	} else if a.Expr != nil {
		return "(" + a.Expr.String() + ")"
	}
	return ""
}

// TagEventCondition 表示标签事件条件，是标签事件规则（TagEventRule）中同一主体上的判定口径。
// 规则主体（目标模型 / 标签维度 / 维度值 / 标识细分开关）由所属 TagEventRule 承载，
// 条件只描述「在该主体上如何判定」：在时间窗口（Window）内，若标签组合表达式（Expression）
// 的命中次数达到阈值（Threshold），则视为该条件命中。
// Expression 为标签标识符的布尔组合（AND / OR / NOT / 括号），其中的标签由 TagRule
// 识别产生，与具体标签维度（risk / asset / behavior）解耦。
// 条件与规则为多对一关系，租户与主体由所属 TagEventRule 承载，条件自身不冗余存储。
// 例如: "在5分钟内，如果标签A和标签B同时出现超过3次，则视为命中"
type TagEventCondition struct {
	database.BaseModel
	// TagEventRuleID 所属标签事件规则 ID
	TagEventRuleID uint `gorm:"column:tag_event_rule_id;type:INT"`
	// TagEventRule 所属标签事件规则关联模型，随规则级联更新/删除
	TagEventRule TagEventRule `gorm:"foreignKey:TagEventRuleID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
	// Name 条件名称
	Name string `gorm:"column:name;type:VARCHAR(255)"`
	// Window 统计时间窗口（纳秒），在该窗口内统计标签命中次数
	Window serializer.DurationNS `gorm:"type:BIGINT"`
	// Threshold 触发阈值，窗口内命中次数超过该值即触发
	Threshold int `gorm:"type:INT"`
	// Expression 标签组合布尔表达式（AND / OR / NOT / 括号）
	Expression string `gorm:"type:VARCHAR(1024)"`
	// Enabled 是否启用该条件
	Enabled bool `gorm:"type:BOOLEAN"`
	// Description 条件描述
	Description string `gorm:"type:VARCHAR(256)"`
}

// TableName 返回 TagEventCondition 对应的数据库表名。
func (m *TagEventCondition) TableName() string {
	return "tag_event_conditions"
}

// ExprValidate 验证标签事件条件中的标签组合表达式语法是否正确
// 使用布尔表达式解析器检查表达式是否可以被正确解析
// 返回精炼后的表达式字符串（去除无意义的空格和回车）和错误信息
func (c *TagEventCondition) ExprValidate() (string, error) {
	expr, err := parser.ParseString("", c.Expression)
	if err != nil {
		return "", errors.WithStack(err)
	}
	// 将解析后的AST序列化为标准化的字符串格式
	refinedExpr := expr.String()
	return refinedExpr, nil
}

// TagEventRule 表示标签事件规则，是「一个主体 + 一组判定条件」的高层次识别规则。
// 主体由 Model / Dimension / Item / SubdivideClientID / SubdivideUserID 构成，规则即主体：
// 规则创建后主体字段不可变，需要更换主体时只能新建规则；同一租户下主体唯一
// （唯一索引 uq_tag_event_rules_tenant_subject）。
// 条件（TagEventCondition）只描述在该主体上的判定口径，条件中的标签来自 TagRule 的识别结果，
// 因此该规则与具体标签维度（risk / asset / behavior）无关。
// 规则归属租户（TenantName），不同租户的事件规则相互隔离。
// 例如: "登录失败"、"异常访问"、"高风险操作"等事件判定
type TagEventRule struct {
	database.BaseModel
	// Tenant 所属租户的关联模型，用于多租户隔离
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name"`
	// TenantName 所属租户名称，与主体字段共同构成唯一键
	TenantName string `gorm:"column:tenant_name;type:VARCHAR(32);uniqueIndex:uq_tag_event_rules_tenant_subject"`
	// Model 规则主体的可打标模型键，对应 TagSumming 的 model 维度
	// （如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），取值来自 models.TaggableModelKey 子集；
	// 必填且创建后不可变，用于把规则限定在单一模型的标签聚合上
	Model models.TaggableModelKey `gorm:"column:model;type:VARCHAR(255);not null;uniqueIndex:uq_tag_event_rules_tenant_subject"`
	// Dimension 规则主体的标签维度类型，对应 TagSumming 的 dimension 维度（如 "fpTcpClientSig"、"fpTcpServerSig"）；
	// 必填且创建后不可变：tag_summings 按维度展开同一流量，缺维度会重复计入同一请求
	Dimension models.Dimension `gorm:"column:dimension;type:VARCHAR(128);not null;uniqueIndex:uq_tag_event_rules_tenant_subject"`
	// Item 规则主体的标签维度具体值（如具体的指纹签名串），对应 TagSumming 的 item 维度；
	// 空串表示该维度值不限（事件按实际维度值分实例）；创建后不可变
	Item string `gorm:"column:item;type:VARCHAR(255);not null;default:'';uniqueIndex:uq_tag_event_rules_tenant_subject"`
	// SubdivideClientID 是否按客户端标识细分事件实例：开启后实例键在（维度, item）之上再叠加
	// 流量的 client_id 轴（命中明细携带 client_id）；未开启即不按该轴分组。创建后不可变。
	SubdivideClientID bool `gorm:"column:subdivide_client_id;type:BOOLEAN;not null;default:false;uniqueIndex:uq_tag_event_rules_tenant_subject"`
	// SubdivideUserID 是否按用户标识细分事件实例：开启后实例键叠加流量的 user_id 轴（命中明细
	// 携带 user_id）；未开启即不按该轴分组。两个开关相互独立，可同时开启；创建后不可变。
	SubdivideUserID bool `gorm:"column:subdivide_user_id;type:BOOLEAN;not null;default:false;uniqueIndex:uq_tag_event_rules_tenant_subject"`
	// Name 规则名称
	Name string `gorm:"column:name;type:VARCHAR(255)"`
	// Enabled 是否启用该规则
	Enabled bool `gorm:"type:BOOLEAN"`
	// MatchAll 是否要求规则下所有条件均命中才触发事件；为 false（默认）时任一条件命中即触发
	MatchAll bool `gorm:"column:match_all;type:BOOLEAN;default:false"`
	// NotificationGroupID 规则绑定的通知组 ID，nil 表示未绑定，此时使用租户默认通知组；
	// 通知组删除时置空（ON DELETE SET NULL）
	NotificationGroupID *uint `gorm:"column:notification_group_id;type:INT;constraint:OnUpdate:CASCADE,OnDelete:SET NULL;"`
	// NotificationTargetID 规则直绑的通知目标 ID，nil 表示未直绑目标；用于向单个目标直接发送通知而无需建组。
	// 通知目标删除时置空（ON DELETE SET NULL）
	NotificationTargetID *uint `gorm:"column:notification_target_id;type:INT;constraint:OnUpdate:CASCADE,OnDelete:SET NULL;"`
	// SuppressWindow 规则级抑制窗口（纳秒），同一事件键在此窗口内不重复告警；0 表示不抑制（每个事件都告警）
	// 显式零值必须原样落库，故模型不设 default tag（业务默认 1 小时由 API 输入层 defaults 填充）
	SuppressWindow serializer.DurationNS `gorm:"column:suppress_window;type:BIGINT"`
	// Description 规则描述
	Description string `gorm:"column:description;type:VARCHAR(256)"`
}

// TableName 返回 TagEventRule 对应的数据库表名。
func (m *TagEventRule) TableName() string {
	return "tag_event_rules"
}

// init 函数在包初始化时执行，用于初始化布尔表达式解析器
// 使用 participle 库构建一个支持 AND、OR、NOT 操作符和括号的解析器
func init() {
	{
		tmp, err := participle.Build[BoolExpr](
			participle.Lexer(lexer.MustSimple([]lexer.SimpleRule{
				// 标识符规则: 以 Unicode 字母开头（含中文），可包含字母、数字、下划线和连字符，不能以连字符结尾。
				// 标签名可能为中文（如 "登录失败"），故用 \p{L}/\p{N} 而非仅 ASCII
				{Name: "Ident", Pattern: `[\p{L}]([\p{L}\p{N}_-]*[\p{L}\p{N}])?`},
				{Name: "Punct", Pattern: `[()]`},     // 标点符号规则: 括号
				{Name: "Whitespace", Pattern: `\s+`}, // 空白字符规则: 用于忽略空格
			})),
			participle.Elide("Whitespace"), // 忽略空白字符
		)
		if err != nil {
			// 解析器构建失败会导致程序无法启动，因为标签事件规则功能依赖表达式解析
			panic(err)
		}
		parser = tmp
	}
}

// ParseBoolExpr 解析标签组合布尔表达式，返回语法树。
// 供 tagengine 将条件表达式翻译为 ClickHouse 查询谓词复用，与 ExprValidate 使用同一解析器。
func ParseBoolExpr(expr string) (*BoolExpr, error) {
	return parser.ParseString("", expr)
}
