package egress_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/smartystreets/goconvey/convey"
	"github.com/spf13/viper"

	"zhongkuisec.com/zhongkui/internal/pkg/egress"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// TestExtractConfig 覆盖出网守卫配置的提取与校验：
//   - 配置缺失时回落结构体 default 标签的默认值；
//   - 配置显式给出时以配置为准；
//   - 非正时长在提取阶段即被拒绝（避免运行期把超时退化为无限）。
func TestExtractConfig(t *testing.T) {
	convey.Convey("测试 egress.ExtractConfig", t, func() {
		convey.Convey("配置缺省时使用内置默认值", func() {
			v := viper.New()
			cfg, err := egress.ExtractConfig(v, validator.Validate)
			convey.So(err, convey.ShouldBeNil)
			convey.So(cfg.RequestTimeout, convey.ShouldEqual, 10*time.Second)
			convey.So(cfg.DialTimeout, convey.ShouldEqual, 10*time.Second)
			convey.So(cfg.ResponseHeaderTimeout, convey.ShouldEqual, 10*time.Second)
			convey.So(cfg.IdleConnTimeout, convey.ShouldEqual, 30*time.Second)
			convey.So(cfg.KeepAlive, convey.ShouldEqual, 30*time.Second)
		})

		convey.Convey("配置显式给出时以配置为准", func() {
			v := viper.New()
			v.Set("egress.requestTimeout", "3s")
			v.Set("egress.responseHeaderTimeout", "5s")
			cfg, err := egress.ExtractConfig(v, validator.Validate)
			convey.So(err, convey.ShouldBeNil)
			convey.So(cfg.RequestTimeout, convey.ShouldEqual, 3*time.Second)
			convey.So(cfg.ResponseHeaderTimeout, convey.ShouldEqual, 5*time.Second)
			// 未覆盖的项仍取默认值
			convey.So(cfg.IdleConnTimeout, convey.ShouldEqual, 30*time.Second)
		})

		convey.Convey("非正时长在提取阶段即被拒绝", func() {
			v := viper.New()
			v.Set("egress.requestTimeout", "-1s")
			_, err := egress.ExtractConfig(v, validator.Validate)
			convey.So(err, convey.ShouldNotBeNil)
		})
	})
}

// TestNewClient 验证配置真正落到 HTTP 客户端上，且零值配置不会退化为无限等待。
func TestNewClient(t *testing.T) {
	convey.Convey("测试 egress.NewClient", t, func() {
		convey.Convey("客户端超时取自配置", func() {
			client := egress.NewClient(egress.Config{
				RequestTimeout:        3 * time.Second,
				DialTimeout:           2 * time.Second,
				TLSHandshakeTimeout:   4 * time.Second,
				ResponseHeaderTimeout: 5 * time.Second,
				IdleConnTimeout:       6 * time.Second,
				KeepAlive:             7 * time.Second,
			})
			convey.So(client.Timeout, convey.ShouldEqual, 3*time.Second)

			transport, ok := client.Transport.(*http.Transport)
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(transport.TLSHandshakeTimeout, convey.ShouldEqual, 4*time.Second)
			convey.So(transport.ResponseHeaderTimeout, convey.ShouldEqual, 5*time.Second)
			convey.So(transport.IdleConnTimeout, convey.ShouldEqual, 6*time.Second)
			convey.So(transport.DialContext, convey.ShouldNotBeNil)
		})

		convey.Convey("零值配置回落到默认值，不退化为无限等待", func() {
			client := egress.NewClient(egress.Config{})
			convey.So(client.Timeout, convey.ShouldEqual, egress.DefaultConfig().RequestTimeout)
			transport, ok := client.Transport.(*http.Transport)
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(transport.ResponseHeaderTimeout, convey.ShouldEqual, egress.DefaultConfig().ResponseHeaderTimeout)
		})
	})
}
