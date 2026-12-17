// Package auth（本文件）定义访问密钥（Access Key）及其存储池的抽象接口，并给出访问密钥签名令牌的
// 共享鉴权实现：令牌解析/签发、待签名原文构造、密钥状态与签名校验。
//
// gRPC 服务与 Web 接口层（X-Access-Key 请求头）共用这里的同一份实现，禁止在各自的认证器里重复
// 解析令牌、校验密钥状态或拼装签名原文，避免两套鉴权逻辑产生语义漂移。
//
// 令牌格式与 gRPC 既有协议一致：
//
//	accessKeyID:timestampMs:nonce:base64(method):signature
//
// 待签名原文为 timestampMs/nonce/method/bodyDigest：bodyDigest 是请求体的
// SHA-256 十六进制摘要，把签名内容与请求体绑定起来，防止篡改请求体后复用同一签名。
// gRPC 的 Feedback 是客户端流，鉴权发生在流建立时拿不到消息体，此时 bodyDigest 传空串，
// 由逐消息 checksum 覆盖流内载荷（见 reporter 服务）。
package auth

import (
	// 标准库
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/signature"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// AccessKeyHeaderName 是 Web 接口层携带访问密钥签名令牌的请求头名称。
	AccessKeyHeaderName = "X-Access-Key"
	// accessKeyTokenParts 是访问密钥令牌按冒号分隔后的固定段数：
	// accessKeyID:timestampMs:nonce:base64(method):signature。签名值内部含冒号，故解析必须限制段数。
	accessKeyTokenParts = 5
	// AccessKeyNonceLength 是签发令牌时自动生成的 nonce 长度（字母数字随机串）。
	AccessKeyNonceLength = 16
)

// Domain 是访问密钥可用领域的具名类型：取值空间即 accessKeyDomain 枚举类。
// 领域常量、AllDomains 与视图层 / 模型层字段统一使用该类型，避免用裸 string 承载枚举取值。
type Domain string

// 访问密钥可用领域取值。
//
// 领域与用户权限体系不在一个层面：用户权限（RBAC）决定「能做什么」，领域只决定
// 「这把凭据能进哪个对外服务」，因此由 access key 自身携带并在各服务适配器入口校验。
const (
	// DomainWeb 是管理端 Web API 的可用领域（含平台内部自动调用）。
	DomainWeb Domain = "web"
	// DomainReporter 是采集端 Reporter gRPC 上报服务的可用领域。
	DomainReporter Domain = "reporter"
)

// AllDomains 返回全部合法的可用领域取值。
func AllDomains() []Domain {
	return []Domain{DomainWeb, DomainReporter}
}

// DomainStrings 把领域取值转换为字符串切片，供命令行提示等需要裸字符串的场景使用。
func DomainStrings(domains []Domain) []string {
	values := make([]string, len(domains))
	for i, domain := range domains {
		values[i] = string(domain)
	}
	return values
}

// ParseDomains 把领域字符串转换为具名类型切片，供请求绑定边界把外部取值写入枚举类型字段
// （不做取值校验，调用方须再经 ValidateDomains）。
func ParseDomains(domains []string) []Domain {
	values := make([]Domain, len(domains))
	for i, domain := range domains {
		values[i] = Domain(domain)
	}
	return values
}

// ValidateDomains 校验领域取值是否合法。
// 只校验取值本身：空切片返回 nil（是否需要非空由调用方决定，例如创建访问密钥时必须显式指定），
// 出现未知领域时返回 ErrAccessKeyDomainInvalid。
func ValidateDomains(domains []Domain) error {
	for _, domain := range domains {
		if !slices.Contains(AllDomains(), domain) {
			return ErrAccessKeyDomainInvalid
		}
	}
	return nil
}

