package core

import (
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TestNamespaceInvitationRedeemableBy 守卫邀请的可兑换判定：
// 一次性、可撤销、可过期、可指定受邀账号，任一不满足即不可兑换。
func TestNamespaceInvitationRedeemableBy(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	owner := "u-owner"
	other := "u-other"
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	Convey("命名空间邀请的可兑换判定", t, func() {
		Convey("未使用、未撤销、未过期的开放邀请任何人可兑换", func() {
			inv := NamespaceInvitation{}
			So(inv.RedeemableBy(owner, now), ShouldBeTrue)
			So(inv.RedeemableBy(other, now), ShouldBeTrue)
		})

		Convey("已兑换的邀请不可再次兑换", func() {
			inv := NamespaceInvitation{UsedAt: &past}
			So(inv.RedeemableBy(owner, now), ShouldBeFalse)
		})

		Convey("已撤销的邀请不可兑换", func() {
			inv := NamespaceInvitation{RevokedAt: &past}
			So(inv.RedeemableBy(owner, now), ShouldBeFalse)
		})

		Convey("已过期的邀请不可兑换，未到期可兑换", func() {
			expired := NamespaceInvitation{ExpiresAt: &past}
			So(expired.RedeemableBy(owner, now), ShouldBeFalse)

			alive := NamespaceInvitation{ExpiresAt: &future}
			So(alive.RedeemableBy(owner, now), ShouldBeTrue)
		})

		Convey("指定受邀账号时只允许该账号兑换", func() {
			invited := serializer.HexUUID{}
			_ = invited.Scan("11111111-1111-4111-8111-111111111111")
			inv := NamespaceInvitation{InvitedUnionID: &invited}
			So(inv.RedeemableBy(invited.String(), now), ShouldBeTrue)
			So(inv.RedeemableBy(other, now), ShouldBeFalse)
		})
	})
}
