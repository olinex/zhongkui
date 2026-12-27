// 一致性设计（写路径）：
//   - 规则即主体：主体（模型 / 维度 / 维度值 / 两个标识细分开关）只在创建时写入，
//     创建后不可变且同租户内唯一（数据库唯一索引 uq_tag_event_rules_tenant_subject 兜底）；
//   - 任何规则写操作（创建/更新/回滚）都必须先通过条件集合校验（至少一条、条件名必填且不重复、
//     窗口与阈值范围、表达式可解析）；
//   - 创建与更新都在同一事务内写规则头并全量替换条件集合；
//   - 更新/回滚前先将当前内容（规则头 + 全部条件 JSON 快照）保存为一条新版本记录
//     （版本号 = MAX + 1），超出 MaxTagEventRuleVersions 上限时自动裁剪最旧版本。
//     主体不可变，故不进入版本快照，回滚只恢复规则头与条件集合。
package tag

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// TagEventRuleValidationError 描述单条标签事件条件的校验失败详情。
// Index 为条件在规则中的下标，Message 为该条件表达式校验失败的错误消息。
type TagEventRuleValidationError struct {
	// Index 条件在规则中的下标（从 0 开始）
	Index int `json:"index"`
	// Message 表达式校验失败的错误消息
	Message string `json:"message"`
}

// invalidTagEventRuleError 构造标签事件规则校验失败的错误响应（HTTP 400，携带逐条件校验错误详情）。
func invalidTagEventRuleError(errs []TagEventRuleValidationError) *response.CodeError {
	if errs == nil {
		errs = []TagEventRuleValidationError{}
	}
	return response.CreateCodeError(http.StatusBadRequest, response.CodeTagEventRuleInvalid, errs)
}

// TagEventRuleConditionIn 定义单条标签事件条件的请求输入结构。
// 条件只描述在规则主体上的判定口径：主体（目标模型 / 标签维度 / 维度值 / 标识细分开关）
// 由 TagEventRuleCreateIn 上提承载，条件不重复填写。
// 表达式为标签标识符的布尔组合（AND / OR / NOT / 括号），标签由 TagRule 识别产生。
// Window 上限 7 天（纳秒），Threshold 上限 1000000：防止异常值导致检测查询扫描
// 过大的时间范围或产生无意义计数，与前端 tagEventConditionSchema 保持一致。
//
// 校验分工：
//   - 单字段必填与取值范围由 binding tag 声明式校验，失败返回 1002，其详情键形如
//     `Conditions[0].Name`，已携带条件下标，前端可直接定位到出错的条件；
//   - 跨条件（同一规则内名称不得重复）与语义（表达式必须能被布尔表达式解析器解析）
//     无法用 binding 表达，由 validateTagEventRuleConditions 逐条判定，
//     失败按 TagEventRuleValidationError{Index, Message} 返回 1201。
type TagEventRuleConditionIn struct {
	// Name 条件名称，必填，长度 1~255，同一规则内不得重复
	Name string `json:"name" binding:"required,min=1,max=255"`
	// Window 时间窗口，必须大于 0 且不超过 7 天（604800000000000 纳秒）
	Window serializer.DurationNS `json:"window" binding:"gt=0,lte=604800000000000"`
	// Threshold 阈值，必须大于 0 且不超过 1000000
	Threshold int `json:"threshold" binding:"gt=0,max=1000000"`
	// Expression 标签组合布尔表达式，必填，最长 1024 字符
	Expression string `json:"expression" binding:"required,max=1024"`
	// Enabled 是否启用该条件，默认启用
	Enabled bool `json:"enabled" default:"true"`
	// Description 条件描述，最长 256 字符
	Description string `json:"description" binding:"max=256"`
}

// TagEventRuleCreateIn 定义创建标签事件规则的请求输入结构。
// 规则即主体：主体字段在创建时确定且不可变，同租户内主体唯一；租户取自请求上下文。
//
// Model 与 Dimension 均为必填：tag_summings 把同一条流量按维度（fpTcpClientSig /
// fpTcpServerSig / api）展开为多行且每行带同一份标签，不带维度过滤的计数会把同一条
// 请求重复计入（最多 3 次），阈值失去意义；维度取值又由目标模型的元信息定义，
// 故模型同样必填。Item 允许为空，表示该维度值不限（事件按实际维度值分实例）。
type TagEventRuleCreateIn struct {
	// Model 规则主体的目标模型类型键，必填（如
	// zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"required,max=255,enum=tagRuleModel"`
	// Dimension 规则主体的标签维度类型，必填（如 "fpTcpClientSig"）；取值来自枚举类 tagEventDimension
	Dimension models.Dimension `json:"dimension" binding:"required,max=128,enum=tagEventDimension"`
	// Item 规则主体的标签维度具体值（如具体的指纹签名串），为空表示该维度值不限
	Item string `json:"item" binding:"max=255"`
	// SubdivideClientID 是否按客户端标识细分事件实例：开启后实例键在（维度, item）之上
	// 再叠加流量的 client_id 轴，检测 SQL 增加分组列，命中明细携带该标识值
	SubdivideClientID bool `json:"subdivideClientID" default:"false"`
	// SubdivideUserID 是否按用户标识细分事件实例：开启后实例键再叠加 user_id 轴，
	// 命中明细携带该标识值。两个开关相互独立，可同时开启
	SubdivideUserID bool `json:"subdivideUserID" default:"false"`
	// Name 规则名称，必填，长度 1~255
	Name string `json:"name" binding:"required,min=1,max=255"`
	// Description 规则描述，最长 256 字符
	Description string `json:"description" binding:"max=256"`
	// MatchAll 是否要求规则下所有条件均命中才触发事件；为 false（默认）时任一条件命中即触发
	MatchAll bool `json:"matchAll" default:"false"`
	// SuppressWindow 规则级抑制窗口（纳秒），0 表示不抑制，默认 1 小时；上限 7 天
	SuppressWindow serializer.DurationNS `json:"suppressWindow" default:"3600000000000" binding:"min=0,max=604800000000000"`
	// Enabled 是否启用，默认启用
	Enabled bool `json:"enabled" default:"true"`
	// NotificationGroupID 规则绑定的通知组 ID，nil 表示未绑定（使用租户默认组）。
	// 与 NotificationTargetID 互斥，二者至多一个非 nil；通知目标优先级高于通知组。
	NotificationGroupID *uint `json:"notificationGroupID"`
	// NotificationTargetID 规则直绑的通知目标 ID，nil 表示未直绑目标。
	// 与 NotificationGroupID 互斥；非 nil 时将直接向该目标发送而绕过通知组。
	NotificationTargetID *uint `json:"notificationTargetID"`
	// Conditions 条件列表，至少一条（同一规则内条件名不得重复）
	Conditions []*TagEventRuleConditionIn `json:"conditions" binding:"required,min=1,dive"`
}

