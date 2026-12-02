package middlewares

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"zhongkuisec.com/zhongkui/internal/manager/config"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// 编译期断言：确保 JwtAuthenticator 实现了统一的凭据认证器接口。
var _ CredentialAuthenticator = (*JwtAuthenticator)(nil)

// UserClaims 自定义 JWT 声明结构
// 继承 jwt.RegisteredClaims 标准声明，并添加用户相关字段
type UserClaims struct {
	jwt.RegisteredClaims
	// UnionID 用户的全局唯一标识符
	UnionID serializer.HexUUID `json:"unionID"`
	// NickleName 用户昵称
	NickleName string `json:"nickleName"`
	// Email 用户邮箱地址
	Email string `json:"email"`
	// PwdFP 是签发时刻用户密码列密文的 SHA-256 指纹（取前 16 字节的十六进制），
	// 用作「凭据版本」把令牌与当时的密码绑定：用户改密或管理员重置密码后该列密文变化
	// （每次加密都使用新的随机 nonce），携带旧指纹的令牌随即失效，从而在没有任何服务端
	// 会话表的前提下获得令牌撤销能力。
	//
	// 注意：该声明是必需的 BREAKING 变更——升级后历史令牌（不含 pwdFP）一律被拒绝，
	// 所有用户需要重新登录一次以换取带指纹的新令牌。
	PwdFP string `json:"pwdFP"`
}

// JwtAuthenticator JWT 认证器
// 负责 JWT 令牌的创建、验证、刷新和管理
type JwtAuthenticator struct {
	// cfg 认证配置，包含密钥、超时时间等参数
	cfg *config.AuthConfig
	// db 数据库连接，用于验证用户信息
	db *database.DB
	// kd 密钥派生器，用于从密码派生密钥
	kd *key.KeyDerivation
}

// NewJwtAuthenticator 创建新的 JWT 认证器实例
// 参数:
//   - cfg: 认证配置
//   - db: 数据库连接
//   - kd: 密钥派生器
//
// 返回:
//   - *JwtAuthenticator: 新创建的认证器实例
func NewJwtAuthenticator(cfg *config.AuthConfig, db *database.DB, kd *key.KeyDerivation) *JwtAuthenticator {
	return &JwtAuthenticator{
		cfg: cfg,
		db:  db,
		kd:  kd,
	}
}

// hasPrefix 检查令牌是否包含配置的前缀
// 参数:
//   - token: 待检查的令牌字符串
//
// 返回:
//   - bool: 如果令牌以配置的前缀开头返回 true，否则返回 false
func (j *JwtAuthenticator) hasPrefix(token string) bool {
	return strings.HasPrefix(token, j.cfg.TokenPrefix)
}

// removePrefix 移除令牌中的前缀
// 参数:
//   - token: 原始令牌字符串
//
// 返回:
//   - string: 移除前缀后的令牌字符串
func (j *JwtAuthenticator) removePrefix(token string) string {
	return strings.TrimPrefix(token, j.cfg.TokenPrefix)
}

// appendPrefix 为令牌添加前缀
// 参数:
//   - token: 原始令牌字符串
//
// 返回:
//   - string: 添加前缀后的令牌字符串
func (j *JwtAuthenticator) appendPrefix(token string) string {
	return j.cfg.TokenPrefix + token
}

// managable 检查声明是否可管理
// 判定令牌的签发者、主题与受众是否与配置一致。
//
// 该判断用于 boundary 场景：parseWithoutTimeValidation 显式跳过 golang-jwt 的声明校验
// （否则过期令牌无法进入刷新窗口分支），此时 WithIssuer/WithSubject/WithAudience 选项
// 不会被执行，必须在这里把同一组约束再判一遍，避免刷新路径放宽声明要求。
// 参数:
//   - claims: 用户声明
//
// 返回:
//   - bool: 如果声明可管理返回 true，否则返回 false
func (j *JwtAuthenticator) managable(claims *UserClaims) bool {
	if claims.Issuer != j.cfg.Issuer || claims.Subject != j.cfg.Subject {
		return false
	}
	if len(j.cfg.Audience) == 0 {
		return true
	}
	for _, expected := range j.cfg.Audience {
		for _, actual := range claims.Audience {
			if actual == expected {
				return true
			}
		}
	}
	return false
}

