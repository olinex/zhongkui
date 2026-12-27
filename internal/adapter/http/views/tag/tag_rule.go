// 一致性设计（写路径）：
//   - 任何规则写操作（创建/更新/删除/启停/回滚）都必须先通过规则校验；
//   - DB 事务提交后，经统一配置变更总线发布受影响分组（tenant:model）的变更信号：
//     本进程绑定标签规则域时先同步失效本地编译缓存，其他进程收到事件后同样失效，
//     下次识别时按 DB 最新规则懒重编译。
package tag

import (
	// 标准库

	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/open-policy-agent/opa/v1/rego"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/plaintext"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// invalidTagRuleError 构造标签规则校验失败的错误响应（HTTP 400，携带结构化校验错误详情）。
// RegoError 明细按请求语言（Accept-Language）本地化后输出。
func invalidTagRuleError(c *gin.Context, errs []tagengine.RegoError) *response.CodeError {
	if errs == nil {
		errs = []tagengine.RegoError{}
	}
	return response.CreateCodeError(http.StatusBadRequest, response.CodeTagRuleInvalid, localizeRegoErrors(response.GetLocalizer(c), errs))
}

// localizeRegoErrors 按请求语言的 Localizer 翻译 RegoError 列表的 Message/Hint。
// tagengine 生成的条目 Message/Hint 为 i18n 消息键：Message 翻译后与 Args 渲染，
// Hint 翻译后直接替换；OPA 原生消息不是消息键，翻译不命中时原样保留。
func localizeRegoErrors(lc *i18n.Localizer, errs []tagengine.RegoError) []tagengine.RegoError {
	out := make([]tagengine.RegoError, len(errs))
	for i, e := range errs {
		if localized, err := lc.Localize(&i18n.LocalizeConfig{MessageID: e.Message}); err == nil && localized != "" {
			if len(e.Args) > 0 {
				e.Message = fmt.Sprintf(localized, e.Args...)
			} else {
				e.Message = localized
			}
		}
		if e.Hint != "" {
			if hint, err := lc.Localize(&i18n.LocalizeConfig{MessageID: e.Hint}); err == nil && hint != "" {
				e.Hint = hint
			}
		}
		out[i] = e
	}
	return out
}

// localizeInputFields 按请求语言的 Localizer 翻译输入字段元信息的 Description。
// tagengine 为每个字段标注 i18n 消息键（input.<typeKey>.<field>），这里按请求语言
// 翻译后填充 Description；翻译失败时保留空串。
func localizeInputFields(lc *i18n.Localizer, fields []tagengine.InputFieldMeta) []tagengine.InputFieldMeta {
	out := make([]tagengine.InputFieldMeta, len(fields))
	for i, field := range fields {
		if field.DescriptionKey != "" {
			if desc, err := lc.Localize(&i18n.LocalizeConfig{MessageID: field.DescriptionKey}); err == nil && desc != "" {
				field.Description = desc
			}
		}
		out[i] = field
	}
	return out
}

// localizeDimensionOptions 把模型注册的合法维度取值列表转换为下拉选项。
// 仅返回 dimension 取值本身（Value，即 snake_case 列名）；展示 label 由前端统一经
// tagEventDimension 枚举类按 enum.tagEventDimension.<取值> 翻译（与详情列/通知模板一致），
// 未命中时由前端回退展示取值。
func localizeDimensionOptions(dims []models.Dimension) []TagRuleModelDimensionOut {
	out := make([]TagRuleModelDimensionOut, 0, len(dims))
	for _, d := range dims {
		out = append(out, TagRuleModelDimensionOut{Value: string(d)})
	}
	return out
}

// invalidTagRuleRuntimeError 构造标签规则运行期样例校验失败的错误响应（HTTP 400，携带样例错误列表）。
func invalidTagRuleRuntimeError(issues []tagengine.SampleRuntimeError) *response.CodeError {
	return response.CreateCodeError(http.StatusBadRequest, response.CodeTagRuleRuntimeInvalid, issues)
}

// invalidTagRuleModelNotRegisteredError 构造标签规则目标模型未注册的错误响应（HTTP 400）。
// 未注册模型的规则引擎永不加载（按实际数据实例的类型键分组），写入时直接拒绝避免死规则。
func invalidTagRuleModelNotRegisteredError(model models.TaggableModelKey) *response.CodeError {
	return response.CreateCodeError(http.StatusBadRequest, response.CodeTagRuleModelNotRegistered, model)
}

// TagRuleCreateIn 定义创建标签规则的请求输入结构。
// 规则名称在同一个租户内的分组（model）中唯一，租户取自请求上下文。
type TagRuleCreateIn struct {
	// Name 规则名称，仅允许字母、数字、下划线、连字符，长度 1~128
	Name string `json:"name" binding:"required,min=1,max=128,alphanumspecial=_-"`
	// Description 规则描述，说明规则意图，最长 512 字符
	Description string `json:"description" binding:"max=512"`
	// Model 目标模型类型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"required,max=255,enum=tagRuleModel"`
	// Kind 规则类别：tag（标签规则）/ client_identity（客户端标识规则）/ user_identity（用户标识规则），
	// 取值来自枚举类 tagRuleKind；缺省为 tag，创建后不可变（更新与回滚入参不含该字段）
	Kind models.TagRuleKind `json:"kind" default:"tag" binding:"enum=tagRuleKind"`
	// Rego Rego 规则源码，遵循 package zki + tags contains 契约（身份规则为 package zki + identity 契约），
	// 最长 64KiB
	Rego string `json:"rego" binding:"required,max=65536"`
	// Enabled 是否启用，默认启用
	Enabled bool `json:"enabled" default:"true"`
}

// TagRuleUpdateIn 定义更新标签规则的请求输入结构。
// 规则的分组标识（Name/Model）不可变，仅允许调整描述、内容与启用状态。
type TagRuleUpdateIn struct {
	// Description 规则描述，最长 512 字符
	Description string `json:"description" binding:"max=512"`
	// Rego Rego 规则源码，遵循 package zki + tags contains 契约，最长 64KiB
	Rego string `json:"rego" binding:"required,max=65536"`
	// Enabled 是否启用
	Enabled bool `json:"enabled"`
}

// TagRuleBaseDetailOut 定义标签规则的基础详情输出结构。
// 包含规则的标识字段与审计字段，用于列表和详情场景的公共部分。
type TagRuleBaseDetailOut struct {
	utils.BaseItemOut
	// Name 规则名称
	Name string `json:"name"`
	// Description 规则描述
	Description string `json:"description"`
	// Model 目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model"`
	// Kind 规则类别，取值来自枚举类 tagRuleKind（kind 不可变，列表与详情输出沿用同一取值）
	Kind models.TagRuleKind `json:"kind"`
	// Enabled 是否启用
	Enabled bool `json:"enabled"`
}

// TagRuleDetailOut 定义标签规则的完整详情输出结构。
// 在基础详情之上附加 Rego 全文与版本统计信息。
type TagRuleDetailOut struct {
	TagRuleBaseDetailOut
	// Rego Rego 规则源码全文
	Rego string `json:"rego"`
	// Version 最新历史版本号，0 表示尚无历史版本
	Version uint `json:"version"`
	// VersionCount 历史版本总数
	VersionCount int64 `json:"versionCount"`
}

// TagRuleListOut 定义标签规则列表的输出项结构。
// 嵌入 BaseTotalOut 以支持分页总数统计。
type TagRuleListOut struct {
	TagRuleBaseDetailOut
	utils.BaseTotalOut
}

// TagRuleVersionOut 定义标签规则历史版本的输出结构。
// 存储规则在快照时刻的完整内容。
type TagRuleVersionOut struct {
	utils.BaseItemOut
	// RuleID 所属标签规则 ID
	RuleID uint `json:"ruleID"`
	// Version 版本号，同一规则内从 1 递增
	Version uint `json:"version"`
	// Name 快照时刻的规则名称
	Name string `json:"name"`
	// Description 快照时刻的规则描述
	Description string `json:"description"`
	// Model 快照时刻的目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model"`
	// Rego 快照时刻的规则源码
	Rego string `json:"rego"`
}

// TagRuleValidateIn 定义标签规则语法校验的请求输入结构。
type TagRuleValidateIn struct {
	// Rego Rego 规则源码，最长 64KiB
	Rego string `json:"rego" binding:"required,max=65536"`
	// Model 目标模型类型键，可空；非空且已注册时启用字段感知 lint（未知 input 字段进入 warnings），
	// 最长 255 字符，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"omitempty,max=255,enum=tagRuleModel"`
	// Kind 规则类别，取值来自枚举类 tagRuleKind；缺省为 tag。契约校验按该类别选择
	// 输出规则名（tag 校验 tags，身份规则校验 identity），故不携带 model 时也要按该类别的契约校验
	Kind models.TagRuleKind `json:"kind" default:"tag" binding:"enum=tagRuleKind"`
}

// TagRuleValidateOut 定义标签规则语法校验的结果输出结构。
type TagRuleValidateOut struct {
	// Valid 是否通过语法与契约校验
	Valid bool `json:"valid"`
	// Errors 校验错误列表（带行列号），合法时为空数组
	Errors []tagengine.RegoError `json:"errors"`
	// Warnings 字段感知 lint 的告警列表（warning 级），合法时为空数组
	Warnings []tagengine.RegoError `json:"warnings"`
}

// TagRuleModelIn 定义标签规则目标模型相关接口的请求输入结构。
type TagRuleModelIn struct {
	// Model 目标模型类型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"required,enum=tagRuleModel"`
}

// TagRuleModelMetadataOut 定义标签规则目标模型输入字段元信息的输出结构。
type TagRuleModelMetadataOut struct {
	// Model 目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model"`
	// Fields 输入文档扁平化字段元信息列表（按字段名排序）
	Fields []tagengine.InputFieldMeta `json:"fields"`
	// Dimensions 该模型合法标签维度选项列表（供前端 dimension 下拉使用），
	// 与 tagengine 注册表及 ClickHouse 物化视图的展开列保持一致的单一事实来源
	Dimensions []TagRuleModelDimensionOut `json:"dimensions"`
}

// TagRuleModelDimensionOut 标签维度下拉选项：Value 为 dimension 取值
// （snake_case 列名，对应 tag_summings.dimension 的存储值）。
// 展示名不在此输出：前端持有目标模型对应的 i18n 租户，按 Value 自行拼键翻译，
// 避免后端烤入具体租户前缀造成前后端耦合。
type TagRuleModelDimensionOut struct {
	// Value 维度取值（snake_case 列名）
	Value string `json:"value"`
}

// TagRuleModelSampleOut 定义标签规则目标模型系统样例的输出结构。
type TagRuleModelSampleOut struct {
	// Name 样例名称
	Name string `json:"name"`
	// Description 样例说明
	Description string `json:"description"`
	// Input 样例输入文档（目标模型实例的 JSON 反序列化结果）
	Input map[string]any `json:"input"`
}

// TagRuleModelSamplesOut 定义标签规则目标模型系统样例列表的输出结构。
type TagRuleModelSamplesOut struct {
	// Model 目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model"`
	// Items 样例列表
	Items []*TagRuleModelSampleOut `json:"items"`
}

// TagRuleFunctionOut 定义自定义 OPA 内置函数的元信息输出项。
// Description 已按请求语言翻译；Example 为可插入编辑器的用法示例文本。
type TagRuleFunctionOut struct {
	// Name 函数全名（如 sqlite.query），rego 规则中直接引用
	Name string `json:"name"`
	// Description 函数说明（按请求语言翻译后的文本）
	Description string `json:"description"`
	// Signature 人类可读的调用签名（如 sqlite.query(sql, params)）
	Signature string `json:"signature"`
	// Example 用法示例文本
	Example string `json:"example"`
}

// TagRuleFunctionsOut 定义自定义 OPA 内置函数元信息列表的输出结构。
// 供前端 Rego 编辑器实现自定义函数的关键词高亮、悬停签名提示与自动补全。
type TagRuleFunctionsOut struct {
	// Functions 自定义函数元信息列表
	Functions []TagRuleFunctionOut `json:"functions"`
}

// TagRuleSqliteColumnOut 定义 sqlite vtable 数据源的一个列元信息。
type TagRuleSqliteColumnOut struct {
	// Name 列名（与数据源 schema 声明一致）
	Name string `json:"name"`
	// Type 值类型（string/number/boolean/blob/any）
	Type string `json:"type"`
}

// TagRuleSqliteDatasourceOut 定义已注册为 sqlite vtable 的第三方数据源元信息。
type TagRuleSqliteDatasourceOut struct {
	// Name 数据源名（rego 中 sqlite.query 引用的裸名表名）
	Name string `json:"name"`
	// Columns 该数据源的列定义列表
	Columns []TagRuleSqliteColumnOut `json:"columns"`
}

// TagRuleSqliteMetaOut 定义 sqlite 语句编辑器元信息的输出结构。
// 供前端 Rego 编辑器对 sqlite.query 内的 SQL 语句实现表名/列名补全与提示。
type TagRuleSqliteMetaOut struct {
	// Datasources 当前租户已注册数据源的 schema 列表
	Datasources []TagRuleSqliteDatasourceOut `json:"datasources"`
}

// TagRuleDryRunRegoIn 定义 dry-run 的单条候选规则输入结构。
// Name 允许为空：dry-run 面向草稿阶段，规则可能尚未命名，为空时经 defaults 库以占位名兜底。
type TagRuleDryRunRegoIn struct {
	// Name 候选规则名称（可为空，dry-run 不落库，缺省以 "draft" 兜底）
	Name string `json:"name" default:"draft" binding:"omitempty,min=1,max=128,alphanumspecial=_-"`
	// Rego 候选规则 Rego 源码，最长 64KiB
	Rego string `json:"rego" binding:"required,max=65536"`
}

// TagRuleDryRunRuleIn 定义标签规则单规则 dry-run 的请求输入结构。
// 仅针对一条候选规则（不落库、不影响引擎缓存），经 CompileRule 编译后评估，
// input 为规则评估所需的 JSON 输入文档。
type TagRuleDryRunRuleIn struct {
	TagRuleDryRunRegoIn
	// Model 目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"required,enum=tagRuleModel"`
	// Kind 规则类别，取值来自枚举类 tagRuleKind；缺省为 tag。身份规则按 identity 契约编译并
	// 输出提取到的标识值，标签规则按 tags 契约编译并输出标签集合
	Kind models.TagRuleKind `json:"kind" default:"tag" binding:"enum=tagRuleKind"`
	// Input 规则评估的 JSON 输入文档
	Input map[string]any `json:"input" binding:"required"`
}

// TagRuleDryRunGroupIn 定义标签规则规则组 dry-run 的请求输入结构。
// 针对一组候选规则（不落库、不影响引擎缓存），经 CompileGroup 编译后评估，
// input 为规则评估所需的 JSON 输入文档。
type TagRuleDryRunGroupIn struct {
	// Model 目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"required,enum=tagRuleModel"`
	// Kind 规则类别，取值来自枚举类 tagRuleKind；缺省为 tag。组内规则必须同属该类别
	// （组级编译只合并同 kind 的规则），身份规则输出提取到的标识值
	Kind models.TagRuleKind `json:"kind" default:"tag" binding:"enum=tagRuleKind"`
	// Rules 候选规则列表
	Rules []*TagRuleDryRunRegoIn `json:"rules" binding:"required,min=1"`
	// Input 规则评估的 JSON 输入文档
	Input map[string]any `json:"input" binding:"required"`
}

// TagRuleDryRunRuleOut 单条规则的 dry-run 评估输出。
type TagRuleDryRunRuleOut struct {
	// Tags 该规则产出的标签（去重排序）；身份规则不产出标签，固定为空数组
	Tags []string `json:"tags"`
	// Identity 该规则提取到的标识值；仅身份规则有值，标签规则为空串
	Identity string `json:"identity"`
	// Duration 该规则评估耗时
	Duration serializer.DurationNS `json:"duration"`
	// Error 该规则评估的错误消息，为空表示评估成功
	Error string `json:"error"`
}

// TagRuleDryRunOut 定义标签规则 dry-run 的结果输出结构。
// 仅暴露错误消息文本，不返回错误对象，避免错误堆栈等实现细节泄露。
type TagRuleDryRunOut struct {
	// Tags 全部规则产出的合并标签（去重排序）；身份规则不产出标签，固定为空数组
	Tags []string `json:"tags"`
	// Identity 该组身份规则提取到的标识值；仅身份规则有值，标签规则为空串
	Identity string `json:"identity"`
	// Error 组级合并评估的错误消息，为空表示评估成功
	Error string `json:"error"`
	// Rules 逐规则评估详情，键为规则名
	Rules map[string]*TagRuleDryRunRuleOut `json:"rules"`
}

// TagRuleListGet 处理获取标签规则列表的请求。
// 支持分页、排序与过滤（时间/名称/目标类型/启用状态），仅返回当前租户内的规则。
func TagRuleListGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in views.TagRuleListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	var items []*TagRuleListOut
	db := deps.Core.Database(c).Model(&tag.TagRule{}).Where("tenant_name = ?", tenant)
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
	projected := utils.ProjectSearchItems(items, &in, func(o **TagRuleListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// TagRuleDetailGet 处理获取标签规则详情的请求。
// 返回规则的完整内容与最新历史版本号、版本总数；仅允许访问当前租户内的规则。
func TagRuleDetailGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	db := deps.Core.Database(c)
	instance := tag.TagRule{}
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 单条 SQL 同时统计历史版本总数与最新版本号（Where 条件一致，避免两次查询）
	var stat struct {
		VersionCount int64 `gorm:"column:version_count"`
		MaxVersion   uint  `gorm:"column:max_version"`
	}
	if err := db.Model(&tag.TagRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", instance.ID, tenant).
		Select("COUNT(*) AS version_count", "COALESCE(MAX(version), 0) AS max_version").
		Scan(&stat).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, TagRuleDetailOut{
		TagRuleBaseDetailOut: newTagRuleBaseDetailOut(&instance),
		Rego:                 instance.Rego,
		Version:              stat.MaxVersion,
		VersionCount:         stat.VersionCount,
	})
}

// TagRuleCreate 处理创建标签规则的请求。
// 创建前执行语法校验与组级编译校验；规则归属当前请求租户；成功后本地失效缓存并发布 etcd 变更事件。
func TagRuleCreate(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagRuleCreateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	instance := &tag.TagRule{
		TenantName:  tenant,
		Name:        in.Name,
		Description: in.Description,
		Model:       in.Model,
		Kind:        in.Kind,
		Rego:        in.Rego,
		Enabled:     in.Enabled,
	}
	db := deps.Core.Database(c)
	// 身份规则唯一性：同一 (租户, 模型, kind) 内至多一条，标签规则不受限制。
	// 部分唯一索引是兜底，这里先查以给出可读的拒绝原因而不是数据库约束错误。
	if err := ensureTagRuleKindUnique(db, instance); err != nil {
		abortTagRuleWriteError(c, err)
		return
	}
	// 语法与组级校验：任何调整都必须通过规则校验，让客户及早得知规则是否正确
	if !validateTagRuleCandidate(c, deps, instance) {
		return
	}
	if err := db.Create(instance).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 写路径后置动作：本地失效 + 全局广播
	notifyTagRuleChange(c, deps, instance)
	response.SimpleOK.AbortWithGinH(c)
}

// TagRuleUpdate 处理更新标签规则的请求。
// 更新前先将当前内容快照为新版本；随后校验并落库；成功后失效缓存并广播变更。
// 仅允许更新当前租户内的规则。
func TagRuleUpdate(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	var in TagRuleUpdateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	instance := tag.TagRule{}
	db := deps.Core.Database(c)
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 构造候选内容用于校验
	candidate := instance
	candidate.Description = in.Description
	candidate.Rego = in.Rego
	candidate.Enabled = in.Enabled
	if !validateTagRuleCandidate(c, deps, &candidate) {
		return
	}
	// 事务内：快照当前内容 → 更新规则 → 裁剪超限版本
	if err := db.Transaction(func(tx *database.DB) error {
		if err := snapshotTagRuleVersion(tx, &instance); err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Model(&tag.TagRule{}).Where("id = ? AND tenant_name = ?", instance.ID, tenant).Updates(map[string]any{
			"description":   candidate.Description,
			"rego":          candidate.Rego,
			"reveal_fields": candidate.RevealFields,
			"enabled":       candidate.Enabled,
		}).Error; err != nil {
			return errors.WithStack(err)
		}
		return pruneTagRuleVersions(tx, instance.ID, tenant)
	}); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	notifyTagRuleChange(c, deps, &candidate)
	response.SimpleOK.AbortWithGinH(c)
}

// TagRuleBatchIn 批量操作标签规则的请求输入结构。
// Ids 接受标量（单个 ID）或数组（多个 ID）。
type TagRuleBatchIn struct {
	// Ids 待操作的标签规则主键列表
	Ids views.FlexList[uint64] `json:"ids"`
}

// TagRuleBatchDelete 批量删除标签规则。
// 逐条复用原 tagRuleDelete 的事务级联删版本 + notifyTagRuleChange 语义；
// 规则不存在（或不属于当前租户）视为成功跳过（幂等）。
func TagRuleBatchDelete(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagRuleBatchIn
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
			instance := tag.TagRule{}
			if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil // 不存在视为成功跳过
				}
				return errors.WithStack(err)
			}
			if err := db.Transaction(func(tx *database.DB) error {
				// 显式级联删除历史版本
				if err := tx.Where("rule_id = ? AND tenant_name = ?", instance.ID, tenant).Delete(&tag.TagRuleVersion{}).Error; err != nil {
					return errors.WithStack(err)
				}
				return tx.Where("id = ? AND tenant_name = ?", instance.ID, tenant).Delete(&tag.TagRule{}).Error
			}); err != nil {
				return errors.WithStack(err)
			}
			notifyTagRuleChange(c, deps, &instance)
			return nil
		},
	)
}