// TagEventRuleUpdateIn 定义更新标签事件规则的请求输入结构。
// 规则名称与主体均不可变（主体不可变：需要更换主体时只能新建规则），
// 仅允许调整描述、匹配策略、启用状态、通知绑定与条件集合。
type TagEventRuleUpdateIn struct {
	// Description 规则描述，最长 256 字符
	Description string `json:"description" binding:"max=256"`
	// MatchAll 是否要求规则下所有条件均命中才触发事件
	MatchAll bool `json:"matchAll"`
	// SuppressWindow 规则级抑制窗口（纳秒），0 表示不抑制；上限 7 天
	SuppressWindow serializer.DurationNS `json:"suppressWindow" binding:"min=0,max=604800000000000"`
	// Enabled 是否启用
	Enabled bool `json:"enabled"`
	// NotificationGroupID 规则绑定的通知组 ID，nil 表示未绑定（使用租户默认组）。
	// 与 NotificationTargetID 互斥，二者至多一个非 nil。
	NotificationGroupID *uint `json:"notificationGroupID"`
	// NotificationTargetID 规则直绑的通知目标 ID，nil 表示未直绑目标。与 NotificationGroupID 互斥。
	NotificationTargetID *uint `json:"notificationTargetID"`
	// Conditions 条件列表，至少一条（更新后完全替换既有条件，主体保持不变）
	Conditions []*TagEventRuleConditionIn `json:"conditions" binding:"required,min=1,dive"`
}

// TagEventRuleConditionOut 定义单条标签事件条件的输出结构。
// 嵌入 BaseItemOut 携带审计字段，业务字段与 TagEventRuleConditionIn 一一对应：
// 条件只含自身判定口径，主体字段由所属规则的输出结构承载。
type TagEventRuleConditionOut struct {
	utils.BaseItemOut
	// Name 条件名称
	Name string `json:"name"`
	// Window 时间窗口
	Window serializer.DurationNS `json:"window"`
	// Threshold 阈值
	Threshold int `json:"threshold"`
	// Expression 标签组合布尔表达式
	Expression string `json:"expression"`
	// Enabled 是否启用该条件
	Enabled bool `json:"enabled"`
	// Description 条件描述
	Description string `json:"description"`
}

// TagEventRuleBaseDetailOut 定义标签事件规则的基础详情输出结构。
// 包含规则的标识字段、主体字段与审计字段，用于列表和详情场景的公共部分。
type TagEventRuleBaseDetailOut struct {
	utils.BaseItemOut
	// Model 规则主体的目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model"`
	// Dimension 规则主体的标签维度类型，取值来自枚举类 tagEventDimension
	Dimension models.Dimension `json:"dimension"`
	// Item 规则主体的标签维度具体值，为空表示该维度值不限
	Item string `json:"item"`
	// SubdivideClientID 是否按客户端标识细分事件实例
	SubdivideClientID bool `json:"subdivideClientID"`
	// SubdivideUserID 是否按用户标识细分事件实例
	SubdivideUserID bool `json:"subdivideUserID"`
	// Name 规则名称
	Name string `json:"name"`
	// Description 规则描述
	Description string `json:"description"`
	// MatchAll 是否要求所有条件均命中才触发事件
	MatchAll bool `json:"matchAll"`
	// SuppressWindow 规则级抑制窗口（纳秒），0 表示不抑制
	SuppressWindow serializer.DurationNS `json:"suppressWindow"`
	// Enabled 是否启用
	Enabled bool `json:"enabled"`
}

