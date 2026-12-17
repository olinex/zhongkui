package reporter

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// TestExtractConfig 覆盖 Reporter 服务端配置（grpc.server.reporter）中租约项的默认值、
// 解析与约束校验：租约挂在 grpc.server.reporter.feedback.leaseDuration 下。
func TestExtractConfig(t *testing.T) {
	newViper := func(lease string) *viper.Viper {
		v := viper.New()
		v.Set("grpc.server.reporter.feedback.leaseDuration", lease)
		return v
	}

	Convey("ExtractConfig 的默认值、解析与约束", t, func() {
		Convey("未显式声明租约时使用配置项默认值", func() {
			v := viper.New()
			v.Set("grpc.server.reporter.host", "0.0.0.0")
			cfg, err := ExtractConfig(v, validator.Validate)
			So(err, ShouldBeNil)
			So(cfg.Feedback.LeaseDuration, ShouldEqual, time.Minute)
		})

		Convey("声明 leaseDuration 后按配置解析", func() {
			cfg, err := ExtractConfig(newViper("5m"), validator.Validate)
			So(err, ShouldBeNil)
			So(cfg.Feedback.LeaseDuration, ShouldEqual, 5*time.Minute)
		})

		Convey("超出约束范围时拒绝", func() {
			for _, raw := range []string{"500ms", "2h"} {
				_, err := ExtractConfig(newViper(raw), validator.Validate)
				So(err, ShouldNotBeNil)
			}
		})
	})
}