// TagRuleBatchSetEnabled 批量启用/停用标签规则。
// 逐条复用原 tagRuleSetEnabled 语义：
//   - 规则不存在（或不属于当前租户）→ 视为成功跳过（幂等）；
//   - 已处于目标状态 → 幂等成功；
//   - 启用时校验"变更后的组"可编译，校验失败该条记入 Failed（跳过）；
//   - 更新成功后 notifyTagRuleChange。
func TagRuleBatchSetEnabled(enabled bool) views.HandlerFunc {
	return func(c *gin.Context, deps views.Deps) {
		tenant, ok := middlewares.RequireTenant(c)
		if !ok {
			return
		}
		var in TagRuleBatchIn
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
				instance := tag.TagRule{}
				if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return nil // 不存在视为成功跳过
					}
					return errors.WithStack(err)
				}
				if instance.Enabled == enabled {
					return nil // 幂等短路
				}
				// 启用时该规则将进入组编译集合，需校验合并组可编译；校验失败记入失败原因。
				// 校验同时重新计算并授权 crypto.reveal 字段，随本次更新一并落库，
				// 使历史规则在重新启用时补齐声明集合（未授权则拒绝启用）。
				candidate := instance
				if enabled {
					candidate.Enabled = true
					if err := validateTagRuleCandidateBatch(c, deps, &candidate); err != nil {
						return errors.WithStack(err)
					}
				}
				if err := db.Model(&tag.TagRule{}).
					Where("id = ? AND tenant_name = ?", instance.ID, tenant).
					Updates(map[string]any{
						"enabled":       enabled,
						"reveal_fields": candidate.RevealFields,
					}).Error; err != nil {
					return errors.WithStack(err)
				}
				instance.Enabled = enabled
				instance.RevealFields = candidate.RevealFields
				notifyTagRuleChange(c, deps, &instance)
				return nil
			},
		)
	}
}