// TagEventRuleDetailOut 定义标签事件规则的完整详情输出结构。
// 在基础详情之上附加全部条件与版本统计信息。
type TagEventRuleDetailOut struct {
	TagEventRuleBaseDetailOut
	// NotificationGroupID 规则绑定的通知组 ID，nil 表示未绑定（使用租户默认组）。
	// 仅详情返回，列表不展示。
	NotificationGroupID *uint `json:"notificationGroupID"`
	// NotificationTargetID 规则直绑的通知目标 ID，nil 表示未直绑目标。仅详情返回，列表不展示。
	NotificationTargetID *uint `json:"notificationTargetID"`
	// Conditions 规则下的全部条件
	Conditions []*TagEventRuleConditionOut `json:"conditions"`
	// Version 最新历史版本号，0 表示尚无历史版本
	Version uint `json:"version"`
	// VersionCount 历史版本总数
	VersionCount int64 `json:"versionCount"`
}

// TagEventRuleListOut 定义标签事件规则列表的输出项结构。
// 嵌入 BaseTotalOut 以支持分页总数统计。
type TagEventRuleListOut struct {
	TagEventRuleBaseDetailOut
	utils.BaseTotalOut
}

// TagEventRuleVersionOut 定义标签事件规则历史版本的输出结构。
// 存储规则在快照时刻的完整内容，条件从 JSON 文本快照解析而来。
type TagEventRuleVersionOut struct {
	utils.BaseItemOut
	// RuleID 所属标签事件规则 ID
	RuleID uint `json:"ruleID"`
	// Version 版本号，同一规则内从 1 递增
	Version uint `json:"version"`
	// Name 快照时刻的规则名称
	Name string `json:"name"`
	// MatchAll 快照时刻是否要求所有条件均命中才触发事件
	MatchAll bool `json:"matchAll"`
	// SuppressWindow 快照时刻的规则级抑制窗口（纳秒），0 表示不抑制
	SuppressWindow serializer.DurationNS `json:"suppressWindow"`
	// Description 快照时刻的规则描述
	Description string `json:"description"`
	// Conditions 快照时刻的全部条件（从 JSON 文本快照解析）
	Conditions []*TagEventRuleConditionOut `json:"conditions"`
}

// TagEventRuleValidateIn 定义标签事件规则表达式语法校验的请求输入结构。
type TagEventRuleValidateIn struct {
	// Expression 待校验的标签组合布尔表达式，最长 1024 字符（与条件入参上限一致）
	Expression string `json:"expression" binding:"required,max=1024"`
}

// TagEventRuleValidateOut 定义标签事件规则表达式语法校验的结果输出结构。
type TagEventRuleValidateOut struct {
	// Valid 是否通过语法校验
	Valid bool `json:"valid"`
	// Refined 校验通过时精炼后的标准表达式（去除多余空格）
	Refined string `json:"refined"`
	// Error 校验失败时的错误消息，合法时为空
	Error string `json:"error"`
}

// TagEventRuleDryRunIn 定义标签事件规则 dry-run 的请求输入结构。
// 针对一条候选规则（不落库，结构与创建入参一致：主体 + 条件集合），
// 在指定时间点执行一次事件检测并按主体实例聚合输出命中事件。
type TagEventRuleDryRunIn struct {
	// Model 规则主体的目标模型类型键，必填，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"required,max=255,enum=tagRuleModel"`
	// Dimension 规则主体的标签维度类型，必填，取值来自枚举类 tagEventDimension
	Dimension models.Dimension `json:"dimension" binding:"required,max=128,enum=tagEventDimension"`
	// Item 规则主体的标签维度具体值，为空表示该维度值不限
	Item string `json:"item" binding:"max=255"`
	// SubdivideClientID 是否按客户端标识细分事件实例
	SubdivideClientID bool `json:"subdivideClientID" default:"false"`
	// SubdivideUserID 是否按用户标识细分事件实例
	SubdivideUserID bool `json:"subdivideUserID" default:"false"`
	// Name 候选规则名称，必填，长度 1~255
	Name string `json:"name" binding:"required,min=1,max=255"`
	// MatchAll 是否要求所有条件均命中才触发事件，默认 false
	MatchAll bool `json:"matchAll" default:"false"`
	// Enabled 是否启用，默认启用；停用时直接返回空事件列表
	Enabled bool `json:"enabled" default:"true"`
	// Time 检测时间点，可选；零值时使用服务器当前时间
	Time time.Time `json:"time"`
	// Conditions 候选条件列表，至少一条
	Conditions []*TagEventRuleConditionIn `json:"conditions" binding:"required,min=1,dive"`
}

// TagEventRuleDryRunOut 定义标签事件规则 dry-run 的结果输出结构。
type TagEventRuleDryRunOut struct {
	// RuleName 规则名称
	RuleName string `json:"ruleName"`
	// MatchAll 是否要求所有条件均命中才触发事件
	MatchAll bool `json:"matchAll"`
	// DetectedAt 检测时间点
	DetectedAt time.Time `json:"detectedAt"`
	// Events 检测命中的标签事件列表
	Events []*tagengine.TagEventRecord `json:"events"`
}

