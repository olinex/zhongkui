// Package admin 的租户邀请管理接口：租户管理员签发 / 查看 / 撤销邀请码，
// 把「已有账号」拉进本租户的用户组。兑换入口在个人端（/user/self），仅需认证。
package admin

import (
	// 标准库
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	viewsutils "zhongkuisec.com/zhongkui/internal/adapter/http/views/utils"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// invitationCodeLength 是兑换码的随机字符数。32 字符远超暴力猜测可行性，
// 同时便于人工抄录与聊天工具转达。
const invitationCodeLength = 32

// InvitationCreateIn 定义签发租户邀请的请求体。
type InvitationCreateIn struct {
	// GroupName 受邀者兑换后加入的用户组名，按当前租户解析（本租户优先，其次共享内置组）
	GroupName string `json:"groupName" binding:"required,min=1,max=32"`
	// InvitedUnionID 指定受邀账号的 UnionID；留空表示「持码即可兑换」
	InvitedUnionID string `json:"invitedUnionID" binding:"omitempty"`
	// ExpiresAt 过期时间；留空表示永不过期
	ExpiresAt *time.Time `json:"expiresAt" binding:"omitempty"`
}

// InvitationCreateOut 定义签发租户邀请的响应体。
type InvitationCreateOut struct {
	// Code 兑换码，仅在签发响应中返回，用于转达给受邀者
	Code string `json:"code"`
}

// InvitationOut 定义单条邀请的输出结构体（同时作为标准列表接口的行类型）。
type InvitationOut struct {
	utils.BaseItemOut
	// Code 兑换码
	Code string `json:"code"`
	// GroupName 兑换后加入的用户组名
	GroupName string `json:"groupName"`
	// InvitedUnionID 指定受邀账号；为空表示持码即可兑换
	InvitedUnionID string `json:"invitedUnionID"`
	// ExpiresAt 过期时间；为空表示永不过期
	ExpiresAt *time.Time `json:"expiresAt"`
	// UsedAt 兑换时间；为空表示未兑换
	UsedAt *time.Time `json:"usedAt"`
	// UsedByUnionID 实际兑换的账号
	UsedByUnionID string `json:"usedByUnionID"`
	// RevokedAt 撤销时间；为空表示未撤销
	RevokedAt *time.Time `json:"revokedAt"`

	// BaseTotalOut 承载列表查询注入的总数列（不序列化）
	utils.BaseTotalOut
}

// InvitationCreate 签发一条租户邀请。
//
// 邀请让「已有账号」以成员关系加入本租户，账号自身的 owner_tenant 不变，
// 因此无需放开 username / email 的全局唯一约束。
//
// 守卫：用户组必须可在当前租户操作；操作者必须具备该用户组当前全部权限
// （与「把用户加入用户组」同一条包含性判定，避免借邀请转授自身没有的权限）；
// 指定受邀账号时必须存在且启用。
func InvitationCreate(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in InvitationCreateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	actor, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	var invited *serializer.HexUUID
	if in.InvitedUnionID != "" {
		unionID, err := serializer.HexUUIDv4FromString(in.InvitedUnionID)
		if err != nil {
			response.CreateBadBodyError(err).AbortWithGinH(c)
			return
		}
		invited = &unionID
	}

	db := deps.Core.Database(c)
	enforcer := deps.Rbac

	group, err := viewsutils.FindGroupByName(db, tenant, in.GroupName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if codeErr := ensureGroupAssignable(group, tenant); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	if codeErr := ensureCanGrantGroup(db, enforcer, actor.UnionID.String(), group, tenant); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	// 指定受邀账号时必须真实存在且启用：邀请只解决「跨租户协作」，不负责创建账号
	if invited != nil {
		var target core.User
		if err := db.First(&target, "union_id = ? AND active = true", *invited).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				response.ErrUserNotFound.AbortWithGinH(c)
				return
			}
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
	}

	code, err := crypto.GenerateRandomString(invitationCodeLength)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	invitation := core.TenantInvitation{
		TenantName:     tenant,
		Code:           code,
		GroupName:      group.Name,
		InvitedUnionID: invited,
		ExpiresAt:      in.ExpiresAt,
		CreatedBy:      actor.UnionID,
	}
	if err := db.Create(&invitation).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, InvitationCreateOut{Code: code})
}

// InvitationList 返回当前租户的邀请列表（标准列表契约：分页 / 排序 / 过滤 / 字段投影）。
//
// 兑换码对管理员可见：它需要被人工转达给受邀者，故不做遮蔽；列表仅在具备
// invitation/list 权限的角色下开放。
func InvitationList(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in views.InvitationListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	// 以局部扫描行承载模型与注入的 total 列（分页总数），随后映射为 Out 结构：
	// invited_union_id / used_by_union_id 是 UUID 列，先由模型扫描成 HexUUID 再转字符串，
	// 直接扫进 string 会因驱动类型不匹配失败。
	var rows []struct {
		core.TenantInvitation
		utils.BaseTotalOut
	}
	scope := db.Model(&core.TenantInvitation{}).Where("tenant_name = ?", tenant)
	query, err := utils.BuildSearchCountQuery(scope, &in)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := query.Find(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	items := make([]*InvitationOut, 0, len(rows))
	var total uint
	for i := range rows {
		if i == 0 {
			total = rows[i].Total
		}
		item := newInvitationOut(&rows[i].TenantInvitation)
		item.Total = total
		items = append(items, &item)
	}
	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	projected := utils.ProjectSearchItems(items, &in, func(o **InvitationOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// InvitationRevoke 撤销一条邀请。
//
// 撤销只置 revoked_at 而不删行：已兑换的邀请是审计记录，撤销后既不可再用也不丢失痕迹。
// 目标必须属于当前租户，跨租户按不存在处理。
func InvitationRevoke(c *gin.Context, deps views.Deps) {
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	db := deps.Core.Database(c)

	result := db.Model(&core.TenantInvitation{}).
		Where("id = ? AND tenant_name = ?", id, tenant).
		Update("revoked_at", time.Now())
	if result.Error != nil {
		response.CreateAccidentError(result.Error).AbortWithGinH(c)
		return
	}
	if result.RowsAffected == 0 {
		response.ErrDefaultPageNotFound.AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// newInvitationOut 把邀请模型转换为输出结构体。
//
// 参数:
//   - row: 邀请模型
//
// 返回值:
//   - InvitationOut: 视图层输出结构
func newInvitationOut(row *core.TenantInvitation) InvitationOut {
	out := InvitationOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        row.ID,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		},
		Code:      row.Code,
		GroupName: row.GroupName,
		ExpiresAt: row.ExpiresAt,
		UsedAt:    row.UsedAt,
		RevokedAt: row.RevokedAt,
	}
	if row.InvitedUnionID != nil {
		out.InvitedUnionID = row.InvitedUnionID.String()
	}
	if row.UsedByUnionID != nil {
		out.UsedByUnionID = row.UsedByUnionID.String()
	}
	return out
}
