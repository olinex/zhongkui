package middlewares

import (
	// 标准库
	"bytes"
	"io"
	"net/http"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	authpkg "zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// accessKeyMaxBodyBytes 是访问密钥请求体的上限（8 MiB）。
// 签名必须覆盖请求体摘要，而摘要计算发生在鉴权阶段，只能先缓冲请求体再还原给处理器；
// 为避免大文件上传把内存打满，超过该上限的请求直接拒绝：大文件上传应走 JWT Cookie 通道。
const accessKeyMaxBodyBytes = 8 << 20

// AccessKeyAuthenticator 使用 X-Access-Key 请求头完成访问密钥签名鉴权。
// 令牌解析、方法比对、防重放、密钥状态、签名校验与可用领域门禁统一委托 internal/pkg/auth 的共享实现，
// 本类型只负责声明 Web 服务要求的领域（auth.DomainWeb）、把 Web 请求的方法标识传入共享鉴权、
// 在租户范围内校验密钥的租户绑定，最后按用户标识加载用户。
type AccessKeyAuthenticator struct {
	// keys 访问密钥池，提供密钥查询、防重放与最后访问时间更新
	keys *core.AccessKeyPool
	// db 核心数据库连接，用于按密钥所属用户标识加载用户
	db *database.DB
}

// 编译期断言：确保 AccessKeyAuthenticator 实现了统一的凭据认证器接口。
var _ CredentialAuthenticator = (*AccessKeyAuthenticator)(nil)

// NewAccessKeyAuthenticator 创建访问密钥认证器。
// 参数:
//   - keys: 访问密钥池
//   - db: 核心数据库连接
//
// 返回:
//   - *AccessKeyAuthenticator: 新创建的认证器实例
func NewAccessKeyAuthenticator(keys *core.AccessKeyPool, db *database.DB) *AccessKeyAuthenticator {
	return &AccessKeyAuthenticator{keys: keys, db: db}
}

// Name 返回本认证器的名称，用于日志与可观测性。
func (a *AccessKeyAuthenticator) Name() string {
	return "access-key"
}

// Match 报告当前请求是否携带访问密钥签名令牌。
func (a *AccessKeyAuthenticator) Match(c *gin.Context) bool {
	return c.GetHeader(authpkg.AccessKeyHeaderName) != ""
}

// AuthenticateRequest 认证当前请求，满足 CredentialAuthenticator 接口。
//
// 参数:
//   - c: Gin 上下文
//   - tenant: 本次请求所属的租户；空串表示账号级路由，不做租户范围限制
//
// 返回:
//   - *core.User: 认证成功的用户对象
//   - *response.CodeError: 认证失败时返回 response.ErrBadAccessKey；
//     密钥可用领域不覆盖 Web 服务时返回 response.ErrAccessKeyDomainForbidden；
//     密钥未绑定当前租户时返回 response.ErrAccessKeyTenantForbidden
func (a *AccessKeyAuthenticator) AuthenticateRequest(c *gin.Context, tenant string) (*core.User, *response.CodeError) {
	if a.keys == nil || a.db == nil {
		return nil, response.ErrBadAccessKey
	}
	ctx := c.Request.Context()
	// 请求体摘要参与签名：先有界读取并还原请求体，再交给处理器，
	// 使同一签名无法被复用到被篡改的请求体上。
	bodyDigest, codeErr := accessKeyBodyDigest(c)
	if codeErr != nil {
		return nil, codeErr
	}
	// 令牌的方法标识把 HTTP 方法与路径绑定在一起，签发侧复用 auth.SignHTTPAccessKey。
	expectedMethod := authpkg.HTTPRequestMethod(c.Request.Method, c.Request.URL.Path)
	// 领域门禁与签名校验同属凭据层：Web 服务只接受可用领域含 web 的密钥
	principal, err := authpkg.AuthenticateAccessKeyForDomain(
		ctx, a.keys, c.GetHeader(authpkg.AccessKeyHeaderName), expectedMethod, authpkg.DomainWeb, bodyDigest,
	)
	if err != nil {
		// 凭据本身有效、只是不允许用于当前服务：与「密钥无效」区分开，返回 403
		if errors.Is(err, authpkg.ErrAccessKeyDomainForbidden) {
			return nil, response.ErrAccessKeyDomainForbidden
		}
		return nil, response.ErrBadAccessKey
	}
	// 租户范围门禁与凭据校验同层：密钥只在其绑定的租户内可用，
	// 未绑定当前租户即拒绝（空集同样拒绝，失败关闭）。
	// 账号级路由没有租户范围（tenant 为空），不做该判定。
	if tenant != "" && !principal.HasTenant(tenant) {
		return nil, response.ErrAccessKeyTenantForbidden
	}
	unionID, err := serializer.HexUUIDv4FromString(principal.UserID)
	if err != nil {
		return nil, response.ErrBadAccessKey
	}
	// 校验密钥所属用户存在且处于启用状态：停用后旧访问密钥立即失效
	user := core.User{}
	if err := a.db.WithContext(ctx).Where("active = ?", true).Take(&user, &core.User{UnionID: unionID}).Error; err != nil || user.ID == 0 {
		return nil, response.ErrBadAccessKey
	}
	return &user, nil
}

// accessKeyBodyDigest 有界读取请求体、计算摘要并还原请求体，供签名校验与后续处理器共用。
//
// 摘要必须覆盖请求体，否则攻击者可在时间窗内用同一签名提交任意内容；而摘要计算发生在处理器
// 之前，只能先缓冲再还原。为限制内存占用，超过 accessKeyMaxBodyBytes 的请求直接拒绝。
func accessKeyBodyDigest(c *gin.Context) (string, *response.CodeError) {
	if c.Request.Body == nil || c.Request.Body == http.NoBody {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, accessKeyMaxBodyBytes+1))
	if err != nil {
		GetLogger(c).Warnf(c, nil, "cannot read access key request body, cause: %v", err)
		return "", response.ErrBadAccessKey
	}
	if len(body) > accessKeyMaxBodyBytes {
		GetLogger(c).Warnf(c, nil, "access key request body exceeds %d bytes", accessKeyMaxBodyBytes)
		return "", response.ErrBadAccessKey
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	return authpkg.DigestBody(body), nil
}
