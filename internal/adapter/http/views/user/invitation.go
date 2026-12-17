// 个人端的租户邀请兑换：凭邀请码把自己加入指定用户组。
// 只影响「我」自己的成员关系，故挂在仅需认证的 /user/self 分组下，不挂授权中间件——
// 受邀账号在兑换前本来就没有该租户的任何权限。

package user

import (
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/utils"
	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// UserSelfInvitationRedeemIn 定义兑换租户邀请的请求体。
type UserSelfInvitationRedeemIn struct {
	// Code 邀请码
	Code string `json:"code" binding:"required,min=1,max=64"`
}

// UserSelfInvitationRedeemOut 定义兑换成功后的响应体。
type UserSelfInvitationRedeemOut struct {
	// Tenant 加入的租户
	Tenant string `json:"tenant"`
	// GroupName 加入的用户组名
	GroupName string `json:"groupName"`
}

// UserSelfInvitationRedeem 兑换租户邀请，把自己加入邀请指定的用户组。
//
// 兑换是一次性动作：先以条件更新抢占邀请（used_at 为空才成功），再写成员关系；
// 成员关系写入失败时回滚抢占，使邀请仍可重试。
// 兑换成功后把当前租户切到邀请所属租户，免去登录后还要手动切换。
func UserSelfInvitationRedeem(c *gin.Context, deps views.Deps) {
	var in UserSelfInvitationRedeemIn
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
	enforcer := deps.Rbac

	var invitation core.TenantInvitation
	if err := db.First(&invitation, "code = ?", in.Code).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrInvitationInvalid.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	now := time.Now()
	if !invitation.RedeemableBy(user.UnionID.String(), now) {
		response.ErrInvitationInvalid.AbortWithGinH(c)
		return
	}
	// 邀请所属租户已暂停时不允许兑换：否则兑换成功的账号立刻处处 1409，
	// 表现为「邀请码坏了」而不是「租户已暂停」。
	// 注意这里校验的是「资源自带的租户」，不是当前请求所属租户（本接口为账号级路由，
	// 不经过 Tenant/Tenant 中间件），因此不能改为信任中间件结果。
	if status, ok := core.TenantStatusOf(invitation.TenantName); !ok {
		response.ErrInvitationInvalid.AbortWithGinH(c)
		return
	} else if status != models.TenantStatusActive {
		response.ErrTenantSuspended.AbortWithGinH(c)
		return
	}
	// 用户组在兑换时按邀请所属租户重新解析：组被删除或改了归属时邀请自然失效，
	// 不做「创建时快照组主键」的绑定，避免错绑
	group, err := utils.FindGroupByName(db, invitation.TenantName, invitation.GroupName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrInvitationInvalid.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	if err := rbac.WithWriteLock(func() error {
		// 抢占邀请：条件更新保证并发兑换只有一个成功
		claim := db.Model(&core.TenantInvitation{}).
			Where("id = ? AND used_at IS NULL AND revoked_at IS NULL", invitation.ID).
			Updates(map[string]any{
				"used_at":          now,
				"used_by_union_id": user.UnionID,
			})
		if claim.Error != nil {
			return response.CreateAccidentError(claim.Error)
		}
		if claim.RowsAffected == 0 {
			return response.ErrInvitationInvalid
		}

		groupKey := core.GroupKey(group.OwnerTenant, group.Name)
		if _, err := enforcer.AddGroupingPolicy(user.UnionID.String(), groupKey, invitation.TenantName); err != nil {
			// 成员关系写入失败：回滚抢占，使邀请仍可重试
			db.Model(&core.TenantInvitation{}).
				Where("id = ?", invitation.ID).
				Updates(map[string]any{"used_at": nil, "used_by_union_id": nil})
			return errors.WithStack(err)
		}
		// 顺手把当前租户切到邀请所属租户，登录后即可直接使用
		if err := db.Model(&core.User{}).Where("union_id = ?", user.UnionID).
			Update("current_tenant", invitation.TenantName).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	}); err != nil {
		if codeErr, ok := err.(*response.CodeError); ok {
			codeErr.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 成员关系变更：广播通知其它副本重载策略
	// 事件租户取邀请目标租户（invitation.TenantName）：本次成员关系与当前租户切换都写入该租户，
	// 而本接口是账号级路由、请求本身不归属任何租户，不能用请求方租户填充。
	middlewares.BroadcastRbacChange(c, deps.HotSync, invitation.TenantName, "invitation-redeem")
	response.SimpleOK.AbortWithGinW(c, UserSelfInvitationRedeemOut{
		Tenant:    invitation.TenantName,
		GroupName: group.Name,
	})
}
