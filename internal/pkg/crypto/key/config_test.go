package key

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// TestExtractConfigParentSecretKey 验证主密钥强度在配置提取阶段失败关闭。
func TestExtractConfigParentSecretKey(t *testing.T) {
	Convey("Test crypto config parent secret key validation", t, func() {
		build := func(source Source, secret string) *viper.Viper {
			v := viper.New()
			v.Set("crypto.source", source)
			if secret != "" {
				v.Set("crypto.parent_secret_key", secret)
			}
			return v
		}

		Convey("source=config with a 32-byte random key passes", func() {
			cfg, err := ExtractConfig(build(CryptoSourceConfig, "0123456789abcdef0123456789abcdef"), validator.Validate)
			So(err, ShouldBeNil)
			So(cfg.ParentSecretKey, ShouldEqual, "0123456789abcdef0123456789abcdef")
		})

		Convey("source=config with template placeholder fails", func() {
			cfg, err := ExtractConfig(build(CryptoSourceConfig, "<CHANGE_ME>"), validator.Validate)
			So(err, ShouldNotBeNil)
			So(cfg, ShouldBeNil)
		})

		Convey("source=config with a short key fails", func() {
			cfg, err := ExtractConfig(build(CryptoSourceConfig, "short-secret"), validator.Validate)
			So(err, ShouldNotBeNil)
			So(cfg, ShouldBeNil)
		})

		Convey("source=config without key fails", func() {
			cfg, err := ExtractConfig(build(CryptoSourceConfig, ""), validator.Validate)
			So(err, ShouldNotBeNil)
			So(cfg, ShouldBeNil)
		})

		Convey("source=kms does not require parent secret key", func() {
			cfg, err := ExtractConfig(build(CryptoSourceKms, ""), validator.Validate)
			So(err, ShouldBeNil)
			So(cfg.Source, ShouldEqual, CryptoSourceKms)
		})
	})
}
