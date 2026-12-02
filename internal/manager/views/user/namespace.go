// 个人端的当前命名空间偏好：记录用户选择的租户，作为「登录后落在哪个命名空间」的服务端来源。
// 只影响「我」自己的上下文，故挂在仅需认证的 /user/self 分组下，不挂授权中间件。

package user

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
)

// UserSelfNamespaceSetIn 定义设置当前命名空间的请求体。
type UserSelfNamespaceSetIn struct {
	// Namespace 目标命名空间，必须是当前用户可见且处于 active 状态的命名空间
	Namespace string `json:"namespace" binding:"required,min=1,max=32"`
}

// UserSelfNamespaceSet 记录当前用户选择的命名空间。
//
// 这是「登录后落在哪个租户」的服务端权威来源：前端每次切换命名空间时同步一次，
// 下次登录优先用它，从而避免落到一个没有权限的命名空间上逐个接口 403。
// 只接受用户本人可见（存在成员关系或持 "*" 关系）且状态为 active 的命名空间。
func UserSelfNamespaceSet(c *gin.Context, deps views.Deps) {
	var in UserSelfNamespaceSetIn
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

	// 这里校验的是「请求体里的目标命名空间」，与当前请求所属命名空间无关：
	// 该接口挂在账号级 /user/self 分组下，不经过 Namespace/Tenant 中间件，
	// 因此必须自行判定存在性与生命周期，不能改为信任中间件结果。
	if status, ok := core.NamespaceStatus(in.Namespace); !ok {
		response.ErrNampspaceDoesNotExist.AbortWithGinH(c)
		return
	} else if status != core.NamespaceStatusActive {
		response.ErrNamespaceSuspended.AbortWithGinH(c)
		return
	}
	// 成员关系判定与认证期同源（含 "*" 通配），避免两处各写一份口径
	if member, err := core.IsNamespaceMember(db, user.UnionID.String(), in.Namespace); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if !member {
		response.ErrPrivilegeEscalationDenied.AbortWithGinH(c)
		return
	}

	if err := db.Model(&core.User{}).Where("id = ?", user.ID).
		Update("current_namespace", in.Namespace).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}
