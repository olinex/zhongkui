// Package reporter（本文件）定义采集端上报服务读取自身配置的入口。
//
// Reporter 服务端的业务参数（如 Feedback 状态租约）与传输 / 认证参数同属该服务的装配配置，
// 统一挂载在 `grpc.server.reporter` 下（见 internal/pkg/grpc 的 ServerConfig），
// 本包只提供按业务语义读取该服务配置的薄封装。
package reporter

import (
	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/grpc"
)

// ExtractConfig 提取 Reporter 服务端配置（`grpc.server.reporter`），
// 其中 Feedback.LeaseDuration 即 Feedback 状态写入 etcd 的租约时长。
func ExtractConfig(v *viper.Viper, validate *validator.Validate) (*grpc.ServerConfig, error) {
	return grpc.ExtractServerConfig(v, validate, base.ReporterGrpcName)
}
