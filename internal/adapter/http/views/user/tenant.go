// 个人端的当前租户偏好：记录用户选择的租户，作为「登录后落在哪个租户」的服务端来源。
// 只影响「我」自己的上下文，故挂在仅需认证的 /user/self 分组下，不挂授权中间件。

package user

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
)

// UserSelfTenantSetIn 定义设置当前租户的请求体。
type UserSelfTenantSetIn struct {
	// Tenant 目标租户，必须是当前用户可见且处于 active 状态的租户
	Tenant string `json:"tenant" binding:"required,min=1,max=32"`
}

// UserSelfTenantSet 记录当前用户选择的租户。
//
// 这是「登录后落在哪个租户」的服务端权威来源：前端每次切换租户时同步一次，
// 下次登录优先用它，从而避免落到一个没有权限的租户上逐个接口 403。
// 只接受用户本人可见（存在成员关系或持 "*" 关系）且状态为 active 的租户。
func UserSelfTenantSet(c *gin.Context, deps views.Deps) {
	var in UserSelfTenantSetIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)

	// 这里校验的是「请求体里的目标租户」，与当前请求所属租户无关：
	// 该接口挂在账号级 /user/self 分组下，不经过 Tenant/Tenant 中间件，
	// 因此必须自行判定存在性与生命周期，不能改为信任中间件结果。
	if status, ok := core.TenantStatusOf(in.Tenant); !ok {
		response.ErrTenantDoesNotExist.AbortWithGinH(c)
		return
	} else if status != models.TenantStatusActive {
		response.ErrTenantSuspended.AbortWithGinH(c)
		return
	}
	// 成员关系判定与认证期同源（含 "*" 通配），避免两处各写一份口径
	if member, err := core.IsTenantMember(db, user.UnionID.String(), in.Tenant); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if !member {
		response.ErrPrivilegeEscalationDenied.AbortWithGinH(c)
		return
	}

	if err := db.Model(&core.User{}).Where("union_id = ?", user.UnionID).
		Update("current_tenant", in.Tenant).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}
