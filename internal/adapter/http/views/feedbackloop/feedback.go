package feedbackloop

import (
	// 标准库
	"encoding/json"
	"strconv"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	domain "zhongkuisec.com/zhongkui/internal/domain/feedbackloop"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// feedbackContextMaxBytes 是域内上下文 JSON 的字节上限，避免反馈接口被写入超大对象。
const feedbackContextMaxBytes = 4096

// FeedbackOut 定义识别反馈列表中的一条反馈。
// 字段名与 core.IdentificationFeedback 的 JSON 标签保持一致，避免接口契约与持久化形状漂移；
// operator 是展示用操作人昵称，经 Preload 关联 users 取回，不落库。
type FeedbackOut struct {
	utils.BaseTotalOut
	// ID 反馈主键
	ID uint `json:"id"`
	// TenantName 反馈归属租户，空串表示平台级
	TenantName string `json:"tenantName"`
	// Domain 识别域（tag / risk / api），取值来自枚举类 identificationDomain
	Domain models.IdentificationDomain `json:"domain"`
	// Verdict 复核结论（correct / wrong），取值来自枚举类 identificationVerdict
	Verdict models.IdentificationVerdict `json:"verdict"`
	// Source 反馈来源（manual / auto），取值来自枚举类 identificationFeedbackSource
	Source models.IdentificationFeedbackSource `json:"source"`
	// RelatedModel 相关主体模型键（标签域为传输记录模型、风险域为标签事件记录模型），
	// 取值来自枚举类 identificationRelatedModel
	RelatedModel models.IdentificationRelatedModelKey `json:"relatedModel"`
	// RelatedID 相关主体标识（流量 UID / 事件 ID / API 标识）
	RelatedID string `json:"relatedID"`
	// RelatedRef 相关主体的人可读描述
	RelatedRef string `json:"relatedRef"`
	// TargetModel 目标主体模型键（标签域为标签规则、风险域为标签事件规则、API 域为 API 元信息），
	// 取值来自枚举类 identificationTargetModel
	TargetModel models.IdentificationTargetModelKey `json:"targetModel"`
	// TargetID 目标主体标识（规则 ID / 元信息 ID）
	TargetID string `json:"targetID"`
	// TargetRef 目标主体的人可读描述
	TargetRef string `json:"targetRef"`
	// Context 域内上下文（JSON 对象），如 api 域的 protocol（http1 / http2）
	Context map[string]any `json:"context"`
	// Reason 判定原因
	Reason string `json:"reason"`
	// OperatorUnionID 提交反馈的操作人账号 UUID（users.union_id）
	OperatorUnionID serializer.HexUUID `json:"operatorUnionID"`
	// Operator 提交反馈的操作人昵称，经 Preload 关联 users 取回
	Operator string `json:"operator"`
	// CreatedAt 创建时间
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt 最近更新时间（同一复核被纠正时刷新）
	UpdatedAt time.Time `json:"updatedAt"`
}

// decodeFeedbackContext 把持久化的 JSONB 上下文解码为视图层对象；空值或非法 JSON 返回空对象。
// 上下文是域内扩展字段，解码失败不应让整条反馈列表失败。
func decodeFeedbackContext(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var context map[string]any
	if err := json.Unmarshal(raw, &context); err != nil || context == nil {
		return map[string]any{}
	}
	return context
}

// newFeedbackOut 把反馈模型与已解析的操作人用户名映射为独立的视图出参。
func newFeedbackOut(record *core.IdentificationFeedback, operatorName string) *FeedbackOut {
	if record == nil {
		return nil
	}
	return &FeedbackOut{
		ID:              record.ID,
		TenantName:      record.TenantName,
		Domain:          record.Domain,
		Verdict:         record.Verdict,
		Source:          record.Source,
		RelatedModel:    record.RelatedModel,
		RelatedID:       record.RelatedID,
		RelatedRef:      record.RelatedRef,
		TargetModel:     record.TargetModel,
		TargetID:        record.TargetID,
		TargetRef:       record.TargetRef,
		Context:         decodeFeedbackContext(record.Context),
		Reason:          record.Reason,
		OperatorUnionID: record.OperatorUnionID,
		Operator:        operatorName,
		CreatedAt:       record.CreatedAt,
		UpdatedAt:       record.UpdatedAt,
	}
}

// feedbackListRow 是反馈列表的单行扫描容器：模型行（含 Preload 的操作人）+ total 窗口列，
// 使 COUNT(*) OVER() 统计的总数与当前页行数据在同一查询中返回。
// Context 为 JSONB 原始字节，需经 newFeedbackOut 解码为视图层对象，故不能直接扫描进 FeedbackOut。
type feedbackListRow struct {
	core.IdentificationFeedback
	Total uint `gorm:"column:total"`
}

// FeedbackListGet 处理识别反馈列表查询：过滤 / 排序 / 分页 / 字段投影统一经 search 组件完成，
// 普通租户只返回自身反馈，系统租户可通过 filterBy.tenant 跨租户下钻或总览。
func FeedbackListGet(c *gin.Context, deps views.Deps) {
	// 初始化搜索输入参数：分页等默认值由 Pagination 的 default 标签统一设置
	var in views.FeedbackListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证 JSON 请求体（filterBy.domain 由 identificationDomain 枚举类限定取值）
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 租户是唯一数据隔离依据：只取自 X-Tenant 中间件，请求体中的同名过滤无法放宽该约束
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 操作人只落用户账号 UUID 外键，展示昵称经 Preload 关联 users 取回
	db := preloadOperator(deps.Core.Database(c).Model(&core.IdentificationFeedback{}))
	if tenant != base.SystemTenant {
		db = db.Where("tenant_name = ?", tenant)
	}

	// 单查询同时返回当前页数据与总数（SELECT 恒含 COUNT(*) OVER() AS total）
	var rows []feedbackListRow
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 总数由首行的 total 窗口列提供（空页为 0）
	var total uint
	if len(rows) > 0 {
		total = rows[0].Total
	}

	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	projected := utils.ProjectSearchItems(rows, &in, func(o *feedbackListRow) any {
		return newFeedbackOut(&o.IdentificationFeedback, operatorNickname(o.Operator))
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// FeedbackSubjectsIn 定义反馈主体候选查询入参：主体候选按识别域隔离。
type FeedbackSubjectsIn struct {
	// Domain 识别域（tag / risk / api），必填；取值来自枚举类 identificationDomain
	Domain models.IdentificationDomain `json:"domain" binding:"required,enum=identificationDomain"`
}

// FeedbackSubjectOut 定义一个可选取的反馈主体：分组用于区分相关主体与目标主体。
type FeedbackSubjectOut struct {
	// Group 主体分组（related 相关主体 / target 目标主体），取值 related / target
	Group string `json:"group"`
	// Model 主体模型类型键：相关主体取记录模型、目标主体取规则 / 元信息模型，
	// 是 identificationRelatedModel 与 identificationTargetModel 两个子集的并集，
	// 故以全局模型键 models.ModelKey 表达
	Model models.ModelKey `json:"model"`
	// ID 主体标识，作为筛选值直接回填，无需手输
	ID string `json:"id"`
	// Ref 主体的人可读描述，缺省时前端回退展示标识
	Ref string `json:"ref"`
}

// FeedbackSubjectsOut 定义反馈主体候选集合：相关主体在前、目标主体在后。
type FeedbackSubjectsOut struct {
	// Items 去重后的主体候选项
	Items []FeedbackSubjectOut `json:"items"`
}

// feedbackSubjectRow 是主体候选的单行扫描容器：模型 / 标识 / 描述三列。
type feedbackSubjectRow struct {
	Model string `gorm:"column:model"`
	ID    string `gorm:"column:subject_id"`
	Ref   string `gorm:"column:subject_ref"`
}

// FeedbackSubjectsGet 返回某识别域下已有反馈涉及的主体去重列表，
// 供反馈列表筛选直接选取主体，避免手输标识。
// 候选项只来自该域已有反馈：没有任何反馈的主体不会被反查，纳入候选只会干扰选择。
func FeedbackSubjectsGet(c *gin.Context, deps views.Deps) {
	// 绑定并验证请求体：domain 由 identificationDomain 枚举类限定取值
	var in FeedbackSubjectsIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 租户是唯一数据隔离依据：候选范围与反馈列表保持一致
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 相关主体与目标主体各查一次去重结果：两次查询的条件互相独立，避免投影列串用
	baseQuery := func() *database.DB {
		db := deps.Core.Database(c).Model(&core.IdentificationFeedback{}).
			Where("domain = ?", in.Domain)
		if tenant != base.SystemTenant {
			db = db.Where("tenant_name = ?", tenant)
		}
		return db
	}
	related, err := feedbackSubjectRows(baseQuery(), "related_model", "related_id", "related_ref")
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	target, err := feedbackSubjectRows(baseQuery(), "target_model", "target_id", "target_ref")
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	items := make([]FeedbackSubjectOut, 0, len(related)+len(target))
	for _, row := range related {
		items = append(items, FeedbackSubjectOut{
			Group: "related",
			Model: models.ModelKey(row.Model),
			ID:    row.ID,
			Ref:   row.Ref,
		})
	}
	for _, row := range target {
		items = append(items, FeedbackSubjectOut{
			Group: "target",
			Model: models.ModelKey(row.Model),
			ID:    row.ID,
			Ref:   row.Ref,
		})
	}
	response.SimpleOK.AbortWithGinW(c, FeedbackSubjectsOut{Items: items})
}

// feedbackSubjectRows 按（模型, 标识）去重读取主体候选，描述取组内最大值保证结果稳定；
// 标识为空的记录不构成可反查的主体，直接排除。
func feedbackSubjectRows(
	db *database.DB,
	modelColumn, idColumn, refColumn string,
) ([]feedbackSubjectRow, error) {
	var rows []feedbackSubjectRow
	query := db.
		Select([]string{
			modelColumn + " AS model",
			idColumn + " AS subject_id",
			"MAX(" + refColumn + ") AS subject_ref",
		}).
		Where(idColumn + " <> ''").
		Group(modelColumn + ", " + idColumn).
		Order("subject_ref ASC, subject_id ASC")
	if err := query.Scan(&rows).Error; err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: load feedback subject candidates failed")
	}
	return rows, nil
}

// FeedbackCreateIn 定义提交识别反馈的入参。
// 形状校验（必填 / 枚举 / 长度）全部由本边界的 binding 标签表达，
// 领域服务只消费已校验的记录，不重复实现同一规则。
type FeedbackCreateIn struct {
	// Tenant 反馈归属租户，仅系统租户生效；普通租户只能提交自身租户的反馈，最长 32 字符
	Tenant string `json:"tenant" binding:"max=32"`
	// Domain 识别域（tag / risk / api），必填；取值来自枚举类 identificationDomain
	Domain models.IdentificationDomain `json:"domain" binding:"required,enum=identificationDomain"`
	// Verdict 复核结论（correct / wrong），必填；取值来自枚举类 identificationVerdict
	Verdict models.IdentificationVerdict `json:"verdict" binding:"required,enum=identificationVerdict"`
	// Source 反馈来源（manual / auto）：缺省由 defaults 库以 manual（人工复核）填充，不接受显式空串；
	// 取值来自枚举类 identificationFeedbackSource
	Source models.IdentificationFeedbackSource `json:"source" default:"manual" binding:"enum=identificationFeedbackSource"`
	// RelatedModel 相关主体记录模型键：标签域显式提交传输记录模型（取值来自枚举类
	// identificationRelatedModel），风险域由后端按标签事件记录模型（tag.TagEventRecord）补全；
	// 缺省 none（不按模型区分）由 defaults 库填充，不接受显式空串；最长 128 字符
	RelatedModel models.IdentificationRelatedModelKey `json:"relatedModel" default:"none" binding:"max=128,enum=identificationRelatedModel"`
	// RelatedID 相关主体标识（流量 UID / 事件 ID / API 标识），必填，最长 64 字符
	RelatedID string `json:"relatedID" binding:"required,max=64"`
	// RelatedRef 相关主体的人可读描述，最长 256 字符
	RelatedRef string `json:"relatedRef" binding:"max=256"`
	// TargetID 目标主体标识（标签规则 ID / 标签事件规则 ID / API 标识），必填，最长 64 字符。
	// 目标主体模型键由后端按识别域固定推导（标签规则 / 标签事件规则 / API 元信息），入参不提交模型，
	// 避免客户端把「规则作用的数据模型」误当成目标主体模型。
	TargetID string `json:"targetID" binding:"required,max=64"`
	// TargetRef 目标主体的人可读描述，最长 256 字符
	TargetRef string `json:"targetRef" binding:"max=256"`
	// Context 域内上下文（JSON 对象），如 api 域的 protocol（http1 / http2），序列化后不超过 4096 字节
	Context map[string]any `json:"context"`
	// Reason 判定原因，最长 512 字符
	Reason string `json:"reason" binding:"max=512"`
}

// FeedbackCreate 处理识别反馈提交：租户归属由请求上下文决定，操作人取当前登录用户。
// 普通租户在请求体中指定他人租户时直接拒绝，不产生任何反馈记录与指标。
func FeedbackCreate(c *gin.Context, deps views.Deps) {
	// 租户是必需上下文：缺失时 RequireTenant 直接中断请求，不以空租户继续落库
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	// 操作人同时是唯一键的一部分：取不到当前用户时不落库，避免写入无归属的反馈
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	// 初始化入参默认值：来源缺省由 Source 的 default 标签统一设置
	var in FeedbackCreateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	targetTenant := tenant
	if tenant == base.SystemTenant {
		// 系统租户可代其他租户提交复核结论；留空即对平台级识别结果的复核。
		targetTenant = in.Tenant
	} else if in.Tenant != "" && in.Tenant != tenant {
		response.CreateBadBodyMessageError("feedbackloopCrossTenant").AbortWithGinH(c)
		return
	}

	// 风险域的相关主体模型来自事件记录的命中明细：入参为 none（缺省值）时按库内记录补全，
	// 保证反馈记录可由（域, 相关主体模型, 相关主体标识）一一回溯到具体数据记录。
	if in.RelatedModel == models.IdentificationRelatedModelKeyNone && in.Domain == models.IdentificationDomainRisk {
		resolved, err := resolveTagEventRelatedModel(deps.Core.Database(c), targetTenant, in.RelatedID)
		if err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		in.RelatedModel = resolved
	}

	record, err := newIdentificationFeedback(in, targetTenant, user.UnionID)
	if err != nil {
		// 上下文超限属请求体形态问题，按请求体错误返回可读原因。
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	stored, err := domain.NewFeedbackService(deps.Core.Database(c)).Create(c, record)
	if err != nil {
		// 形状校验已在绑定阶段完成，落库失败属服务端故障，按事故错误返回。
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, newFeedbackOut(stored, user.NickleName))
}

// newIdentificationFeedback 把已校验的请求入参映射为反馈记录：来源与相关主体模型的枚举取值
// 已由入参的 defaults 缺省与 enum 校验保证非空合法，本层原样落库；域内上下文编码为 JSONB
// （空上下文落为稳定空对象）。操作人以当前用户的 users.union_id 落库；规则类目标主体的派生
// 维度 rule_id 由领域服务按目标主体推导，本层不解析。
func newIdentificationFeedback(in FeedbackCreateIn, tenant string, operatorUnionID serializer.HexUUID) (*core.IdentificationFeedback, error) {
	feedbackContext, err := marshalFeedbackContext(in.Context)
	if err != nil {
		return nil, err
	}
	return &core.IdentificationFeedback{
		TenantName:      tenant,
		Domain:          in.Domain,
		Verdict:         in.Verdict,
		Source:          in.Source,
		RelatedModel:    in.RelatedModel,
		RelatedID:       in.RelatedID,
		RelatedRef:      in.RelatedRef,
		TargetModel:     identificationTargetModelOf(in.Domain),
		TargetID:        in.TargetID,
		TargetRef:       in.TargetRef,
		Context:         feedbackContext,
		Reason:          in.Reason,
		OperatorUnionID: operatorUnionID,
	}, nil
}

// identificationTargetModelOf 按识别域返回目标主体模型键：标签域为标签规则、风险域为
// 标签事件规则、API 域为 API 元信息；域未登记时返回 none（目标主体不按模型区分）。
// 目标主体是规则 / 元信息本身，与规则作用的数据模型（可打标模型）无关，故由域唯一推导，
// 不接受客户端提交。
func identificationTargetModelOf(domain models.IdentificationDomain) models.IdentificationTargetModelKey {
	switch domain {
	case models.IdentificationDomainTag:
		return models.IdentificationTargetModelKeyTagRule
	case models.IdentificationDomainRisk:
		return models.IdentificationTargetModelKeyTagEventRule
	case models.IdentificationDomainAPI:
		return models.IdentificationTargetModelKeyHttpApiMeta
	default:
		return models.IdentificationTargetModelKeyNone
	}
}

// resolveTagEventRelatedModel 为风险规则识别反馈补全相关主体模型。
// 风险域的相关主体是标签事件记录，其模型即记录本身的模型键
// （models.IdentificationRelatedModelKeyTagEventRecord）：与标签域的传输记录模型同属
// 「相关主体记录模型」，取值直接引用 models/enum.go 的子集常量。
// 标识不是事件记录 ID，或记录不存在 / 不归属反馈租户时返回 none（不按模型区分），无法定位主体时不猜测。
func resolveTagEventRelatedModel(db *database.DB, tenant, relatedID string) (models.IdentificationRelatedModelKey, error) {
	recordID, err := strconv.ParseUint(relatedID, 10, 64)
	if err != nil || recordID == 0 {
		return models.IdentificationRelatedModelKeyNone, nil
	}
	var count int64
	if err := db.Model(&tag.TagEventRecord{}).
		Where("id = ? AND tenant_name = ?", recordID, tenant).
		Count(&count).Error; err != nil {
		return models.IdentificationRelatedModelKeyNone, errors.Wrapf(err, "feedbackloop: resolve related model of tag event record %d failed", recordID)
	}
	if count == 0 {
		return models.IdentificationRelatedModelKeyNone, nil
	}
	return models.IdentificationRelatedModelKeyTagEventRecord, nil
}

// marshalFeedbackContext 把域内上下文编码为 JSONB；空上下文落为稳定空对象，超限返回请求体错误。
func marshalFeedbackContext(in map[string]any) (datatypes.JSON, error) {
	if len(in) == 0 {
		return datatypes.JSON([]byte("{}")), nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: marshal feedback context failed")
	}
	if len(raw) > feedbackContextMaxBytes {
		return nil, errors.Newf("feedbackloop: feedback context exceeds %d bytes", feedbackContextMaxBytes)
	}
	return datatypes.JSON(raw), nil
}