// parserOptions 返回解析令牌时统一的声明校验选项。
// iss / sub 必须与配置完全一致，aud 在配置了受众列表时要求令牌至少命中其一；
// 受众为空表示未限定接收方，此时不下发 audience 选项，否则 WithAudience 会要求
// 令牌必须携带 aud 声明而与「未配置即不校验」的语义相反。
// 参数:
//   - extra: 调用方追加的解析选项（如跳过时间校验）
//
// 返回:
//   - []jwt.ParserOption: 可直接传给 jwt.ParseWithClaims 的选项列表
func (j *JwtAuthenticator) parserOptions(extra ...jwt.ParserOption) []jwt.ParserOption {
	opts := []jwt.ParserOption{
		jwt.WithIssuer(j.cfg.Issuer),
		jwt.WithSubject(j.cfg.Subject),
	}
	if len(j.cfg.Audience) > 0 {
		opts = append(opts, jwt.WithAudience(j.cfg.Audience...))
	}
	return append(opts, extra...)
}

// passwordFingerprint 计算用户密码列密文的凭据指纹。
//
// 取 sha256(密文) 前 16 字节的十六进制：密文每经历一次改密都会以新的随机 nonce 重新加密，
// 因此指纹变化即等价于「密码已变更」，无需新增数据库列；而指纹本身不含明文，也不足以
// 反推口令，可以安全地放进客户端可见的 JWT 声明。摘要截断到 16 字节仍是 128 位，
// 作为同一口令版本的一致性标识已远超碰撞所需。
// 参数:
//   - user: 已从数据库加载的用户（Password 需带密文）
//
// 返回:
//   - string: 十六进制指纹
//   - bool: 密文不可得时返回 false，调用方据此 fail-closed
func passwordFingerprint(user *core.User) (string, bool) {
	if user == nil || user.Password == nil {
		return "", false
	}
	cipher := user.Password.Cipher()
	if len(cipher) == 0 {
		return "", false
	}
	sum := sha256.Sum256(cipher)
	return hex.EncodeToString(sum[:16]), true
}

// getPureToken 从 Gin 上下文中获取纯净的令牌（移除前缀）
// 参数:
//   - c: Gin 上下文
//
// 返回:
//   - string: 纯净的令牌字符串
func (j *JwtAuthenticator) getPureToken(c *gin.Context) string {
	if temp := c.GetHeader(j.cfg.HeaderName); j.hasPrefix(temp) {
		return j.removePrefix(temp)
	} else {
		return temp
	}
}

// Parse 解析 JWT 令牌
// 使用配置的密钥验证令牌签名，并校验 iss / sub / aud 声明后提取用户声明
// 参数:
//   - token: 待解析的 JWT 令牌字符串
//
// 返回:
//   - *jwt.Token: 解析后的 JWT 令牌对象
//   - *UserClaims: 提取的用户声明
//   - error: 解析过程中出现的错误
func (j *JwtAuthenticator) Parse(token string) (*jwt.Token, *UserClaims, error) {
	claims := UserClaims{}
	jToken, err := jwt.ParseWithClaims(token, &claims, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrHashUnavailable
		} else if cryptoKey, err := j.cfg.ExtractCryptoKey(j.kd); err != nil {
			return nil, errors.WithStack(err)
		} else {
			return cryptoKey, nil
		}
	}, j.parserOptions()...)
	return jToken, &claims, errors.WithStack(err)
}

// Authenticate 认证用户请求
// 从请求中提取令牌，验证有效性，并返回对应的用户信息
// 参数:
//   - c: Gin 上下文
//
// 返回:
//   - *core.User: 认证成功的用户对象，认证失败返回 nil
func (j *JwtAuthenticator) Authenticate(c *gin.Context) *core.User {
	token := j.getPureToken(c)
	if token == "" {
		return nil
	}
	jToken, claims, err := j.Parse(token)
	if err != nil || !jToken.Valid {
		GetLogger(c).Debugf(c, nil, "jwt authenticate failed cause: %v", err)
		return nil
	}
	// 认证时校验账号处于启用状态：停用后旧令牌立即失效，不再放行受保护接口
	user := core.User{}
	if err := j.db.Where("active = ?", true).Take(&user, &core.User{UnionID: claims.UnionID}).Error; err != nil || user.ID == 0 {
		return nil
	}
	// 凭据指纹比对：改密（含管理员重置）后密码列密文变化，旧令牌的 pwdFP 不再匹配。
	// 缺失指纹的历史令牌同样在此被拒（有意的 BREAKING）。日志只写结论，不打印指纹本身。
	fingerprint, ok := passwordFingerprint(&user)
	if !ok || claims.PwdFP != fingerprint {
		GetLogger(c).Debugf(c, nil, "jwt authenticate failed cause: credential fingerprint mismatch")
		return nil
	}
	return &user
}