// TagEventRuleListGet 处理获取标签事件规则列表的请求。
// 支持分页、排序与过滤（时间/名称/匹配策略/启用状态），仅返回当前租户内的规则。
func TagEventRuleListGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in views.TagEventRuleListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	var items []*TagEventRuleListOut
	db := deps.Core.Database(c).Model(&tag.TagEventRule{}).Where("tenant_name = ?", tenant)
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **TagEventRuleListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// TagEventRuleDetailGet 处理获取标签事件规则详情的请求。
// 返回规则的完整内容（含全部条件）与最新历史版本号、版本总数；仅允许访问当前租户内的规则。
func TagEventRuleDetailGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	db := deps.Core.Database(c)
	instance := tag.TagEventRule{}
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	conds, err := loadTagEventRuleConditions(db, instance.ID)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 单条 SQL 同时统计历史版本总数与最新版本号（Where 条件一致，避免两次查询）
	var stat struct {
		VersionCount int64 `gorm:"column:version_count"`
		MaxVersion   uint  `gorm:"column:max_version"`
	}
	if err := db.Model(&tag.TagEventRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", instance.ID, tenant).
		Select("COUNT(*) AS version_count", "COALESCE(MAX(version), 0) AS max_version").
		Scan(&stat).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	conditionOuts := make([]*TagEventRuleConditionOut, 0, len(conds))
	for _, cond := range conds {
		out := newTagEventRuleConditionOut(cond)
		conditionOuts = append(conditionOuts, &out)
	}
	response.SimpleOK.AbortWithGinW(c, TagEventRuleDetailOut{
		TagEventRuleBaseDetailOut: newTagEventRuleBaseDetailOut(&instance),
		NotificationGroupID:       instance.NotificationGroupID,
		NotificationTargetID:      instance.NotificationTargetID,
		Conditions:                conditionOuts,
		Version:                   stat.MaxVersion,
		VersionCount:              stat.VersionCount,
	})
}

// TagEventRuleCreate 处理创建标签事件规则的请求。
// 创建前校验条件集合（表达式语法等），并校验同租户同主体唯一性；
// 规则与条件在同一事务内落库，主体字段只写入规则头。
func TagEventRuleCreate(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagEventRuleCreateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if !validateTagEventRuleNotification(c, deps, tenant, in.NotificationGroupID, in.NotificationTargetID) {
		return
	}
	if !validateTagEventRuleConditions(c, in.Conditions) {
		return
	}
	instance := &tag.TagEventRule{
		TenantName:           tenant,
		Model:                in.Model,
		Dimension:            in.Dimension,
		Item:                 in.Item,
		SubdivideClientID:    in.SubdivideClientID,
		SubdivideUserID:      in.SubdivideUserID,
		Name:                 in.Name,
		Description:          in.Description,
		MatchAll:             in.MatchAll,
		SuppressWindow:       in.SuppressWindow,
		Enabled:              in.Enabled,
		NotificationGroupID:  in.NotificationGroupID,
		NotificationTargetID: in.NotificationTargetID,
	}
	db := deps.Core.Database(c)
	// 主体唯一性：同租户同主体内至多一条规则；唯一索引是兜底，这里先查以给出可读拒绝原因
	if err := ensureTagEventRuleSubjectUnique(db, instance); err != nil {
		abortTagRuleWriteError(c, err)
		return
	}
	conds := newTagEventRuleConditions(in.Conditions)
	if err := db.Transaction(func(tx *database.DB) error {
		if err := tx.Create(instance).Error; err != nil {
			// 并发创建同主体规则时由唯一索引 uq_tag_event_rules_tenant_subject 拦截，
			// 冲突统一规约为「同主体规则已存在」（1207）
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return response.CreateTagEventRuleSubjectConflictError()
			}
			return errors.WithStack(err)
		}
		for _, cond := range conds {
			cond.TagEventRuleID = instance.ID
			if err := tx.Create(cond).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		return nil
	}); err != nil {
		abortTagRuleWriteError(c, err)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// TagEventRuleUpdate 处理更新标签事件规则的请求。
// 更新前先将当前内容（含全部条件）快照为新版本；随后校验条件集合并全量替换。
// 主体字段不在入参中（主体不可变），仅规则头与条件集合可调整。
// 仅允许更新当前租户内的规则。
func TagEventRuleUpdate(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	db := deps.Core.Database(c)
	instance := tag.TagEventRule{}
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	var in TagEventRuleUpdateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if !validateTagEventRuleNotification(c, deps, tenant, in.NotificationGroupID, in.NotificationTargetID) {
		return
	}
	// 构造候选内容用于校验
	candidate := instance
	candidate.Description = in.Description
	candidate.MatchAll = in.MatchAll
	candidate.SuppressWindow = in.SuppressWindow
	candidate.Enabled = in.Enabled
	candidate.NotificationGroupID = in.NotificationGroupID
	candidate.NotificationTargetID = in.NotificationTargetID
	if !validateTagEventRuleConditions(c, in.Conditions) {
		return
	}
	newConds := newTagEventRuleConditions(in.Conditions)
	// 事务内：快照当前内容 → 更新规则头 → 重建条件集合 → 裁剪超限版本
	if err := db.Transaction(func(tx *database.DB) error {
		currentConds, err := loadTagEventRuleConditions(tx, instance.ID)
		if err != nil {
			return errors.WithStack(err)
		}
		if err := snapshotTagEventRuleVersion(tx, &instance, currentConds); err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Model(&tag.TagEventRule{}).Where("id = ? AND tenant_name = ?", instance.ID, tenant).Updates(map[string]any{
			"description":            candidate.Description,
			"match_all":              candidate.MatchAll,
			"suppress_window":        candidate.SuppressWindow,
			"enabled":                candidate.Enabled,
			"notification_group_id":  candidate.NotificationGroupID,
			"notification_target_id": candidate.NotificationTargetID,
		}).Error; err != nil {
			return errors.WithStack(err)
		}
		// 显式删除既有条件
		if err := tx.Where("tag_event_rule_id = ?", instance.ID).Delete(&tag.TagEventCondition{}).Error; err != nil {
			return errors.WithStack(err)
		}
		for _, cond := range newConds {
			cond.TagEventRuleID = instance.ID
		}
		if err := tx.Create(&newConds).Error; err != nil {
			return errors.WithStack(err)
		}
		return pruneTagEventRuleVersions(tx, instance.ID, tenant)
	}); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// TagEventRuleBatchIn 批量操作标签事件规则的请求输入结构。
// Ids 接受标量（单个 ID）或数组（多个 ID）。
type TagEventRuleBatchIn struct {
	// Ids 待操作的标签事件规则主键列表
	Ids views.FlexList[uint64] `json:"ids"`
}

// TagEventRuleBatchDelete 批量删除标签事件规则。
// 逐条复用原 tagEventRuleDelete 的事务级联（条件 + 版本）语义；
// 规则不存在（或不属于当前租户）视为成功跳过（幂等）。
func TagEventRuleBatchDelete(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagEventRuleBatchIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	ids := []uint64(in.Ids)
	if !views.ValidFlexLen(c, ids) {
		return
	}
	db := deps.Core.Database(c)
	views.BatchExecute(c, ids,
		func(id uint64) string { return strconv.FormatUint(id, 10) },
		func(id uint64) error {
			instance := tag.TagEventRule{}
			if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil // 不存在视为成功跳过
				}
				return errors.WithStack(err)
			}
			return db.Transaction(func(tx *database.DB) error {
				// 显式级联删除条件与历史版本
				if err := tx.Where("tag_event_rule_id = ?", instance.ID).Delete(&tag.TagEventCondition{}).Error; err != nil {
					return errors.WithStack(err)
				}
				if err := tx.Where("rule_id = ? AND tenant_name = ?", instance.ID, tenant).Delete(&tag.TagEventRuleVersion{}).Error; err != nil {
					return errors.WithStack(err)
				}
				return tx.Where("id = ? AND tenant_name = ?", instance.ID, tenant).Delete(&tag.TagEventRule{}).Error
			})
		},
	)
}

// TagEventRuleBatchSetEnabled 批量启用/停用标签事件规则。
// 逐条复用原 tagEventRuleSetEnabled 语义：幂等短路（已处于目标状态直接成功）+ Update；
// 规则不存在（或不属于当前租户）视为成功跳过（幂等）。
// 事件规则不涉及引擎编译，直接更新启用状态。
func TagEventRuleBatchSetEnabled(enabled bool) views.HandlerFunc {
	return func(c *gin.Context, deps views.Deps) {
		tenant, ok := middlewares.RequireTenant(c)
		if !ok {
			return
		}
		var in TagEventRuleBatchIn
		if err := c.ShouldBindBodyWithJSON(&in); err != nil {
			response.CreateBadBodyError(err).AbortWithGinH(c)
			return
		}
		ids := []uint64(in.Ids)
		if !views.ValidFlexLen(c, ids) {
			return
		}
		db := deps.Core.Database(c)
		views.BatchExecute(c, ids,
			func(id uint64) string { return strconv.FormatUint(id, 10) },
			func(id uint64) error {
				instance := tag.TagEventRule{}
				if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return nil // 不存在视为成功跳过
					}
					return errors.WithStack(err)
				}
				if instance.Enabled == enabled {
					return nil // 幂等短路
				}
				return db.Model(&tag.TagEventRule{}).
					Where("id = ? AND tenant_name = ?", instance.ID, tenant).
					Update("enabled", enabled).Error
			},
		)
	}
}