// 访问密钥鉴权失败的原因哨兵。调用方（gRPC / Web 中间件）按业务语义映射为自己的错误码。
var (
	// ErrAccessKeyTokenMalformed 表示令牌格式非法（段数、时间戳或 method 编码不合法）。
	ErrAccessKeyTokenMalformed = errors.New("malformed access key token")
	// ErrAccessKeyMethodMismatch 表示令牌声明的方法与实际请求方法不一致。
	ErrAccessKeyMethodMismatch = errors.New("access key token method mismatch")
	// ErrAccessKeyNotFound 表示令牌对应的访问密钥不存在。
	ErrAccessKeyNotFound = errors.New("access key not found")
	// ErrAccessKeyDisabled 表示访问密钥已被停用。
	ErrAccessKeyDisabled = errors.New("access key is disabled")
	// ErrAccessKeyExpired 表示访问密钥在请求时间戳之前已过期。
	ErrAccessKeyExpired = errors.New("access key is expired")
	// ErrAccessKeyNonceDuplicated 表示 nonce 已被使用，疑似重放攻击。
	ErrAccessKeyNonceDuplicated = errors.New("access key nonce duplicated")
	// ErrAccessKeySignatureInvalid 表示签名与请求内容不匹配。
	ErrAccessKeySignatureInvalid = errors.New("access key signature invalid")
	// ErrAccessKeyInternal 表示密钥池查询、防重放或状态更新等基础设施失败。
	ErrAccessKeyInternal = errors.New("access key authentication internal error")
	// ErrAccessKeyDomainForbidden 表示访问密钥的可用领域不覆盖当前服务，拒绝请求。
	ErrAccessKeyDomainForbidden = errors.New("access key domain forbidden")
	// ErrAccessKeyDomainInvalid 表示访问密钥的领域取值非法（不在合法领域清单内）。
	ErrAccessKeyDomainInvalid = errors.New("access key domain invalid")
	// ErrAccessKeyDomainRequired 表示创建访问密钥时未指定可用领域。
	ErrAccessKeyDomainRequired = errors.New("access key domains are required")
	// ErrAccessKeyTenantRequired 表示创建或更新访问密钥时未指定生效的租户。
	ErrAccessKeyTenantRequired = errors.New("access key tenants are required")
	// ErrAccessKeyTenantNotFound 表示访问密钥要绑定的租户不存在。
	ErrAccessKeyTenantNotFound = errors.New("access key tenant not found")
)

// AccessKey 表示单个访问密钥的只读视图。
type AccessKey interface {
	// UserID 返回密钥所属用户标识。
	UserID() string
	// IsEnabled 返回密钥是否处于启用状态。
	IsEnabled() bool
	// Secret 返回用于签名校验的密钥明文。
	Secret() string
	// ExpiredAt 返回密钥的过期时间，未设置过期时间时返回 nil。
	ExpiredAt() *time.Time
	// Domains 返回密钥的可用领域，nil 安全。
	Domains() []Domain
	// Tenants 返回密钥生效的租户集合（最小权限上限），nil 安全；空集表示未绑定任何租户。
	Tenants() []string
}

// AccessKeyPool 定义访问密钥的查询与状态维护能力。
type AccessKeyPool interface {
	// GetKey 根据密钥 ID 查询对应的访问密钥，不存在时返回 nil。
	GetKey(ctx context.Context, id string) (key AccessKey, err error)
	// IsDuplicated 判断给定密钥 ID 与时间戳、随机串组合是否已使用过。
	IsDuplicated(ctx context.Context, id string, timestamp time.Time, nonce string) (bool, error)
	// UpdateLastAccess 更新密钥的最后访问时间。
	UpdateLastAccess(ctx context.Context, id string) error
}

// Principal 是一次访问密钥认证成功后的凭据主体。
// 除密钥所属用户外还携带密钥标识、可用领域与生效租户，供各服务适配器在进入业务处理前做门禁。
type Principal struct {
	// KeyID 是本次认证使用的访问密钥标识，流式接口据此取回密钥以校验逐消息签名。
	KeyID string
	// UserID 是密钥所属用户的统一标识。
	UserID string
	// Domains 是密钥的可用领域，取值见 DomainWeb / DomainReporter。
	Domains []Domain
	// Tenants 是密钥生效的租户集合（最小权限上限）；空集表示该密钥未绑定任何租户。
	Tenants []string
}

// HasDomain 报告主体是否具备指定领域，nil receiver 或领域列表为空时返回 false。
func (p *Principal) HasDomain(domain Domain) bool {
	if p == nil {
		return false
	}
	for _, d := range p.Domains {
		if d == domain {
			return true
		}
	}
	return false
}

// HasTenant 报告主体是否允许在指定租户内操作，nil receiver、租户为空或列表为空时返回 false。
// 空集按「无任何租户权限」解释：绑定关系是密钥的权限上限，缺失即拒绝（失败关闭）。
func (p *Principal) HasTenant(tenant string) bool {
	if p == nil || tenant == "" {
		return false
	}
	return slices.Index(p.Tenants, tenant) >= 0
}

// AccessKeyToken 是访问密钥签名令牌的解析结果，格式与 gRPC 协议一致。
type AccessKeyToken struct {
	// AccessKeyID 是访问密钥的唯一标识。
	AccessKeyID string
	// TimestampMs 是请求时间戳（毫秒）。
	TimestampMs int64
	// Nonce 是请求随机串，用于防重放。
	Nonce string
	// Method 是从 base64 段解码出的方法标识：gRPC 为完整方法名，Web 为 "METHOD path"。
	Method string
	// Signature 是签名值，格式为 "hmac-sha256:<base64>"。
	Signature string
}

