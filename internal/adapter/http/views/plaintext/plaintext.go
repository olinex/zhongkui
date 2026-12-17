package plaintext

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/utils"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	pkgutils "zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// 明文查看模型注册表：
// 注册名（name）全局唯一，既是权限点 object 的 model 段（见 internal/pkg/base/consts.go 格式规范），
// 也是明文接口请求体 model 字段的值。新增模型的加密/S3 字段只需注册模型 + 补模板种子，无需新增接口。
var (
	plaintextModels = make(map[string]any)
	// plaintextModelNames 类型键（pkgpath.TypeName）→ 注册名反向索引，
	// 供持有类型键的调用方（如标签规则 dry-run）按「模型 + 字段」定位权限点 object，
	// 避免在各调用方重复硬编码注册名。
	plaintextModelNames = make(map[string]string)
	// plaintextModelKeys 注册名 → 模型键正向索引：明文接口请求体 model 为注册名，
	// 对象级授权等按模型键判定的调用方经 ModelKeyOf 解析后再判定。
	plaintextModelKeys = make(map[string]models.ModelKey)
)

// ModelKeyOf 返回明文查看注册名对应的模型键；未注册返回 false。
// 供按模型键判定的调用方（如流量正文对象级授权）在边界解析请求体注册名时使用。
func ModelKeyOf(name string) (models.ModelKey, bool) {
	key, ok := plaintextModelKeys[name]
	return key, ok
}

// registerPlaintextModel 注册支持明文查看的模型
// name 为全局唯一模型注册名（如 "ipv4-tcp"、"http-transport"）；
// 重复注册同名模型属编程错误，直接 panic 以在注册期暴露。
func registerPlaintextModel(name string, model any) {
	if _, ok := plaintextModels[name]; ok {
		panic(fmt.Sprintf("plaintext: model %q already registered", name))
	}
	plaintextModels[name] = model
	// 类型键与 tagengine 目标模型的类型键同源（pkgpath.TypeName），登记后可按类型键反查注册名，
	// 也可按注册名解析为模型键
	if typeKey, err := pkgutils.TypeKey(model); err == nil {
		plaintextModelNames[typeKey] = name
		plaintextModelKeys[name] = models.ModelKey(typeKey)
	}
}

// FieldPermissionObject 按模型类型键 + 字段 json 名返回明文查看权限点 object。
//
// 供标签规则 dry-run 等持有 tagengine 可打标模型键（如
// zhongkuisec.com/zhongkui/internal/models/network.HttpTransport）与字段 json 名
// （来自秘密表的键）的调用方定位数据层权限点：crypto 字段返回
// plaintext:crypto:{注册名}:{字段}，s3 字段返回 plaintext:s3:{注册名}:{字段}。
// 字段类别判定与 CryptoPlaintextGet / S3PlaintextGet 一致（crypto.ModeForField /
// crypto.S3CryptoKeyForField）；模型未注册或字段不可判定时返回 ok=false。
func FieldPermissionObject(typeKey models.ModelKey, field string) (object string, ok bool) {
	name, ok := plaintextModelNames[string(typeKey)]
	if !ok {
		return "", false
	}
	model := plaintextModels[name]
	if _, err := crypto.ModeForField(model, field, "json"); err == nil {
		return plaintextObject(base.PlaintextCrypto, name, field), true
	}
	if _, err := crypto.S3CryptoKeyForField(model, field, "json"); err == nil {
		return plaintextObject(base.PlaintextS3, name, field), true
	}
	return "", false
}

// CryptoPlaintextIn 加密字段明文查看请求输入
// Model 为模型注册名，Field 为字段 json 名（二者构成权限点 object），Ciphertext 为字段密文的 base64 编码
type CryptoPlaintextIn struct {
	// Model 目标模型注册名
	Model string `json:"model" binding:"required"`
	// Field 目标字段的 json 名
	Field string `json:"field" binding:"required"`
	// Ciphertext 字段密文的 base64 编码
	Ciphertext string `json:"ciphertext" binding:"required"`
}

// S3PlaintextIn S3 body 明文查看请求输入
// Model/Field 构成权限点 object，ObjectKey 为 body 内容在 S3 中的对象键
type S3PlaintextIn struct {
	// Model 目标模型注册名
	Model string `json:"model" binding:"required"`
	// Field 目标字段的 json 名
	Field string `json:"field" binding:"required"`
	// ObjectKey body 内容在 S3 中的对象键
	ObjectKey string `json:"object_key" binding:"required"`
}

// CryptoPlaintextGet 处理加密字段明文查看请求（全局通用接口）
// 请求携带模型注册名 + 字段 + base64 密文；先按字段构成权限点 object 做 RBAC 静态授权，
// 再按模型字段的 crypto 标签派生密钥解密，以 application/octet-stream 返回明文。
// 新增模型的加密字段仅需 RegisterPlaintextModel 注册模型 + 补模板种子，无需新增接口。
func CryptoPlaintextGet(c *gin.Context, deps views.Deps) {
	var in CryptoPlaintextIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if err := authorizePlaintext(c, deps, base.PlaintextCrypto, in.Model, in.Field); err != nil {
		err.AbortWithGinH(c)
		return
	}
	model, ok := plaintextModels[in.Model]
	if !ok {
		response.CreateBadBodyMessageError("plaintextModelNotRegistered", in.Model).AbortWithGinH(c)
		return
	}
	m, err := crypto.ModeForField(model, in.Field, "json")
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(in.Ciphertext)
	if err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	plain, err := m.Decrypt(raw)
	if err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	c.Data(http.StatusOK, base.MediaTypeOctetStream, plain)
}