// TagEventRuleValidate 处理标签事件规则表达式语法校验的请求。
// 仅校验传入的表达式，返回精炼后的标准表达式或错误消息；HTTP 200 表达业务结果。
func TagEventRuleValidate(c *gin.Context) {
	var in TagEventRuleValidateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	out := TagEventRuleValidateOut{}
	if expr, err := tag.ParseBoolExpr(in.Expression); err != nil {
		out.Valid = false
		out.Error = err.Error()
	} else {
		out.Valid = true
		out.Refined = expr.String()
	}
	response.SimpleOK.AbortWithGinW(c, out)
}

// TagEventRuleVersionList 处理获取标签事件规则历史版本列表的请求。
// 返回该规则的全部历史版本，按版本号倒序；仅允许访问当前租户内的规则版本。
func TagEventRuleVersionList(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	db := deps.Core.Database(c)
	// 确认规则存在且属于当前租户
	var count int64
	if err := db.Model(&tag.TagEventRule{}).
		Where("id = ? AND tenant_name = ?", id, tenant).Count(&count).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if count == 0 {
		response.ErrDefaultPageNotFound.AbortWithGinH(c)
		return
	}
	var records []*tag.TagEventRuleVersion
	if err := db.Model(&tag.TagEventRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", id, tenant).
		Order("version DESC").
		Find(&records).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	versions := make([]*TagEventRuleVersionOut, 0, len(records))
	for _, record := range records {
		conds, err := unmarshalConditions(record.Conditions)
		if err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		versions = append(versions, &TagEventRuleVersionOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        record.ID,
				CreatedAt: record.CreatedAt,
				UpdatedAt: record.UpdatedAt,
			},
			RuleID:         record.RuleID,
			Version:        record.Version,
			Name:           record.Name,
			MatchAll:       record.MatchAll,
			SuppressWindow: record.SuppressWindow,
			Description:    record.Description,
			Conditions:     conds,
		})
	}
	response.SimpleOK.AbortWithGinW(c, gin.H{"items": versions})
}

