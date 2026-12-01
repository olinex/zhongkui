// 个人端的当前命名空间偏好：记录用户选择的租户，作为「登录后落在哪个命名空间」的服务端来源。
// 只影响「我」自己的上下文，故挂在仅需认证的 /user/self 分组下，不挂授权中间件。

package user

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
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
func UserSelfNamespaceSet(c *gin.Context) {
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
	db := middlewares.GetCoreDatabase(c)

	// 命名空间必须存在且未暂停：与请求入口的判定同源，避免把已停用租户写进偏好
	if status, ok := core.NamespaceStatus(in.Namespace); !ok {
		response.ErrNampspaceDoesNotExist.AbortWithGinH(c)
		return
	} else if status != core.NamespaceStatusActive {
		response.ErrNamespaceSuspended.AbortWithGinH(c)
		return
	}
	if !userVisibleIn(c, user, in.Namespace) {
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

// userVisibleIn 判断用户在某命名空间是否可见：存在该命名空间的成员关系，或持有 "*" 关系。
// 与 authorization-info 下发的可见集合同一判定语义。
//
// 参数:
//   - c: Gin 上下文
//   - user: 当前账号
//   - namespace: 目标命名空间
//
// 返回值:
//   - bool: 可见返回 true
func userVisibleIn(c *gin.Context, user *core.User, namespace string) bool {
	db := middlewares.GetCoreDatabase(c)
	var count int64
	if err := db.Model(&core.RbacPolicy{}).
		Where("ptype = ? AND v0 = ? AND v2 IN ?",
			base.GroupLabel, user.UnionID.String(), []string{namespace, base.WideMatchLabel}).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}