// String 将令牌格式化为请求头取值形式。
func (t *AccessKeyToken) String() string {
	return fmt.Sprintf(
		"%s:%d:%s:%s:%s",
		t.AccessKeyID,
		t.TimestampMs,
		t.Nonce,
		base64.URLEncoding.EncodeToString([]byte(t.Method)),
		t.Signature,
	)
}

// ParseAccessKeyToken 解析访问密钥签名令牌。
// 签名值内部含冒号，因此使用 strings.SplitN(raw, ":", 5)，仅切出固定五段。
func ParseAccessKeyToken(raw string) (*AccessKeyToken, error) {
	parts := strings.SplitN(strings.TrimSpace(raw), ":", accessKeyTokenParts)
	if len(parts) != accessKeyTokenParts {
		return nil, ErrAccessKeyTokenMalformed
	}
	accessKeyID, timestampStr, nonce, encodedMethod, sig := parts[0], parts[1], parts[2], parts[3], parts[4]
	if accessKeyID == "" || encodedMethod == "" || sig == "" {
		return nil, ErrAccessKeyTokenMalformed
	}
	method, err := base64.URLEncoding.DecodeString(encodedMethod)
	if err != nil {
		return nil, ErrAccessKeyTokenMalformed
	}
	timestampMs, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return nil, ErrAccessKeyTokenMalformed
	}
	return &AccessKeyToken{
		AccessKeyID: accessKeyID,
		TimestampMs: timestampMs,
		Nonce:       nonce,
		Method:      string(method),
		Signature:   sig,
	}, nil
}

// DigestBody 返回请求体的 SHA-256 十六进制摘要，作为访问密钥签名原文的 bodyDigest 段。
// 无请求体（如 gRPC 流建立阶段）传 nil 得到空串。
func DigestBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// NewAccessKeyToken 为一次请求签发访问密钥签名令牌（含自动生成 nonce）。
// method 是方法标识：gRPC 传完整方法名，Web 用 HTTPRequestMethod 生成；
// bodyDigest 是 DigestBody 的结果，无请求体时传空串。
func NewAccessKeyToken(secret, accessKeyID, method, bodyDigest string, timestampMs int64) (*AccessKeyToken, error) {
	nonce, err := crypto.GenerateRandomString(AccessKeyNonceLength)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	sig, err := signature.NewHMACSHA256Signaturer(secret).Sign(
		accessKeySignPayload(timestampMs, nonce, method, bodyDigest),
	)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &AccessKeyToken{
		AccessKeyID: accessKeyID,
		TimestampMs: timestampMs,
		Nonce:       nonce,
		Method:      method,
		Signature:   sig,
	}, nil
}

// HTTPRequestMethod 返回 Web 接口层令牌使用的方法标识，把 HTTP 方法与路径绑定在一起，
// 避免签名被复用到其他接口。
func HTTPRequestMethod(method, path string) string {
	return method + " " + path
}

// SignHTTPAccessKey 为一次 Web 接口调用签发 X-Access-Key 请求头取值。
// 与 gRPC 的 AccessKeySecretPerRPCCredentials 共用同一令牌格式与签名原文。
func SignHTTPAccessKey(secret, accessKeyID, httpMethod, path, bodyDigest string, timestampMs int64) (string, error) {
	token, err := NewAccessKeyToken(secret, accessKeyID, HTTPRequestMethod(httpMethod, path), bodyDigest, timestampMs)
	if err != nil {
		return "", errors.WithStack(err)
	}
	return token.String(), nil
}

// accessKeySignPayload 构造待签名原文：timestampMs/nonce/method/bodyDigest。
// bodyDigest 为空表示认证时拿不到请求体（gRPC 客户端流），与旧协议的
// “空 body 段”保持相同的字符串形态，但签名语义已明确为“无请求体可绑定”。
func accessKeySignPayload(timestampMs int64, nonce, method, bodyDigest string) string {
	return fmt.Sprintf("%s/%s/%s/%s", strconv.FormatInt(timestampMs, 10), nonce, method, bodyDigest)
}

// VerifyAccessKeySignature 校验令牌签名与令牌内容是否匹配。
// bodyDigest 必须与签发时使用的摘要一致，否则视为签名不匹配。
func VerifyAccessKeySignature(secret string, token *AccessKeyToken, bodyDigest string) (bool, error) {
	if token == nil {
		return false, ErrAccessKeyTokenMalformed
	}
	return signature.NewHMACSHA256Signaturer(secret).Check(
		token.Signature,
		accessKeySignPayload(token.TimestampMs, token.Nonce, token.Method, bodyDigest),
	)
}