// S3PlaintextGet 处理 S3 body 明文查看请求（全局通用接口）
// body 内容以 Zkcn（zstd + AES-GCM）加密存储在 S3，请求体 {object_key} 指定对象键；
// 先按 model + field 构成权限点 object 做 RBAC 静态授权，再校验对象键（末段以「{tenant}.」
// 开头，约定见 internal/pkg/s3/key.go）的租户与字段均匹配当前请求（见
// utils.AuthorizeTrafficBodyObject），最后读取并解密解压后以 application/octet-stream 返回原始字节流。
// 新增模型的 S3 字段仅需 RegisterPlaintextModel 注册模型 + 补模板种子，无需新增接口。
func S3PlaintextGet(c *gin.Context, deps views.Deps) {
	var in S3PlaintextIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if err := authorizePlaintext(c, deps, base.PlaintextS3, in.Model, in.Field); err != nil {
		err.AbortWithGinH(c)
		return
	}
	// 对象级授权：字段权限只说明「可看该字段」，不说明「可看任意对象键」；
	// 对象键须归属当前租户下该模型的对应字段，否则越租户读取他人流量正文
	tenant, nsErr := middlewares.GetTenant(c)
	if nsErr != nil {
		nsErr.AbortWithGinH(c)
		return
	}
	// 对象级授权按模型键判定：请求体 model 为注册名，先解析为模型键（未注册按 404 拒绝，
	// 与对象键不存在的响应一致，避免泄露注册名是否存在）
	modelKey, keyOK := ModelKeyOf(in.Model)
	if !keyOK {
		response.ErrDefaultPageNotFound.AbortWithGinH(c)
		return
	}
	if err := utils.AuthorizeTrafficBodyObject(tenant, modelKey, in.Field, in.ObjectKey); err != nil {
		err.AbortWithGinH(c)
		return
	}
	if model, ok := plaintextModels[in.Model]; !ok {
		response.CreateBadBodyMessageError("plaintextModelNotRegistered", in.Model).AbortWithGinH(c)
		return
	} else if cryptoKey, err := crypto.S3CryptoKeyForField(model, in.Field, "json"); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if rc, err := s3.NewZkcn(deps.S3, in.ObjectKey, cryptoKey, 0).Load(c); err != nil {
		if s3.IsNotExists(err) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else {
		defer rc.Close()
		data, err := io.ReadAll(rc)
		if err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		c.Data(http.StatusOK, base.MediaTypeOctetStream, data)
	}
}

// plaintextObject 构造明文查看权限点 object
// 格式规范见 internal/pkg/base/consts.go：{prefix}:{subtype}:{model}:{field}
func plaintextObject(scope, model, field string) string {
	return base.PlaintextPrefix + ":" + scope + ":" + model + ":" + field
}

// authorizePlaintext 明文查看权限点静态授权
// object = plaintext:{crypto|s3}:{model}:{field}，action = READ；
// 策略引擎取注册期依赖（deps.Rbac），不经请求上下文传递
func authorizePlaintext(c *gin.Context, deps views.Deps, scope, model, field string) *response.CodeError {
	tenant, err := middlewares.GetTenant(c)
	if err != nil {
		return err
	}
	_, span := middlewares.StartHandlerSpan(c, "plaintext-authorize")
	defer span.End()
	return middlewares.StaticAuthorize(c, span, deps.Rbac, tenant, plaintextObject(scope, model, field), base.ActionRead)
}

func init() {
	// 注册支持明文查看的流量模型（注册名即权限点 object 的 model 段，与前端 type slug 一致）
	registerPlaintextModel("ipv4-tcp", &network.PacketIPv4TCP{})
	registerPlaintextModel("ipv6-tcp", &network.PacketIPv6TCP{})
	registerPlaintextModel("http-transport", &network.HttpTransport{})
	// 明文 HTTP/2 的头/尾是整块加密字段（reqHeaders / reqTrailers / rspHeaders / rspTrailers），
	// 注册后方可经全局明文接口按「模型 + 字段」做数据层授权与解密。
	registerPlaintextModel("http2-transport", &network.Http2Transport{})
	// 通知渠道/目标配置含传输凭据，经 crypto 序列化器加密存储；明文查看经全局明文接口解密
	registerPlaintextModel("notification-channel", &core.NotificationChannel{})
	registerPlaintextModel("notification-target", &core.NotificationTarget{})
	// 第三方数据源连接配置含凭据（如密码），经 crypto 序列化器加密存储；明文查看经全局明文接口解密
	registerPlaintextModel("datasource", &core.Datasource{})
	// LLM 模型端点的访问凭据（apiKey）与 MCP 服务器的请求头（headers）承载第三方凭据，
	// 经 crypto 序列化器加密存储；明文查看经全局明文接口解密
	registerPlaintextModel("llm-model", &ai.LlmModel{})
	registerPlaintextModel("mcp-server", &ai.McpServer{})
}