// TagRuleValidate 处理标签规则语法校验的请求。
// 仅校验传入的 Rego 源码，返回结构化错误（带行列号）；HTTP 200 表达业务结果。
// 契约按 kind 选择（tag 校验 tags，身份规则校验 identity），与写路径/dry-run 校验语义一致。
// 请求携带已注册的目标模型（model）时，追加字段感知 lint（LintInputRefs）：
// 引用不存在的 input 字段产出 warning 级告警进入 Warnings，不阻断合法结果；
// model 为空或未注册时 Warnings 为空数组。
func TagRuleValidate(c *gin.Context) {
	var in TagRuleValidateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	errs, valid := tagengine.InspectRegoFor(in.Rego, in.Kind)
	if errs == nil {
		errs = []tagengine.RegoError{}
	}
	lc := response.GetLocalizer(c)
	out := TagRuleValidateOut{Valid: valid, Errors: localizeRegoErrors(lc, errs), Warnings: []tagengine.RegoError{}}
	if in.Model != "" && tagengine.IsRegistered(in.Model) {
		if fields, err := tagengine.InputMetadata(in.Model); err != nil {
			// 元信息推导失败仅记录告警，不阻断校验结果（lint 属于增强能力）
			middlewares.GetLogger(c).Warnf(c, nil,
				"tag rule validate: load input metadata failed, model=%s, err=%v", in.Model, err)
		} else if warnings := tagengine.LintInputRefs(in.Rego, fields); len(warnings) > 0 {
			out.Warnings = localizeRegoErrors(lc, warnings)
		}
	}
	response.SimpleOK.AbortWithGinW(c, out)
}