// TagEventRuleVersionRollback 处理标签事件规则回滚的请求。
// 将规则回滚到指定历史版本：回滚前先快照当前内容，再从目标版本解析并校验条件，
// 校验通过后落库并重建条件集合。
// 仅允许回滚当前租户内的规则。
func TagEventRuleVersionRollback(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	versionStr := c.Param("version")
	version, err := strconv.ParseUint(versionStr, 10, 64)
	if err != nil {
		response.CreateBadUrlParamError("badUrlParam", "version", err).AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)
	instance := tag.TagEventRule{}
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	target := tag.TagEventRuleVersion{}
	if err := db.
		Where("rule_id = ? AND version = ? AND tenant_name = ?", id, version, tenant).
		First(&target).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 从目标版本快照解析条件并校验条件集合；主体不可变，故快照中不含主体字段
	targetConds, err := unmarshalConditions(target.Conditions)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	condIns := make([]*TagEventRuleConditionIn, 0, len(targetConds))
	for _, cond := range targetConds {
		condIns = append(condIns, &TagEventRuleConditionIn{
			Name:        cond.Name,
			Window:      cond.Window,
			Threshold:   cond.Threshold,
			Expression:  cond.Expression,
			Enabled:     cond.Enabled,
			Description: cond.Description,
		})
	}
	if !validateTagEventRuleConditions(c, condIns) {
		return
	}
	// 构造回滚后的规则头与条件集合（主体保持创建时取值）
	candidate := instance
	candidate.Name = target.Name
	candidate.MatchAll = target.MatchAll
	candidate.SuppressWindow = target.SuppressWindow
	candidate.Description = target.Description
	newConds := newTagEventRuleConditions(condIns)
	// 事务内：快照当前内容 → 回滚目标版本内容 → 重建条件集合 → 裁剪超限版本
	if err := db.Transaction(func(tx *database.DB) error {
		currentConds, err := loadTagEventRuleConditions(tx, instance.ID)
		if err != nil {
			return errors.WithStack(err)
		}
		if err := snapshotTagEventRuleVersion(tx, &instance, currentConds); err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Model(&tag.TagEventRule{}).Where("id = ? AND tenant_name = ?", instance.ID, tenant).Updates(map[string]any{
			"name":            candidate.Name,
			"match_all":       candidate.MatchAll,
			"suppress_window": candidate.SuppressWindow,
			"description":     candidate.Description,
		}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where("tag_event_rule_id = ?", instance.ID).Delete(&tag.TagEventCondition{}).Error; err != nil {
			return errors.WithStack(err)
		}
		for _, cond := range newConds {
			cond.TagEventRuleID = instance.ID
		}
		if err := tx.Create(&newConds).Error; err != nil {
			return errors.WithStack(err)
		}
		return pruneTagEventRuleVersions(tx, instance.ID, tenant)
	}); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// TagEventRuleDryRun 处理标签事件规则 dry-run 的请求。
// 针对一条候选规则（不落库），先逐条件校验表达式，再于指定时间点执行一次事件检测；
// 仅将启用条件映射为 DetectionCondition 参与检测，禁用或空条件时直接返回空事件列表。
func TagEventRuleDryRun(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagEventRuleDryRunIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 先校验条件集合，失败直接返回，避免无效条件进入检测
	if !validateTagEventRuleConditions(c, in.Conditions) {
		return
	}
	now := in.Time
	if now.IsZero() {
		now = time.Now()
	}
	out := TagEventRuleDryRunOut{
		RuleName:   in.Name,
		MatchAll:   in.MatchAll,
		DetectedAt: now,
		Events:     []*tagengine.TagEventRecord{},
	}
	if !in.Enabled {
		response.SimpleOK.AbortWithGinW(c, out)
		return
	}
	// 仅启用条件参与检测；条件 ID 用下标 + 1 派生，同一候选规则内唯一
	conds := make([]tagengine.DetectionCondition, 0, len(in.Conditions))
	for index, cond := range in.Conditions {
		if !cond.Enabled {
			continue
		}
		conds = append(conds, tagengine.DetectionCondition{
			ConditionID:   uint(index + 1),
			ConditionName: cond.Name,
			Window:        cond.Window,
			Threshold:     cond.Threshold,
			Expression:    cond.Expression,
		})
	}
	if len(conds) == 0 {
		response.SimpleOK.AbortWithGinW(c, out)
		return
	}
	// 候选规则：RuleID 置 0 表示未落库；主体原样透传，使 dry-run 的实例聚合与
	// 规则落库后一致；抑制窗口不参与检测（0 = 不抑制）
	rules := []tagengine.DetectionRule{{
		Tenant:   tenant,
		RuleID:   0,
		RuleName: in.Name,
		MatchAll: in.MatchAll,
		Subject: tagengine.DetectionSubject{
			Model:             in.Model,
			Dimension:         in.Dimension,
			Item:              in.Item,
			SubdivideClientID: in.SubdivideClientID,
			SubdivideUserID:   in.SubdivideUserID,
		},
		Conditions: conds,
	}}
	// 条件级统计仅用于检测任务埋点，dry-run 只输出按实例聚合的事件
	events, _, err := tagengine.DetectWithStats(c, deps.Raw.Database(c), rules, now)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if events == nil {
		events = []*tagengine.TagEventRecord{}
	}
	out.Events = events
	response.SimpleOK.AbortWithGinW(c, out)
}

// newTagEventRuleBaseDetailOut 将 TagEventRule 转换为基础详情输出结构。
func newTagEventRuleBaseDetailOut(rule *tag.TagEventRule) TagEventRuleBaseDetailOut {
	return TagEventRuleBaseDetailOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        rule.ID,
			CreatedAt: rule.CreatedAt,
			UpdatedAt: rule.UpdatedAt,
		},
		Model:             rule.Model,
		Dimension:         rule.Dimension,
		Item:              rule.Item,
		SubdivideClientID: rule.SubdivideClientID,
		SubdivideUserID:   rule.SubdivideUserID,
		Name:              rule.Name,
		Description:       rule.Description,
		MatchAll:          rule.MatchAll,
		SuppressWindow:    rule.SuppressWindow,
		Enabled:           rule.Enabled,
	}
}

