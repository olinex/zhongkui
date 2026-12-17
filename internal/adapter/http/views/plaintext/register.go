// Package plaintext 提供 /api/v1/plaintext 通用明文查看接口的子路由注册。
package plaintext

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
)

// RegisterRoutes 注册 /api/v1/plaintext 通用明文查看接口路由。
// 全局通用接口：解密加密字段密文 / 读取 S3 body 明文，响应原始字节流。
// 权限点 object = plaintext:{crypto|s3}:{model}:{field}，action = READ（规范见 internal/pkg/base/consts.go）。
// 新增模型的加密/S3 字段：RegisterPlaintextModel 注册模型 + 补模板种子即可，无需新增接口。
func RegisterRoutes(group *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	plaintextGroup := group.Group(
		"/plaintext", // 明文查看接口路径前缀
		// 统一访问控制链：租户提取 → 租户校验 → 认证（租户范围内）→ RBAC → 授权。
		// S3 客户端等静态依赖由 views.Bind 在注册期注入。
		access.Tenant...,
	)
	// 加密字段明文解密 - 请求携带模型注册名 + 字段 + base64 密文，按字段权限点静态授权后返回明文
	plaintextGroup.POST("/crypto", views.Bind(deps, CryptoPlaintextGet))
	// 加密字段明文解密元信息
	views.RegisterApi(plaintextGroup, "/crypto", "加密字段明文解密 - 请求携带模型注册名 + 字段 + base64 密文，按字段权限点静态授权后返回明文",
		views.WithMethod(http.MethodPost, views.WithBodyInput[CryptoPlaintextIn]()),
		views.WithCapability(views.CapabilityMeta{
			ID:        "security.plaintext.crypto",
			Domain:    "security",
			Intent:    "按字段权限查看加密字段明文（敏感，仅参考）",
			Entities:  []string{},
			Access:    capability.AccessRead,
			Invokable: false,
		}),
	)
	// S3 body 明文读取 - 请求携带模型注册名 + 字段 + 对象键，按字段权限点静态授权后返回明文
	plaintextGroup.POST("/s3", views.Bind(deps, S3PlaintextGet))
	// S3 body 明文读取元信息
	views.RegisterApi(plaintextGroup, "/s3", "S3 body 明文读取 - 请求携带模型注册名 + 字段 + 对象键，按字段权限点静态授权后返回明文",
		views.WithMethod(http.MethodPost, views.WithBodyInput[S3PlaintextIn]()),
		views.WithCapability(views.CapabilityMeta{
			ID:        "security.plaintext.s3",
			Domain:    "security",
			Intent:    "按字段权限读取 S3 对象明文（敏感，仅参考）",
			Entities:  []string{},
			Access:    capability.AccessRead,
			Invokable: false,
		}),
	)
}
