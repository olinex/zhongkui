package provider

import (
	"testing"

	"github.com/samber/do/v2"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// newGrpcTestInjector 构造只提供配置实例的依赖注入器，避免测试依赖数据库等外部服务。
func newGrpcTestInjector(v *viper.Viper) do.Injector {
	i := do.New()
	do.Provide(i, func(_ do.Injector) (*viper.Viper, error) {
		return v, nil
	})
	return i
}

// TestNewReporterGrpcServer_AccessKeyAuthDisabled 验证 reporter gRPC 在关闭访问密钥认证时装配失败（fail-closed）。
func TestNewReporterGrpcServer_AccessKeyAuthDisabled(t *testing.T) {
	Convey("TestNewReporterGrpcServer_AccessKeyAuthDisabled", t, func() {
		v := viper.New()
		v.Set("grpc.server."+base.ReporterGrpcName+".host", "127.0.0.1")
		v.Set("grpc.server."+base.ReporterGrpcName+".port", 0)
		v.Set("grpc.server."+base.ReporterGrpcName+".auth.accessKeyEnabled", false)

		server, err := NewReporterGrpcServer()(newGrpcTestInjector(v))

		Convey("应该在装配阶段失败并提示必须启用访问密钥认证", func() {
			So(server, ShouldBeNil)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "requires access key authentication")
		})
	})
}

// TestNewReporterGrpcServer_AccessKeyAuthMissing 验证 reporter gRPC 未配置访问密钥认证时同样装配失败。
func TestNewReporterGrpcServer_AccessKeyAuthMissing(t *testing.T) {
	Convey("TestNewReporterGrpcServer_AccessKeyAuthMissing", t, func() {
		v := viper.New()
		v.Set("grpc.server."+base.ReporterGrpcName+".host", "127.0.0.1")
		v.Set("grpc.server."+base.ReporterGrpcName+".port", 0)

		server, err := NewReporterGrpcServer()(newGrpcTestInjector(v))

		Convey("应该在装配阶段失败", func() {
			So(server, ShouldBeNil)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "requires access key authentication")
		})
	})
}