// AuthenticateAccessKey 执行访问密钥签名鉴权的完整校验流程，gRPC 与 Web 接口层共用。
//
// 流程与 gRPC 既有实现一致：解析令牌 → 校验方法标识 → 防重放（时间戳窗口 + nonce）→ 查询密钥 →
// 启用 / 过期状态 → 签名校验 → 更新最后访问时间 → 返回凭据主体（用户标识 + 可用领域 + 生效租户）。
//
// 参数：
//   - ctx: 请求上下文
//   - pool: 访问密钥池
//   - rawToken: 请求携带的签名令牌原文
//   - expectedMethod: 期望的方法标识（gRPC 完整方法名 / Web 的 "METHOD path"）
//
// 返回值：
//   - *Principal: 认证成功时返回凭据主体
//   - error: 失败时返回上面的原因哨兵，调用方据此映射具体错误码
func AuthenticateAccessKey(
	ctx context.Context,
	pool AccessKeyPool,
	rawToken, expectedMethod, bodyDigest string,
) (*Principal, error) {
	if pool == nil {
		return nil, ErrAccessKeyInternal
	}
	token, err := ParseAccessKeyToken(rawToken)
	if err != nil {
		return nil, err
	}
	if token.Method != expectedMethod {
		return nil, ErrAccessKeyMethodMismatch
	}
	requestTime := time.UnixMilli(token.TimestampMs)
	if duplicated, err := pool.IsDuplicated(ctx, token.AccessKeyID, requestTime, token.Nonce); err != nil {
		return nil, ErrAccessKeyInternal
	} else if duplicated {
		return nil, ErrAccessKeyNonceDuplicated
	}
	key, err := pool.GetKey(ctx, token.AccessKeyID)
	if err != nil {
		return nil, ErrAccessKeyInternal
	}
	if key == nil {
		return nil, ErrAccessKeyNotFound
	}
	if !key.IsEnabled() {
		return nil, ErrAccessKeyDisabled
	}
	if expiredAt := key.ExpiredAt(); expiredAt != nil && expiredAt.Before(requestTime) {
		return nil, ErrAccessKeyExpired
	}
	valid, err := VerifyAccessKeySignature(key.Secret(), token, bodyDigest)
	if err != nil {
		return nil, ErrAccessKeyInternal
	}
	if !valid {
		return nil, ErrAccessKeySignatureInvalid
	}
	if err := pool.UpdateLastAccess(ctx, token.AccessKeyID); err != nil {
		return nil, ErrAccessKeyInternal
	}
	return &Principal{
		KeyID:   token.AccessKeyID,
		UserID:  key.UserID(),
		Domains: key.Domains(),
		Tenants: key.Tenants(),
	}, nil
}

// AuthenticateAccessKeyForDomain 先按 AuthenticateAccessKey 完成签名鉴权，再校验密钥的可用领域
// 是否覆盖当前服务。领域鉴权与用户权限体系不在一个层面，属 access key 特有：这里只判断「该凭据能否
// 进入当前服务」，通过后由各服务自身的用户权限逻辑（RBAC / 资源归属）继续授权。
//
// domain 为空时不做领域校验（保持通用性，适用于尚未区分领域的调用方）。
//
// 参数：
//   - ctx: 请求上下文
//   - pool: 访问密钥池
//   - rawToken: 请求携带的签名令牌原文
//   - expectedMethod: 期望的方法标识（gRPC 完整方法名 / Web 的 "METHOD path"）
//   - domain: 当前服务要求的领域，取值见 DomainWeb / DomainReporter
//   - bodyDigest: 请求体摘要；gRPC 流建立阶段拿不到消息体时传空串
//
// 返回值：
//   - *Principal: 认证且领域匹配时返回凭据主体
//   - error: 认证失败返回 AuthenticateAccessKey 的原因哨兵，领域不匹配返回 ErrAccessKeyDomainForbidden
func AuthenticateAccessKeyForDomain(
	ctx context.Context,
	pool AccessKeyPool,
	rawToken, expectedMethod string,
	domain Domain,
	bodyDigest string,
) (*Principal, error) {
	principal, err := AuthenticateAccessKey(ctx, pool, rawToken, expectedMethod, bodyDigest)
	if err != nil {
		return nil, err
	}
	if domain != "" && !principal.HasDomain(domain) {
		return nil, ErrAccessKeyDomainForbidden
	}
	return principal, nil
}