// TagRuleModelMetadata 处理获取标签规则目标模型输入字段元信息的请求。
// 返回输入文档扁平化字段元信息列表（按字段名排序，Description 按请求语言翻译）
// 与合法标签维度选项列表；供前端 Rego 编辑器自动补全与 dimension 下拉使用；
// 未注册模型返回 400 + 错误码 1203。
func TagRuleModelMetadata(c *gin.Context) {
	var in TagRuleModelIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	fields, err := tagengine.InputMetadata(in.Model)
	if err != nil {
		if errors.Is(err, tagengine.ErrModelNotRegistered) {
			invalidTagRuleModelNotRegisteredError(in.Model).AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	lc := response.GetLocalizer(c)
	response.SimpleOK.AbortWithGinW(c, TagRuleModelMetadataOut{
		Model:      in.Model,
		Fields:     localizeInputFields(lc, fields),
		Dimensions: localizeDimensionOptions(tagengine.Dimensions(in.Model)),
	})
}

// TagRuleModelSamples 处理获取标签规则目标模型系统样例列表的请求。
// 模型在当前租户下无样例时懒供给（default 零值文档，HttpTransport 额外预置 http-example）后返回；
// 样例按租户隔离，仅返回当前请求租户的样例；
// 样例输入文档反序列化为 map；未注册模型返回 400 + 错误码 1203。
func TagRuleModelSamples(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagRuleModelIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	samples, err := tagengine.EnsureModelSamples(c, deps.Core.Database(c), tenant, in.Model)
	if err != nil {
		if errors.Is(err, tagengine.ErrModelNotRegistered) {
			invalidTagRuleModelNotRegisteredError(in.Model).AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	items := make([]*TagRuleModelSampleOut, 0, len(samples))
	for _, sample := range samples {
		input := map[string]any{}
		if err := json.Unmarshal(sample.Input, &input); err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		items = append(items, &TagRuleModelSampleOut{
			Name:        sample.Name,
			Description: sample.Description,
			Input:       input,
		})
	}
	response.SimpleOK.AbortWithGinW(c, TagRuleModelSamplesOut{Model: in.Model, Items: items})
}

// TagRuleFunctions 处理获取 rego 规则可调用的自定义 OPA 内置函数元信息的请求。
// 返回函数名、说明（按请求语言翻译）、调用签名与用法示例；
// 供前端 Rego 编辑器实现自定义函数的关键词高亮、悬停签名提示与自动补全。
func TagRuleFunctions(c *gin.Context) {
	funcs := tagengine.CustomFunctions()
	lc := response.GetLocalizer(c)
	items := make([]TagRuleFunctionOut, 0, len(funcs))
	for _, f := range funcs {
		desc := f.Description
		if text, err := lc.Localize(&i18n.LocalizeConfig{MessageID: f.Description}); err == nil && text != "" {
			desc = text
		}
		items = append(items, TagRuleFunctionOut{
			Name:        f.Name,
			Description: desc,
			Signature:   f.Signature,
			Example:     f.Example,
		})
	}
	response.SimpleOK.AbortWithGinW(c, TagRuleFunctionsOut{Functions: items})
}

// TagRuleSqliteMeta 处理获取当前租户 sqlite vtable 数据源 schema 元信息的请求。
// 返回已注册数据源的 {name, columns} 列表，供前端 Rego 编辑器对 sqlite.query 内的
// SQL 语句实现表名/列名补全与提示。
func TagRuleSqliteMeta(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	pool := deps.SQLiteVTabPools.Pool(tenant)
	schemas := pool.DatasourceSchemas()
	items := make([]TagRuleSqliteDatasourceOut, 0, len(schemas))
	for _, s := range schemas {
		cols := make([]TagRuleSqliteColumnOut, 0, len(s.Columns))
		for _, col := range s.Columns {
			cols = append(cols, TagRuleSqliteColumnOut{Name: col.Name, Type: sqliteValueTypeName(col.ValueType)})
		}
		items = append(items, TagRuleSqliteDatasourceOut{Name: s.Name, Columns: cols})
	}
	response.SimpleOK.AbortWithGinW(c, TagRuleSqliteMetaOut{Datasources: items})
}

// sqliteValueTypeName 将 sqlitevtab.ValueType 映射为前端展示用类型名。
// 整型/浮点/布尔统一归为 number（对规则作者而言都是数值比较）。
func sqliteValueTypeName(t sqlitevtab.ValueType) string {
	switch t {
	case sqlitevtab.ValueTypeString:
		return "string"
	case sqlitevtab.ValueTypeInt64, sqlitevtab.ValueTypeFloat64, sqlitevtab.ValueTypeBool:
		return "number"
	case sqlitevtab.ValueTypeBlob:
		return "blob"
	default:
		return "any"
	}
}

// withTagRuleSQLitePool 将当前请求租户的 sqlite vtable 池绑定到 ctx，
// 使 dry-run / 写路径运行期样例校验中的 sqlite.query 可查询该租户的裸名 vtable。
// 租户缺失或池不可用时原样返回（sqlite.query 将按未绑池语义处理）。
func withTagRuleSQLitePool(c *gin.Context, deps views.Deps) context.Context {
	tenant, err := middlewares.GetTenant(c)
	if err != nil {
		return c
	}
	return tagengine.WithDatasourcePool(c, deps.SQLiteVTabPools.Pool(tenant))
}

// withTagRuleEvalContext 构建 dry-run 的规则求值上下文：数据源池 + 敏感字段运行时
// （S3 读取器与正文上限）+ 由输入文档反序列化出的目标实例秘密表；同时返回剔除
// 敏感字段后的规则输入副本（规则看不到密文 / 对象键，明文只经 crypto.reveal 获取）。
// 秘密表按字段权限过滤：仅当前用户在当前租户持有 plaintext:{crypto|s3}:{model}:{field}
// + READ 的字段可经 crypto.reveal 取值。否则 dry-run 的请求体（含密文与对象键）会被无条件
// 绑定为秘密表，仅有规则 dry-run 权限的用户即可绕过明文字段权限读取明文。
// 此外还绑定对象键授权器：字段权限只说明「可看该字段」，对象键仍须指向本租户的对象
// （与 BLE 解密接口同一套约定，见 internal/pkg/s3/key.go）。
func withTagRuleEvalContext(c *gin.Context, deps views.Deps, model models.TaggableModelKey, input map[string]any) (context.Context, map[string]any) {
	ctx := deps.TagRuleEngine.RuntimeContext(withTagRuleSQLitePool(c, deps))
	ctx = tagengine.WithS3ObjectAuthorizer(ctx, sensitiveObjectAuthorizer(c))
	return tagengine.BindSensitiveInputFiltered(ctx, model, input, sensitiveFieldAllowFunc(c, deps, model))
}

// sensitiveObjectAuthorizer 构造 dry-run 的 S3 对象键授权判定：
// 对象键末段以「{tenant}.」开头，其租户必须等于当前请求租户。
//
// 为什么单独校验：dry-run 的对象键来自请求体，字段权限通过只代表「可看该字段」，
// 若不校验键归属，持有该字段权限的调用方可把键换成他人租户的对象（对象键猜不到使得
// 利用门槛高，但不应依赖这一点）。租户取不到时一律拒绝（fail-closed）。
//
// 参数:
//   - c: Gin 上下文
//
// 返回:
//   - tagengine.S3ObjectAuthorizer: 供 tagengine 在读取对象前调用的判定函数
func sensitiveObjectAuthorizer(c *gin.Context) tagengine.S3ObjectAuthorizer {
	tenant, err := middlewares.GetTenant(c)
	if err != nil {
		return func(string) error { return errObjectKeyNotAccessible }
	}
	return func(objectKey string) error {
		keyTenant, ok := s3.ObjectKeyTenant(objectKey)
		if !ok || keyTenant != tenant {
			return errObjectKeyNotAccessible
		}
		return nil
	}
}

// errObjectKeyNotAccessible 是对象键越权/不可解析时的拒绝错误。
// 文案保持中性：不区分「键不属于本租户」与「键格式无法解析」，避免向调用方泄露对象是否存在。
var errObjectKeyNotAccessible = errors.New("crypto.reveal: object key is not accessible")

// authorizeTagRuleRevealFields 逐字段校验 crypto.reveal 的明文查看权限。
//
// 动机：规则一旦落库，生产识别发生在无用户上下文的后台进程，无法逐次校验操作人权限。
// 若写入期不做校验，任意持有标签规则写权限的用户都能用 crypto.reveal(field) 读取
// 本租户内全部敏感字段明文（含 S3 正文），绕过 plaintext:{crypto|s3}:{model}:{field}
// 字段级明文权限。故在写入期按操作人在「规则自身租户」的字段权限逐项授权，
// 任一字段无法定位权限点或未授权即整体拒绝（fail-closed）。
//
// 授权范围只包含本次新增/变更的字段（见 addedRevealFields）：标签规则是租户的产物，
// 运行期不绑定任何个人，已授权字段也不应随编辑人变化而反复校验，
// 只有「新引入的解密读取」才需要由本次操作人自己具备权限。
//
// 参数:
//   - c: Gin 上下文（提供当前用户与策略引擎）
//   - rule: 候选规则，使用其 Model 与 TenantName
//   - fields: 本次新增/变更的 crypto.reveal 字段名
//
// 返回:
//   - error: 拒绝原因（*response.CodeError，已本地化）；nil 表示全部字段已授权
func authorizeTagRuleRevealFields(c *gin.Context, deps views.Deps, rule *tag.TagRule, fields []string) error {
	if len(fields) == 0 {
		return nil
	}
	tenant := rule.TenantName
	if tenant == "" {
		tenant = base.DefaultTenant
	}
	// 租户鉴别：解密授权必须发生在规则自身租户，且与当前请求租户一致，
	// 防止调用方以「在 A 租户有权限」去授权一条属于 B 租户的规则（fail-closed）。
	requestTenant, nsErr := middlewares.GetTenant(c)
	if nsErr != nil || requestTenant != tenant {
		return errTagRuleRevealDenied(fields[0])
	}
	user, err := middlewares.GetUser(c)
	if err != nil {
		return errTagRuleRevealDenied(fields[0])
	}
	// 策略引擎缺失（装配缺陷）时按 fail-closed 处理，不向调用方区分环境缺失
	if deps.Rbac == nil {
		return errTagRuleRevealDenied(fields[0])
	}
	policy := deps.Rbac
	for _, field := range fields {
		object, ok := plaintext.FieldPermissionObject(models.ModelKey(rule.Model), field)
		if !ok {
			return errTagRuleRevealDenied(field)
		}
		allowed, enforceErr := policy.Enforce(user.UnionID.String(), object, base.ActionRead, tenant)
		if enforceErr != nil || !allowed {
			return errTagRuleRevealDenied(field)
		}
	}
	return nil
}

// errTagRuleRevealDenied 构造「规则引用的敏感字段缺少明文查看权限」的本地化拒绝错误。
func errTagRuleRevealDenied(field string) *response.CodeError {
	return response.CreateTagRuleRevealForbiddenError("tagRuleRevealForbidden", field)
}

// addedRevealFields 返回 next 中相对 previous 新增的字段（保持 next 顺序）。
// previous 为规则落库时的既有声明，next 为按当前 Rego 源码重新提取的声明；
// 差集即「本次新引入的解密读取」，是写入期唯一需要按操作人权限授权的部分：
// 既有声明在写入时已授权，规则属于租户，不随编辑人变化重复校验。
func addedRevealFields(previous, next []string) []string {
	if len(previous) == 0 {
		return next
	}
	declared := make(map[string]struct{}, len(previous))
	for _, field := range previous {
		declared[field] = struct{}{}
	}
	added := make([]string, 0, len(next))
	for _, field := range next {
		if _, ok := declared[field]; !ok {
			added = append(added, field)
		}
	}
	return added
}

// sensitiveFieldAllowFunc 构造 dry-run 的敏感字段授权判定：字段可经 crypto.reveal 取值
// 当且仅当该字段能定位到明文查看权限点 object（plaintext.FieldPermissionObject）且
// 当前用户在当前租户持有该 object 的 READ。
// 用户 / 租户 / 策略引擎任一缺失一律视为不允许（fail-closed），
// 与「字段无权限」等价，不向调用方区分环境缺失。
func sensitiveFieldAllowFunc(c *gin.Context, deps views.Deps, model models.TaggableModelKey) func(field string) bool {
	deny := func(string) bool { return false }
	user, err := middlewares.GetUser(c)
	if err != nil {
		return deny
	}
	tenant, nsErr := middlewares.GetTenant(c)
	if nsErr != nil {
		return deny
	}
	// 策略引擎缺失（装配缺陷）时按 fail-closed 处理，不向调用方区分环境缺失
	if deps.Rbac == nil {
		return deny
	}
	policy := deps.Rbac
	return func(field string) bool {
		object, ok := plaintext.FieldPermissionObject(models.ModelKey(model), field)
		if !ok {
			return false
		}
		allowed, enforceErr := policy.Enforce(user.UnionID.String(), object, base.ActionRead, tenant)
		return enforceErr == nil && allowed
	}
}

// TagRuleDryRun 处理单规则 dry-run 的请求。
// 仅针对一条候选规则（rego），先经公共 Rego 校验（按 kind 的语法 + 契约 + 组级编译），
// 校验通过后再经 CompileRuleWithQuery 按该 kind 的查询路径编译并评估输入文档。
// 评估前按请求租户绑定第三方数据源池，规则内的 sqlite.query 可查询裸名 vtable。
// 身份规则输出提取到的标识值（identity），标签规则输出标签集合（tags）。
// 输出仅含错误消息文本，不返回错误对象，避免错误堆栈等实现细节泄露。
func TagRuleDryRun(c *gin.Context, deps views.Deps) {
	var in TagRuleDryRunRuleIn
	// 草稿阶段规则可能尚未命名，name 缺省经 defaults 库以 "draft" 兜底（仅用于输出键，不落库）；
	// kind 缺省为 tag，须在绑定前完成，显式空串仍由 enum=tagRuleKind 拒绝
	if err := defaults.Set(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	rule := &tag.TagRule{
		Name:    in.Name,
		Model:   in.Model,
		Kind:    in.Kind,
		Rego:    in.Rego,
		Enabled: true,
	}
	if errs, ok := tagengine.ValidateRegoRulesFor(c, []*tag.TagRule{rule}, in.Kind); !ok {
		invalidTagRuleError(c, errs).AbortWithGinH(c)
		return
	}
	ctx, evalInput := withTagRuleEvalContext(c, deps, in.Model, in.Input)
	_, cr, err := tagengine.CompileRuleWithQuery(ctx, rule, tagengine.RegoQueryFor(in.Kind), rego.StrictBuiltinErrors(true))
	if err != nil {
		invalidTagRuleError(c, tagengine.ExtractRegoErrors(err)).AbortWithGinH(c)
		return
	}
	if isIdentityTagRuleKind(in.Kind) {
		// 身份规则：输出标识值而非标签集合，未命中（未定义 / 空串 / 非字符串）时为空串
		start := time.Now()
		identity, evalErr := cr.RecognizeIdentity(ctx, rego.EvalInput(evalInput))
		item := &TagRuleDryRunRuleOut{
			Tags:     []string{},
			Identity: identity,
			Duration: serializer.DurationNS(time.Since(start)),
		}
		if evalErr != nil {
			item.Error = evalErr.Error()
		}
		response.SimpleOK.AbortWithGinW(c, &TagRuleDryRunOut{
			Tags:     []string{},
			Identity: identity,
			Error:    item.Error,
			Rules:    map[string]*TagRuleDryRunRuleOut{in.Name: item},
		})
		return
	}
	res := cr.RecognizeWithDetail(ctx, rego.EvalInput(evalInput))
	response.SimpleOK.AbortWithGinW(c, &TagRuleDryRunOut{
		Tags:  res.Tags,
		Rules: map[string]*TagRuleDryRunRuleOut{in.Name: newTagRuleDryRunRuleOut(res)},
	})
}

// TagRuleDryRunGroup 处理规则组 dry-run 的请求。
// 针对一组候选规则（rules），先经公共 Rego 校验（逐条按 kind 的语法契约 + 整组语义编译），
// 校验通过后再经 CompileGroupWithQuery 按该 kind 的查询路径编译并评估输入文档，
// 评估前按请求租户绑定第三方数据源池，规则内的 sqlite.query 可查询裸名 vtable。
// 身份规则输出提取到的标识值（identity），标签规则输出逐规则详情与合并标签。
// 输出仅含错误消息文本，不返回错误对象，避免错误堆栈等实现细节泄露。
func TagRuleDryRunGroup(c *gin.Context, deps views.Deps) {
	var in TagRuleDryRunGroupIn
	if err := defaults.Set(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	rules := make([]*tag.TagRule, 0, len(in.Rules))
	for _, item := range in.Rules {
		rules = append(rules, &tag.TagRule{
			Name:    item.Name,
			Model:   in.Model,
			Kind:    in.Kind,
			Rego:    item.Rego,
			Enabled: true,
		})
	}
	if errs, ok := tagengine.ValidateRegoRulesFor(c, rules, in.Kind); !ok {
		invalidTagRuleError(c, errs).AbortWithGinH(c)
		return
	}
	ctx, evalInput := withTagRuleEvalContext(c, deps, in.Model, in.Input)
	group, err := tagengine.CompileGroupWithQuery(ctx, rules, tagengine.RegoQueryFor(in.Kind), rego.StrictBuiltinErrors(true))
	if err != nil {
		invalidTagRuleError(c, tagengine.ExtractRegoErrors(err)).AbortWithGinH(c)
		return
	}
	if isIdentityTagRuleKind(in.Kind) {
		// 身份规则：输出标识值而非标签集合；逐规则详情只保留规则名（组级已保证同类契约）
		identity, evalErr := group.RecognizeIdentity(ctx, rego.EvalInput(evalInput))
		out := &TagRuleDryRunOut{
			Tags:     []string{},
			Identity: identity,
			Rules:    make(map[string]*TagRuleDryRunRuleOut, len(rules)),
		}
		if evalErr != nil {
			out.Error = evalErr.Error()
		}
		for _, rule := range rules {
			out.Rules[rule.Name] = &TagRuleDryRunRuleOut{Tags: []string{}}
		}
		response.SimpleOK.AbortWithGinW(c, out)
		return
	}
	result := group.RecognizeWithDetail(ctx, rego.EvalInput(evalInput))
	response.SimpleOK.AbortWithGinW(c, newTagRuleDryRunOut(result))
}

// newTagRuleDryRunOut 将 tagengine 组级评估详情转换为仅含错误消息的 dry-run 输出。
func newTagRuleDryRunOut(res *tagengine.GroupDetailResult) *TagRuleDryRunOut {
	out := &TagRuleDryRunOut{
		Tags:  res.Tags,
		Rules: make(map[string]*TagRuleDryRunRuleOut, len(res.Rules)),
	}
	if res.Error != nil {
		out.Error = res.Error.Error()
	}
	for name, item := range res.Rules {
		out.Rules[name] = newTagRuleDryRunRuleOut(item)
	}
	return out
}

// newTagRuleDryRunRuleOut 将单条规则的评估详情转换为仅含错误消息的 dry-run 输出。
func newTagRuleDryRunRuleOut(res *tagengine.RuleDetailResult) *TagRuleDryRunRuleOut {
	out := &TagRuleDryRunRuleOut{
		Tags:     res.Tags,
		Duration: res.Duration,
	}
	if res.Error != nil {
		out.Error = res.Error.Error()
	}
	return out
}

// TagRuleVersionList 处理获取标签规则历史版本列表的请求。
// 返回该规则的全部历史版本，按版本号倒序；仅允许访问当前租户内的规则版本。
func TagRuleVersionList(c *gin.Context, deps views.Deps) {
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
	if err := db.Model(&tag.TagRule{}).
		Where("id = ? AND tenant_name = ?", id, tenant).Count(&count).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if count == 0 {
		response.ErrDefaultPageNotFound.AbortWithGinH(c)
		return
	}
	var versions []*TagRuleVersionOut
	if err := db.Model(&tag.TagRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", id, tenant).
		Order("version DESC").
		Find(&versions).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, gin.H{"items": versions})
}

// TagRuleVersionRollback 处理标签规则回滚的请求。
// 将规则回滚到指定历史版本：回滚前先快照当前内容，再把目标版本内容写回，
// 校验通过后落库，最后失效缓存并广播变更。
// 仅允许回滚当前租户内的规则。
func TagRuleVersionRollback(c *gin.Context, deps views.Deps) {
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
	instance := tag.TagRule{}
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	target := tag.TagRuleVersion{}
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
	// 校验回滚后的内容（语法 + 合并组编译）
	candidate := instance
	candidate.Name = target.Name
	candidate.Description = target.Description
	candidate.Model = target.Model
	candidate.Rego = target.Rego
	if !validateTagRuleCandidate(c, deps, &candidate) {
		return
	}
	// 事务内：快照当前内容 → 回滚目标版本内容
	if err := db.Transaction(func(tx *database.DB) error {
		if err := snapshotTagRuleVersion(tx, &instance); err != nil {
			return errors.WithStack(err)
		}
		return tx.Model(&tag.TagRule{}).Where("id = ? AND tenant_name = ?", instance.ID, tenant).Updates(map[string]any{
			"name":          candidate.Name,
			"description":   candidate.Description,
			"model":         candidate.Model,
			"rego":          candidate.Rego,
			"reveal_fields": candidate.RevealFields,
		}).Error
	}); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	notifyTagRuleChange(c, deps, &candidate)
	response.SimpleOK.AbortWithGinH(c)
}

// newTagRuleBaseDetailOut 将 TagRule 转换为基础详情输出结构。
func newTagRuleBaseDetailOut(rule *tag.TagRule) TagRuleBaseDetailOut {
	return TagRuleBaseDetailOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        rule.ID,
			CreatedAt: rule.CreatedAt,
			UpdatedAt: rule.UpdatedAt,
		},
		Name:        rule.Name,
		Description: rule.Description,
		Model:       rule.Model,
		Kind:        rule.Kind,
		Enabled:     rule.Enabled,
	}
}

// isIdentityTagRuleKind 判断规则类别是否为身份提取规则（client_identity / user_identity）。
// 身份规则的契约产出 identity 值、dry-run 输出标识值，与标签规则（tags）的评估路径不同。
func isIdentityTagRuleKind(kind models.TagRuleKind) bool {
	return kind == models.TagRuleKindClientIdentity || kind == models.TagRuleKindUserIdentity
}

// ensureTagRuleKindUnique 校验身份规则的唯一性：同一 (租户, 模型, kind) 内至多一条身份规则。
// 标签规则（kind=tag）不受该限制（仍按 (租户, 模型, 名称) 唯一），故直接放行。
// 数据库部分唯一索引 uq_tag_rules_tenant_name_model_kind 是兜底，写路径先查以给出可读拒绝原因。
func ensureTagRuleKindUnique(db *database.DB, candidate *tag.TagRule) error {
	if !isIdentityTagRuleKind(candidate.Kind) {
		return nil
	}
	var count int64
	if err := db.Model(&tag.TagRule{}).
		Where("tenant_name = ? AND model = ? AND kind = ?", candidate.TenantName, candidate.Model, candidate.Kind).
		Count(&count).Error; err != nil {
		return errors.WithStack(err)
	}
	if count > 0 {
		return response.CreateTagRuleKindConflictError()
	}
	return nil
}

// abortTagRuleWriteError 渲染写路径的校验错误：结构化拒绝（*response.CodeError）按原样响应，
// 其余按事故错误响应。
func abortTagRuleWriteError(c *gin.Context, err error) {
	if ce, ok := err.(*response.CodeError); ok {
		ce.AbortWithGinH(c)
		return
	}
	response.CreateAccidentError(err).AbortWithGinH(c)
}

// validateTagRuleCandidate 校验一条候选规则：先确认目标模型已注册（未注册直接拒绝），
// 再基于"变更后的组"（DB 现有同租户同模型同 kind 的启用规则 + 候选）做 Rego 校验
// （语法/契约/组级编译，复用 ValidateRegoRulesFor），最后做运行期样例校验。
// 任一校验失败时向客户端返回带行列号的错误详情并返回 false。
func validateTagRuleCandidate(c *gin.Context, deps views.Deps, candidate *tag.TagRule) bool {
	if err := validateTagRuleCandidateBatch(c, deps, candidate); err != nil {
		// 结构化错误（未注册模型 / Rego 校验失败 / 运行期样例失败 / 同类规则已存在）按原样响应
		abortTagRuleWriteError(c, err)
		return false
	}
	return true
}

// validateTagRuleCandidateBatch 校验一条候选规则并返回错误（nil 表示通过）。
// 逻辑与 validateTagRuleCandidate 完全一致，但以 error 形式返回失败原因，
// 供批量启停等"失败汇总"场景使用，避免直接中断请求。
func validateTagRuleCandidateBatch(c *gin.Context, deps views.Deps, candidate *tag.TagRule) error {
	// 目标模型必须已在引擎注册表中登记：未注册模型的规则引擎永不加载
	// （按实际数据实例的类型键分组），属于死规则，写入时直接拒绝
	if !tagengine.IsRegistered(candidate.Model) {
		return invalidTagRuleModelNotRegisteredError(candidate.Model)
	}
	db := deps.Core.Database(c)
	group, err := buildTagRuleGroup(c, db, candidate)
	if err != nil {
		return errors.WithStack(err)
	}
	// Rego 校验（语法 + 契约 + 组级语义编译），与 validate / dry-run 统一复用公共函数。
	// 契约由候选规则的类别决定（tag 校验 tags，身份规则校验 identity），含「标签值必须是字符串字面量」
	// 与「crypto.reveal 字段名必须是字面量」，故先校验再提取声明，
	// 保证非法写法优先生成契约错误而不是权限错误。
	if errs, ok := tagengine.ValidateRegoRulesFor(c, group, candidate.Kind); !ok {
		return invalidTagRuleError(c, errs)
	}
	// crypto.reveal 字段授权（解密能力不从「规则写权限」继承）：
	// 按当前 Rego 源码重新提取规则显式声明的字段并落库，作为运行期（含后台识别）的解密范围；
	// 权限校验只针对相对既有声明「新增/变更」的字段——规则是租户产物，运行期不绑定个人，
	// 已授权字段不因编辑人不同而反复校验，新引入的解密读取必须由本次操作人自己具备权限。
	// 必须在运行期样例校验之前完成：后者按声明集合收敛解密范围。
	previousFields := candidate.RevealFields
	revealFields, revealErrs := tagengine.RevealFields(candidate.Rego)
	if len(revealErrs) > 0 {
		return invalidTagRuleError(c, revealErrs)
	}
	candidate.RevealFields = revealFields
	if err := authorizeTagRuleRevealFields(c, deps, candidate, addedRevealFields(previousFields, revealFields)); err != nil {
		return err
	}
	// 第二层校验：基于验证样例做运行期评估，任一样例评估报错即判定运行期不合法。
	// 评估前绑定第三方数据源池与敏感字段运行时（S3 读取器 / 正文上限），
	// 使含 sqlite.query / crypto.reveal 的规则在样例校验时可用（样例内部再绑定输入）。
	evalCtx := deps.TagRuleEngine.RuntimeContext(withTagRuleSQLitePool(c, deps))
	if issues, err := tagengine.ValidateGroupRuntimeFor(evalCtx, db, group, candidate.Kind); err != nil {
		if errors.Is(err, tagengine.ErrSampleNotProvisioned) {
			// 该模型尚未预置验证样例：运行期校验降级跳过，记录告警后放行
			// （规则仍受第一层语法/契约校验保障，样例补充后即恢复运行期保障）
			middlewares.GetLogger(c).Warnf(c, nil,
				"tag rule runtime validation skipped: no samples provisioned, model=%s, kind=%s", candidate.Model, candidate.Kind)
		} else {
			return errors.WithStack(err)
		}
	} else if len(issues) > 0 {
		return invalidTagRuleRuntimeError(issues)
	}
	return nil
}

// buildTagRuleGroup 构建分组（tenant + model + kind）下"变更后"将参与编译的启用规则集合：
// 从 DB 读取当前租户内同模型同类别现有启用规则（排除候选规则自身），候选规则启用时并入集合。
// 组级校验只合并同 kind 的规则（组级编译的查询路径由 kind 决定），
// 与引擎实际加载的规则集合保持一致。
func buildTagRuleGroup(ctx *gin.Context, db *database.DB, candidate *tag.TagRule) ([]*tag.TagRule, error) {
	query := db.WithContext(ctx).
		Where("tenant_name = ? AND model = ? AND kind = ? AND enabled = ?",
			candidate.TenantName, candidate.Model, candidate.Kind, true)
	if candidate.ID != 0 {
		query = query.Where("id != ?", candidate.ID)
	}
	var rules []*tag.TagRule
	if err := query.Find(&rules).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	if candidate.Enabled {
		rules = append(rules, candidate)
	}
	return rules, nil
}

// notifyTagRuleChange 写路径后置动作：经统一配置变更总线发布受影响分组的变更信号。
// 本进程绑定标签规则域时，发布前由总线先同步收敛本地引擎缓存，保证本进程即时一致；
// 其他进程订阅该信号后失效各自缓存。缓存与信号均按当前请求租户隔离，
// 事件租户取该受影响租户（仅用于审计与面板过滤，事件键布局不变）。
// 未注入总线（测试常无总线）时直接跳过；发布失败仅记录告警，不阻断已提交的变更。
func notifyTagRuleChange(c *gin.Context, deps views.Deps, rule *tag.TagRule) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	if deps.HotSync == nil {
		return
	}
	changeKey := tagengine.ChangeKey(tenant, rule.Model)
	if err := deps.HotSync.Publish(c, hotsync.ScopeTagRule, tenant, changeKey, "tagrule-change"); err != nil {
		middlewares.GetLogger(c).Warnf(c, nil, "publish tag rule change failed, rule=%d, err=%v", rule.ID, err)
	}
}

// snapshotTagRuleVersion 在事务内将规则当前内容快照为一条新版本记录（版本号 = MAX + 1）。
// 快照同时记录所属租户，保证版本数据与规则同租户隔离。
func snapshotTagRuleVersion(tx *database.DB, rule *tag.TagRule) error {
	var maxVersion uint
	if err := tx.Model(&tag.TagRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", rule.ID, rule.TenantName).
		Select("COALESCE(MAX(version), 0)").
		Scan(&maxVersion).Error; err != nil {
		return errors.WithStack(err)
	}
	version := &tag.TagRuleVersion{
		RuleID:      rule.ID,
		TenantName:  rule.TenantName,
		Version:     maxVersion + 1,
		Name:        rule.Name,
		Description: rule.Description,
		Model:       rule.Model,
		Rego:        rule.Rego,
	}
	return tx.Create(version).Error
}

// pruneTagRuleVersions 裁剪规则的历史版本，仅保留最新 MaxTagRuleVersions 条。
func pruneTagRuleVersions(tx *database.DB, ruleID uint, tenant string) error {
	var versions []uint
	if err := tx.Model(&tag.TagRuleVersion{}).
		Where("rule_id = ? AND tenant_name = ?", ruleID, tenant).
		Order("version DESC").
		Offset(tag.MaxTagRuleVersions).
		Pluck("version", &versions).Error; err != nil {
		return errors.WithStack(err)
	}
	if len(versions) == 0 {
		return nil
	}
	return tx.Where("rule_id = ? AND tenant_name = ? AND version IN ?", ruleID, tenant, versions).
		Delete(&tag.TagRuleVersion{}).Error
}