// Name 返回本认证器的名称，用于日志与可观测性。
func (j *JwtAuthenticator) Name() string {
	return "jwt"
}

// Match 报告当前请求是否携带 JWT 令牌。
func (j *JwtAuthenticator) Match(c *gin.Context) bool {
	return j.getPureToken(c) != ""
}

// AuthenticateRequest 认证当前请求，满足 CredentialAuthenticator 接口：
// 令牌缺失或非法时统一返回 response.ErrJwtBadToken，由聚合器终止请求。
//
// 租户范围门禁与凭据校验同层：租户级路由（namespace 非空）要求账号在该命名空间具备成员关系
// （g 行，含 "*" 通配），否则以 response.ErrNamespaceMembershipRequired 拒绝。认证期只回答
// 「账号能否进入该租户」，具体接口能否调用仍由 Authorize 的 p 行判定，两者取交集。
//
// 参数:
//   - c: Gin 上下文
//   - namespace: 本次请求所属的租户命名空间；空串表示账号级路由，不做租户范围判定
//
// 返回:
//   - *core.User: 认证成功的用户对象
//   - *response.CodeError: 认证失败返回 response.ErrJwtBadToken；不属于该命名空间返回
//     response.ErrNamespaceMembershipRequired
func (j *JwtAuthenticator) AuthenticateRequest(c *gin.Context, namespace string) (*core.User, *response.CodeError) {
	user := j.Authenticate(c)
	if user == nil {
		return nil, response.ErrJwtBadToken
	}
	if namespace != "" {
		member, err := core.IsNamespaceMember(j.db, user.UnionID.String(), namespace)
		if err != nil {
			return nil, response.CreateAccidentError(err)
		}
		if !member {
			return nil, response.ErrNamespaceMembershipRequired
		}
	}
	return user, nil
}

// Sign 为用户创建 JWT 令牌
// 根据用户信息生成包含声明的 JWT 令牌。
//
// 密码列密文不可得（user 为 nil、Password 为 nil 或 Crypto 未携带密文）时拒绝签发并返回
// 内部错误：此时算不出凭据指纹，签出的令牌必然在 Authenticate 处被拒，fail-closed 可以让
// 调用方第一时间看到「取用户时漏了密码列」这类装配错误，而不是发出一个注定无效的令牌。
// 参数:
//   - user: 用户对象
//
// 返回:
//   - string: 生成的 JWT 令牌字符串（包含前缀）
//   - *CodeError: 生成过程中出现的错误
func (j *JwtAuthenticator) Sign(user *core.User) (string, *response.CodeError) {
	fingerprint, ok := passwordFingerprint(user)
	if !ok {
		return "", response.CreateAccidentError(errors.New("jwt sign refused: user password cipher is unavailable"))
	}
	claims := UserClaims{
		RegisteredClaims: j.cfg.ToJwtRegisterClaims(),
		UnionID:          user.UnionID,
		NickleName:       user.NickleName,
		Email:            user.Email,
		PwdFP:            fingerprint,
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS512, claims)
	if cryptoKey, err := j.cfg.ExtractCryptoKey(j.kd); err != nil {
		return "", response.CreateAccidentError(err)
	} else if tokenStr, err := token.SignedString(cryptoKey); err != nil {
		// TODO: 记录日志
		return "", response.ErrJwtBadToken
	} else {
		return j.appendPrefix(tokenStr), nil
	}
}

