package middlewares

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// TestLocalFixedWindowLimiter 验证进程内降级限流器的窗口计数语义。
func TestLocalFixedWindowLimiter(t *testing.T) {
	Convey("localFixedWindowLimiter", t, func() {
		Convey("同一维度在窗口内按上限放行", func() {
			l := newLocalFixedWindowLimiter(2, time.Minute)
			So(l.Allow("account:alice"), ShouldBeTrue)
			So(l.Allow("account:alice"), ShouldBeTrue)
			So(l.Allow("account:alice"), ShouldBeFalse)
		})

		Convey("不同维度互不影响", func() {
			l := newLocalFixedWindowLimiter(1, time.Minute)
			So(l.Allow("account:alice"), ShouldBeTrue)
			So(l.Allow("account:bob"), ShouldBeTrue)
			So(l.Allow("account:alice"), ShouldBeFalse)
		})

		Convey("窗口过期后计数清零", func() {
			l := newLocalFixedWindowLimiter(1, 10*time.Millisecond)
			So(l.Allow("ip:127.0.0.1"), ShouldBeTrue)
			So(l.Allow("ip:127.0.0.1"), ShouldBeFalse)
			time.Sleep(20 * time.Millisecond)
			So(l.Allow("ip:127.0.0.1"), ShouldBeTrue)
		})
	})
}