// newTagEventRuleConditionOut 将 TagEventCondition 转换为条件输出结构。
func newTagEventRuleConditionOut(cond *tag.TagEventCondition) TagEventRuleConditionOut {
	return TagEventRuleConditionOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        cond.ID,
			CreatedAt: cond.CreatedAt,
			UpdatedAt: cond.UpdatedAt,
		},
		Name:        cond.Name,
		Window:      cond.Window,
		Threshold:   cond.Threshold,
		Expression:  cond.Expression,
		Enabled:     cond.Enabled,
		Description: cond.Description,
	}
}

// newTagEventRuleConditions 将请求输入的条件列表转换为标签事件条件模型列表。
// 归属字段（TagEventRuleID）由调用方在落库前填充；租户与主体随所属规则承载，条件不冗余存储。
func newTagEventRuleConditions(in []*TagEventRuleConditionIn) []*tag.TagEventCondition {
	conds := make([]*tag.TagEventCondition, 0, len(in))
	for _, cond := range in {
		conds = append(conds, &tag.TagEventCondition{
			Name:        cond.Name,
			Window:      cond.Window,
			Threshold:   cond.Threshold,
			Expression:  cond.Expression,
			Enabled:     cond.Enabled,
			Description: cond.Description,
		})
	}
	return conds
}

// 条件集合语义校验的 i18n 消息键（登记在 locales 的 [error] 表）。
// 单字段的必填与取值范围由 binding tag 声明式校验（失败为 1002，详情键带条件下标），
// 此处只承载 binding 无法表达的跨条件与语义约束。
const (
	// msgTagEventRuleConditionNameDuplicated 同一规则内条件名重复
	msgTagEventRuleConditionNameDuplicated = "error.tagEventRuleConditionNameDuplicated"
)

// localizeTagEventRuleMessage 按请求语言翻译条件校验提示；键未登记时回退为消息键本身。
func localizeTagEventRuleMessage(c *gin.Context, msgID string) string {
	return (&response.DetailContext{MsgID: msgID}).Localize(response.GetLocalizer(c))
}

// validateTagEventRuleConditions 校验 binding 无法表达的条件集合约束：
//   - 同一规则内条件名不得重复（跨元素约束）；
//   - 表达式能被标签布尔表达式解析器解析（语义约束）。
//
// 单字段的必填与取值范围已由 TagEventRuleConditionIn 的 binding tag 声明式校验，
// 空集合由 Conditions 的 `required,min=1` 拦截，故此处不再重复判定。
// 全部合法返回 true；任一失败时构造逐条件错误详情（Index=条件下标、Message=失败原因）
// 并中断请求后返回 false。
func validateTagEventRuleConditions(c *gin.Context, conds []*TagEventRuleConditionIn) bool {
	errs := make([]TagEventRuleValidationError, 0)
	nameIndexOf := make(map[string]int, len(conds))
	for index, cond := range conds {
		if _, dup := nameIndexOf[cond.Name]; dup {
			errs = append(errs, TagEventRuleValidationError{
				Index:   index,
				Message: localizeTagEventRuleMessage(c, msgTagEventRuleConditionNameDuplicated),
			})
		} else {
			nameIndexOf[cond.Name] = index
		}
		if _, err := tagengine.TranslateExpression(cond.Expression); err != nil {
			errs = append(errs, TagEventRuleValidationError{Index: index, Message: err.Error()})
		}
	}
	if len(errs) == 0 {
		return true
	}
	invalidTagEventRuleError(errs).AbortWithGinH(c)
	return false
}

// ensureTagEventRuleSubjectUnique 校验规则主体的唯一性：同租户下
// （模型, 维度, 维度值, 两个细分开关）完全相同的规则至多一条。
// 数据库唯一索引 uq_tag_event_rules_tenant_subject 是兜底，写路径先查以给出可读拒绝原因。
func ensureTagEventRuleSubjectUnique(db *database.DB, rule *tag.TagEventRule) error {
	var count int64
	if err := db.Model(&tag.TagEventRule{}).
		Where("tenant_name = ? AND model = ? AND dimension = ? AND item = ? AND subdivide_client_id = ? AND subdivide_user_id = ?",
			rule.TenantName, rule.Model, rule.Dimension, rule.Item, rule.SubdivideClientID, rule.SubdivideUserID).
		Count(&count).Error; err != nil {
		return errors.WithStack(err)
	}
	if count > 0 {
		return response.CreateTagEventRuleSubjectConflictError()
	}
	return nil
}