// parseWithoutTimeValidation 解析 JWT 令牌但不校验时间类声明（exp/nbf/iat），
// 仅供 Refresh 使用：过期令牌在刷新窗口内仍可被解析并重新签发，
// 从而支持"持续访问则令牌持续有效"的滑动过期策略。
// 由于跳过了 golang-jwt 的声明校验，issuer/subject/audience 选项在此路径不生效，
// 调用方必须额外经 managable 复核同一组约束。
func (j *JwtAuthenticator) parseWithoutTimeValidation(token string) (*jwt.Token, *UserClaims, error) {
	claims := UserClaims{}
	jToken, err := jwt.ParseWithClaims(token, &claims, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrHashUnavailable
		} else if cryptoKey, err := j.cfg.ExtractCryptoKey(j.kd); err != nil {
			return nil, errors.WithStack(err)
		} else {
			return cryptoKey, nil
		}
	}, j.parserOptions(jwt.WithoutClaimsValidation())...)
	return jToken, &claims, errors.WithStack(err)
}

// Refresh 刷新 JWT 令牌
// 检查当前令牌是否有效且在可刷新时间范围内，返回新令牌或原令牌
// 参数:
//   - c: Gin 上下文
//
// 返回:
//   - string: 新的或原始的 JWT 令牌字符串
//   - *CodeError: 刷新过程中出现的错误
func (j *JwtAuthenticator) Refresh(c *gin.Context) (string, *response.CodeError) {
	// 使用不校验时间声明的解析，否则过期令牌会在解析阶段被拒绝，
	// 导致"过期后在刷新窗口内重新签发"的分支永远不可达
	token, claims, err := j.parseWithoutTimeValidation(j.getPureToken(c))
	if err != nil ||
		!token.Valid ||
		!j.managable(claims) {
		return "", response.ErrJwtBadToken
	}
	now := time.Now()
	if now.Sub(claims.ExpiresAt.Time) > j.cfg.TokenRefreshTimeout {
		return "", response.ErrJwtTimeoutToken
	}
	// 刷新同样校验用户存在且启用：停用或删除后不得再签发新令牌
	user := core.User{}
	if err := j.db.Where("active = ?", true).Take(&user, &core.User{UnionID: claims.UnionID}).Error; err != nil || user.ID == 0 {
		return "", response.ErrJwtBadToken
	}
	// 刷新前复核凭据指纹：改密后旧令牌不得再续期，否则「改密即撤销」只对未过期的
	// access token 生效，攻击者仍可在刷新窗口内把它无限续期，撤销形同虚设
	fingerprint, ok := passwordFingerprint(&user)
	if !ok || claims.PwdFP != fingerprint {
		return "", response.ErrJwtBadToken
	}
	// 在刷新窗口内一律重新签发（滑动过期）。前端在令牌剩余寿命的 90% 处触发刷新，
	// 若此处对未过期令牌原样返回，exp 不会延后，前端按「剩余寿命 × 0.9」重排的续期
	// 定时会等比收缩至毫秒级，既产生密集的刷新请求，也会在过期瞬间让在途请求拿到
	// 401 而被强制登出（进而卸载 AI 抽屉、中止在途 SSE 流）。
	// 直接用刚从库里加载的 user 签发：它同时带着最新昵称/邮箱与密码列密文，
	// 若像以往那样仅用声明里的字段重建 User，就会丢掉凭据指纹而签出必被拒的令牌。
	return j.Sign(&user)
}

// TokenCookieInject 将令牌注入到 Cookie 中
//
// 下发前按配置设置 SameSite（默认 lax）：跨站子请求（表单、图片、iframe 等）不再自动携带该
// Cookie，使大多数 CSRF 场景失去凭据，同时保留顶级导航（如从外部链接进入）仍带 Cookie 的
// 可用性；需要更严格时可配置为 strict。SameSite 无法经 http.SetCookie 设置，只能走 Gin 的
// SetSameSite，故必须在下发前调用。
// 参数:
//   - c: Gin 上下文
//   - token: JWT 令牌字符串
func (j *JwtAuthenticator) TokenCookieInject(c *gin.Context, token string) {
	c.SetSameSite(j.cfg.Cookie.SameSiteMode())
	c.SetCookie(
		j.cfg.Cookie.Name,
		token,
		int(j.cfg.TokenRefreshTimeout.Seconds()),
		j.cfg.Cookie.Path,
		j.cfg.Cookie.Domain,
		j.cfg.Cookie.Secure,
		j.cfg.Cookie.HttpOnly,
	)
}