// validateTagEventRuleNotification 校验规则的通知绑定：
//   - 通知组与通知目标互斥，二者至多设置一个；
//   - 指定的通知组/通知目标必须归属于当前租户。
//
// 校验通过返回 true。不设置任何绑定是合法的（表示使用租户默认组）。
func validateTagEventRuleNotification(c *gin.Context, deps views.Deps, tenant string, groupID, targetID *uint) bool {
	if groupID != nil && targetID != nil {
		response.CreateBadBodyMessageError("tagEventRuleNotifyMutuallyExclusive").AbortWithGinH(c)
		return false
	}
	db := deps.Core.Database(c)
	if groupID != nil {
		var count int64
		if err := db.Model(&core.NotificationGroup{}).
			Where("id = ? AND tenant_name = ?", *groupID, tenant).Count(&count).Error; err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return false
		}
		if count == 0 {
			response.CreateBadBodyMessageError("tagEventRuleNotifyGroupNotFound", *groupID, tenant).AbortWithGinH(c)
			return false
		}
	}
	if targetID != nil {
		var count int64
		if err := db.Model(&core.NotificationTarget{}).
			Where("id = ? AND tenant_name = ?", *targetID, tenant).Count(&count).Error; err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return false
		}
		if count == 0 {
			response.CreateBadBodyMessageError("tagEventRuleNotifyTargetNotFound", *targetID, tenant).AbortWithGinH(c)
			return false
		}
	}
	return true
}

// tagEventConditionSnapshot 标签事件条件的 JSON 快照结构。
// json tag 与 TagEventRuleConditionOut 的业务字段一致，仅记录条件自身的业务字段，
// 不含审计字段与主体字段（主体不可变，故不进入版本快照）。
type tagEventConditionSnapshot struct {
	Name        string                `json:"name"`
	Window      serializer.DurationNS `json:"window"`
	Threshold   int                   `json:"threshold"`
	Expression  string                `json:"expression"`
	Enabled     bool                  `json:"enabled"`
	Description string                `json:"description"`
}

// marshalConditions 将条件模型列表序列化为 JSON 文本快照。
func marshalConditions(conds []*tag.TagEventCondition) (string, error) {
	snapshots := make([]*tagEventConditionSnapshot, 0, len(conds))
	for _, cond := range conds {
		snapshots = append(snapshots, &tagEventConditionSnapshot{
			Name:        cond.Name,
			Window:      cond.Window,
			Threshold:   cond.Threshold,
			Expression:  cond.Expression,
			Enabled:     cond.Enabled,
			Description: cond.Description,
		})
	}
	data, err := json.Marshal(snapshots)
	if err != nil {
		return "", errors.WithStack(err)
	}
	return string(data), nil
}

// unmarshalConditions 将 JSON 文本快照解析为条件输出结构列表。
// 快照由 marshalConditions 生成，解析失败返回错误由调用方兜底。
func unmarshalConditions(text string) ([]*TagEventRuleConditionOut, error) {
	var conds []*TagEventRuleConditionOut
	if err := json.Unmarshal([]byte(text), &conds); err != nil {
		return nil, errors.WithStack(err)
	}
	return conds, nil
}

// snapshotTagEventRuleVersion 在事务内将规则当前内容（含全部条件）快照为一条新版本记录。
// 版本号 = COALESCE(MAX(version), 0) + 1，按规则与租户隔离；条件序列化失败返回错误。
func snapshotTagEventRuleVersion(tx *database.DB, rule *tag.TagEventRule, conds []*tag.TagEventCondition) error {
	var maxVersion uint
	if err := tx.Model(&tag.TagEventRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", rule.ID, rule.TenantName).
		Select("COALESCE(MAX(version), 0)").
		Scan(&maxVersion).Error; err != nil {
		return errors.WithStack(err)
	}
	conditions, err := marshalConditions(conds)
	if err != nil {
		return errors.WithStack(err)
	}
	version := &tag.TagEventRuleVersion{
		RuleID:         rule.ID,
		TenantName:     rule.TenantName,
		Version:        maxVersion + 1,
		Name:           rule.Name,
		MatchAll:       rule.MatchAll,
		SuppressWindow: rule.SuppressWindow,
		Description:    rule.Description,
		Conditions:     conditions,
	}
	return tx.Create(version).Error
}

// pruneTagEventRuleVersions 裁剪规则的历史版本，仅保留最新 MaxTagEventRuleVersions 条。
func pruneTagEventRuleVersions(tx *database.DB, ruleID uint, tenant string) error {
	var versions []uint
	if err := tx.Model(&tag.TagEventRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", ruleID, tenant).
		Order("version DESC").
		Offset(tag.MaxTagEventRuleVersions).
		Pluck("version", &versions).Error; err != nil {
		return errors.WithStack(err)
	}
	if len(versions) == 0 {
		return nil
	}
	return tx.Where("rule_id = ? AND tenant_name = ? AND version IN ?", ruleID, tenant, versions).
		Delete(&tag.TagEventRuleVersion{}).Error
}

// loadTagEventRuleConditions 加载规则下的全部条件，按 ID 升序返回。
// 条件与规则为多对一关系，租户经规则（调用方已按租户加载）限定，无需再过滤。
func loadTagEventRuleConditions(db *database.DB, ruleID uint) ([]*tag.TagEventCondition, error) {
	var conds []*tag.TagEventCondition
	if err := db.Where("tag_event_rule_id = ?", ruleID).
		Order("id ASC").
		Find(&conds).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return conds, nil
}
