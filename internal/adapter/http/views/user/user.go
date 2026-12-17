package user

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/features"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	mailpkg "zhongkuisec.com/zhongkui/internal/pkg/mail"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// UserProfileChangeIn 定义用户个人资料修改的输入结构体
// 包含用户昵称和邮箱信息
type UserProfileChangeIn struct {
	NickleName string `json:"nickleName" viper:"nicklename" prompt:"请输入昵称" binding:"required,min=6,max=32,alphaunicode"` // 用户昵称，必填，6-32个字符，支持Unicode字母
	Email      string `json:"email" viper:"email" prompt:"请输入用户邮箱" binding:"required,min=10,max=128,email"`              // 用户邮箱，必填，10-128个字符，需符合邮箱格式
}

// UserSelfProfileChangeIn 定义用户自助修改个人资料的输入结构体。
// 自助接口只允许改昵称：邮箱是找回密码的配对凭据，其变更走独立的 UserSelfEmailChange
// 并要求当前口令再认证，故两个接口的入参刻意不共享，避免「资料更新顺手改掉凭据」。
type UserSelfProfileChangeIn struct {
	// NickleName 用户昵称，必填，6-32 个字符，支持 Unicode 字母
	NickleName string `json:"nickleName" binding:"required,min=6,max=32,alphaunicode"`
}

// UserSelfEmailChangeIn 定义用户自助变更登录邮箱的输入结构体。
// 邮箱与当前口令必须同时提供：口令用于证明操作者本人，避免仅凭被窃会话改绑凭据后
// 借找回密码流程永久接管账号。
type UserSelfEmailChangeIn struct {
	// Email 新邮箱地址，必填，须符合邮箱格式且未被其他账号占用
	Email string `json:"email" binding:"required,min=10,max=128,email"`
	// Password 当前登录口令，必填，用于本次变更的再认证
	Password string `json:"password" binding:"required,min=8,max=64,ascii"`
}

// UserSessionOut 定义登录 / 刷新的会话输出：令牌只写入 HttpOnly Cookie，响应体仅返回过期时间，
// 供前端安排续期，避免令牌进入脚本可读的存储。
type UserSessionOut struct {
	// ExpiresAt 是本次签发令牌的过期时间
	ExpiresAt time.Time `json:"expiresAt"`
}

// UserPasswordLoginIn 定义密码登录的输入结构体
// 包含用户名和密码信息
type UserPasswordLoginIn struct {
	Username string `json:"username" viper:"username" prompt:"请输入用户名" binding:"required,min=6,max=32,alphaunicode"`                                   // 用户名，必填，6-32个字符，支持Unicode字母
	Password string `json:"password" viper:"password" prompt:"请输入密码" mask:"true" confirm:"true" binding:"required,min=8,max=64,ascii,strongPassword"` // 密码，必填，8-64个ASCII字符，需满足强密码要求
}

// UserRegisterIn 定义用户注册的输入结构体
// 继承UserProfileChangeIn和UserPasswordLoginIn，包含注册所需的所有信息
type UserRegisterIn struct {
	UserProfileChangeIn
	UserPasswordLoginIn
}

// NickleNameEqualsUsernameError 校验昵称不得与登录用户名相同。
// 昵称与账号名同值时返回可本地化的 400 业务错误（error.nickleNameEqualsUsername），
// 供创建用户与资料修改链路统一复用；不同值返回 nil。
func NickleNameEqualsUsernameError(nickleName, username string) *response.CodeError {
	if nickleName == username {
		return response.CreateBadBodyMessageError("nickleNameEqualsUsername")
	}
	return nil
}

// UserPasswordResetIn 定义用户密码重置的输入结构体
// 包含旧密码和新密码信息
type UserPasswordResetIn struct {
	OldPassword string `json:"oldPassword" binding:"required,min=8,max=64,ascii"`          // 旧密码，必填，8-64个ASCII字符
	NewPassword string `json:"newPassword" binding:"required,min=8,max=64,strongPassword"` // 新密码，必填，8-64个ASCII字符，需满足强密码要求
}

// UserPasswordForgotIn 定义忘记密码申请的输入结构体
// 用户在未登录态提交账号名与邮箱地址，后端校验两者与库内一致后才发送重置邮件
type UserPasswordForgotIn struct {
	Username string `json:"username" viper:"username" prompt:"请输入账号名" binding:"required,min=6,max=32,alphaunicode"` // 账号名，必填，6-32个字符，支持Unicode字母
	Email    string `json:"email" viper:"email" prompt:"请输入邮箱地址" binding:"required,min=10,max=128,email"`           // 邮箱地址，必填，10-128个字符，需符合邮箱格式
}

// UserPasswordResetByTokenIn 定义通过邮件链接令牌重置密码的输入结构体
// 令牌由 forgot 接口生成并随邮件链接发送，过期或使用后失效
type UserPasswordResetByTokenIn struct {
	Token       string `json:"token" binding:"required,min=16" prompt:"请输入重置令牌"`                           // 重置令牌，必填
	NewPassword string `json:"newPassword" binding:"required,min=8,max=64,strongPassword" prompt:"请输入新密码"` // 新密码，必填，8-64个ASCII字符，需满足强密码要求
}

// UserAccessKeyCreateIn 定义创建访问密钥的输入结构体
// 包含访问密钥的启用状态、描述、可用领域、生效租户和过期时间
type UserAccessKeyCreateIn struct {
	Enabled     bool          `json:"enabled" default:"true"`                                     // 是否启用，默认为true
	Description string        `json:"description" binding:"required,min=6,max=256"`               // 描述，必填，6-256个字符
	Domains     []auth.Domain `json:"domains" binding:"required,min=1,dive,enum=accessKeyDomain"` // 可用领域，必填，至少一个，取值来自枚举类 accessKeyDomain
	// Tenants 生效的租户，必填至少一个：密钥只在这些租户内可用（最小权限上限）
	Tenants   []string   `json:"tenants" binding:"required,min=1,max=16,dive,min=1,max=32"`
	ExpiredAt *time.Time `json:"expiredAt" default:"-" binding:"omitempty,gtCurrentTime"` // 过期时间，可选，需晚于当前时间
}

// UserAccessKeyUpdateIn 定义更新访问密钥的输入结构体。
// 允许调整可用领域与生效租户：密钥 ID / Secret 由创建时生成，过期时间在创建时确定，均不支持修改。
// 租户为整体替换语义，且同样必填至少一个，避免更新后退化为「不受租户约束」。
type UserAccessKeyUpdateIn struct {
	// Domains 可用领域，必填至少一个，取值来自枚举类 accessKeyDomain
	Domains []auth.Domain `json:"domains" binding:"required,min=1,dive,enum=accessKeyDomain"`
	// Tenants 生效的租户，必填至少一个，整体替换原绑定
	Tenants []string `json:"tenants" binding:"required,min=1,max=16,dive,min=1,max=32"`
}

// AuthorizationInfoOut 定义用户授权信息的输出结构体
// 只包含 RBAC 模型、策略行与用户可访问的租户：角色不参与鉴权，故不返回角色数据
type AuthorizationInfoOut struct {
	Model    string     `json:"model"`    // RBAC模型名称
	Policies [][]string `json:"policies"` // 策略行：g 行 4 列，p 行 6 列
	Tenants  []string   `json:"tenants"`  // 用户可访问的租户列表
	// CurrentTenant 用户最近选择的租户（服务端权威来源）；为空表示尚未选择
	// （库内该列为 NULL：从未选择，或所选租户已被删除由外键 SET NULL 清空），
	// 前端据此决定登录后落在哪个租户，避免落到无权限的租户逐个接口 403
	CurrentTenant string `json:"currentTenant"`
	// User 当前登录用户的基础信息：令牌只存在于 HttpOnly Cookie，前端无法再解析载荷，
	// 因此昵称/邮箱/用户标识由接口下发。
	User AuthorizationUserOut `json:"user"`
	// ExpiresAt 当前令牌的过期时间，供前端安排续期；无 JWT 声明（如 Access Key 调用）时为零值。
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// IssuedAt 当前令牌的签发时间，前端用于展示会话信息。
	IssuedAt *time.Time `json:"issuedAt,omitempty"`
}

// AuthorizationUserOut 是授权信息里附带的当前用户基础信息。
type AuthorizationUserOut struct {
	// UnionID 用户全局唯一标识
	UnionID string `json:"unionID"`
	// NickleName 用户昵称
	NickleName string `json:"nickleName"`
	// Email 用户邮箱
	Email string `json:"email"`
	// AvatarUpdatedAt 头像的更新时间：无头像时缺省，
	// 前端以该字段判断是否需要再拉取 avatar/get 的头像字节
	AvatarUpdatedAt *time.Time `json:"avatarUpdatedAt,omitempty"`
}

// UserAccessKeyOut 定义访问密钥的输出结构体
// 继承BaseItemOut，包含访问密钥的详细信息
// AccessKeySecret 仅在创建成功响应中返回一次明文，其余响应留空并由 omitempty 省略
type UserAccessKeyOut struct {
	utils.BaseItemOut
	Enabled         bool          `json:"enabled"`                   // 是否启用
	AccessKeyID     string        `json:"accessKeyID"`               // 访问密钥ID
	AccessKeySecret string        `json:"accessKeySecret,omitempty"` // 访问密钥Secret，仅创建响应返回一次
	Description     string        `json:"description"`               // 描述信息
	Domains         []auth.Domain `json:"domains"`                   // 可用领域，取值来自枚举类 accessKeyDomain
	Tenants         []string      `json:"tenants"`                   // 生效的租户（密钥权限上限）
	ExpiredAt       *time.Time    `json:"expiredAt"`                 // 过期时间
	LastAccessAt    *time.Time    `json:"lastAccessAt"`              // 最后访问时间
}

// UserFrontendConfigOut 定义用户前端页面配置的输出结构体
// 用于查询/同步接口返回用户当前的配置内容与并发校验元数据
type UserFrontendConfigOut struct {
	SyncEnabled bool   `json:"syncEnabled"` // 是否开启前端配置同步
	Hash        string `json:"hash"`        // 配置内容的 SHA-256 十六进制摘要
	Version     uint64 `json:"version"`     // 配置版本号，每次成功同步递增
	Config      string `json:"config"`      // 配置内容（JSON 文本）
}

// UserFrontendConfigSyncIn 定义前端配置同步上传的输入结构体
// 携带上一次同步的哈希与版本号，用于乐观锁并发校验：
// 任一不一致说明其他浏览器已抢先更新，后端拒绝本次写入
type UserFrontendConfigSyncIn struct {
	PrevHash    string `json:"prevHash"`                            // 上一次同步的配置哈希，首次同步为空字符串
	PrevVersion uint64 `json:"prevVersion"`                         // 上一次同步的配置版本号，首次同步为 0
	Config      string `json:"config" binding:"required,max=65536"` // 新的配置内容（JSON 文本），必填且不超过 64KB
}

// UserFrontendConfigSyncEnabledIn 定义前端配置同步开关的输入结构体
type UserFrontendConfigSyncEnabledIn struct {
	Enabled bool `json:"enabled"` // 是否开启前端配置同步
}

// frontendConfigHash 计算前端配置内容的 SHA-256 十六进制摘要
// 配置内容相同时摘要相同，用于乐观锁并发校验
func frontendConfigHash(config string) string {
	sum := sha256.Sum256([]byte(config))
	return hex.EncodeToString(sum[:])
}

// UserPasswordLogin 处理用户密码登录请求
// 路由：POST /api/v1/user/password/login
// 功能：验证用户名密码并颁发JWT令牌。
//
// 在校验口令之前先做双维度限流（来源地址 + 账号名）：登录失败响应本身就会暴露
// 「账号是否存在」的差异，若不限流，攻击者既能全速在线爆破单个账号，也能以固定口令
// 对撞库清单做凭证填充。两个维度任一超限即返回 429；Redis 故障时限流不可用，
// 此处选择放行并记告警——限流属纵深防御，不应因缓存故障让所有人都无法登录。
func UserPasswordLogin(c *gin.Context, deps views.Deps) {
	var in UserPasswordLoginIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	limiters := deps.RateLimiterFactory
	for _, dimension := range []string{
		"ip:" + rateLimitDimension(c.ClientIP()),
		"account:" + rateLimitDimension(strings.ToLower(strings.TrimSpace(in.Username))),
	} {
		if allowed, err := limiters.Allow(c, middlewares.RateLimiterLogin, dimension); err != nil {
			logger.Warnf(c, nil, "login rate limiter unavailable, allow the request, cause: %v", err)
		} else if !allowed {
			response.ErrTooManyRequests.AbortWithGinH(c)
			return
		}
	}
	var user core.User
	// 从数据库查询用户（必须执行SQL查询以确保安全）
	err := deps.Core.Database(c).Take(&user, &core.User{Username: in.Username, Active: true}).Error
	// 验证密码
	passwordValid := user.Password != nil && crypto.CheckPassword(user.Password.Value(), in.Password)
	auth := deps.Auth.JWT()
	// 检查登录是否成功
	if err != nil || user.UnionID.IsNil() || !passwordValid {
		response.ErrUsernamePasswordCheckFailed.AbortWithGinH(c)
		return
	} else if token, expiresAt, codeErr := auth.SignSession(&user); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	} else {
		// 令牌只经 HttpOnly Cookie 下发：响应体不含令牌，脚本无法读取或持久化。
		auth.TokenCookieInject(c, token)
		response.SimpleOK.AbortWithGinW(c, UserSessionOut{ExpiresAt: expiresAt})
		return
	}
}

// rateLimitDimension 把限流维度取值收敛为可安全入键的摘要。
// 维度取值可能来自用户输入（账号名）或网络地址，一律经 SHA-256 十六进制摘要后再拼进
// 计数键：既收敛键长，也避免明文账号 / 来源地址落入 Redis 键空间与慢查询日志。
// 场景前缀（login / password-reset）由限流器工厂统一拼接，本函数只负责维度内的区分值。
func rateLimitDimension(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// UserPasswordForgot 处理忘记密码申请请求
// 路由：POST /api/v1/user/password/forgot
// 功能：系统未启用或未配置 SMTP 时直接禁止（避免开放无意义功能）；校验账号名与
// 邮箱与库内一致后，生成带有效期的重置令牌并异步发送一封含重置链接的邮件至用户邮箱。
//
// 防枚举与限流：为避免攻击者据响应差异批量验证「账号名↔邮箱」配对（撞库前的标准情报收集），
// 无论账号是否存在、是否与邮箱匹配，一律返回同一成功响应，差异（未命中 / 落库失败 / 入队失败）
// 只写入服务端日志；同时对请求来源地址按配置限额做窗口限流（response.ErrTooManyRequests）。
func UserPasswordForgot(c *gin.Context, deps views.Deps) {
	var in UserPasswordForgotIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	// 通过全局功能开关注册表判断密码重置功能是否可用：系统邮件未启用或配置不完整时自动禁用
	if !deps.FeatureRegistry.IsEnabled(features.PasswordResetKey) {
		response.ErrPasswordResetUnavailable.AbortWithGinH(c)
		return
	}
	// 按请求来源地址维度限流：账号枚举会不断更换「账号名 + 邮箱」组合（每次都是新键），
	// 按组合计数永不触发；来源地址才是能对枚举总量形成约束的请求侧常量。
	// Redis 故障时限流不可用，此处选择放行而非拒绝——限流属纵深防御，不应因缓存故障阻断正常的
	// 密码找回；即使放行，防枚举的统一响应与日志留痕仍然生效。
	if allowed, err := deps.RateLimiterFactory.
		Allow(c, middlewares.RateLimiterPasswordReset, "ip:"+rateLimitDimension(c.ClientIP())); err != nil {
		logger.Warnf(c, nil, "password reset rate limiter unavailable, allow the request, cause: %v", err)
	} else if !allowed {
		response.ErrTooManyRequests.AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)
	// 校验账号名与邮箱与库内一致；不一致或账号不存在时不发信，但响应与命中情形保持一致，
	// 差异只写日志，避免攻击者据响应差异批量验证「账号名↔邮箱」配对关系。
	var user core.User
	if err := db.Take(&user, &core.User{Username: in.Username, Email: in.Email, Active: true}).Error; err != nil || user.UnionID.IsNil() {
		logger.Warnf(c, nil, "password reset request was not matched by an active account, username=%s email=%s", in.Username, in.Email)
		response.SimpleOK.AbortWithGinH(c)
		return
	}
	// 生成高熵随机令牌，仅将 SHA-256 摘要入库，防止数据库泄露后令牌被直接使用
	token, err := crypto.GenerateRandomBase64String(48)
	if err != nil {
		logger.Errorf(c, nil, "cannot generate password reset token for user %s, cause: %v", user.UnionID.String(), err)
		response.SimpleOK.AbortWithGinH(c)
		return
	}
	sum := sha256.Sum256([]byte(token))
	cfg := deps.Config
	reset := core.UserPasswordReset{
		UserUnionID: user.UnionID,
		Email:       user.Email,
		TokenHash:   hex.EncodeToString(sum[:]),
		ExpiredAt:   time.Now().Add(cfg.PasswordReset.TokenTTL),
	}
	if err := db.Create(&reset).Error; err != nil {
		logger.Errorf(c, nil, "cannot create password reset record for user %s, cause: %v", user.UnionID.String(), err)
		response.SimpleOK.AbortWithGinH(c)
		return
	}
	// 组装前端重置链接（含语言段与令牌参数），供用户点击或在浏览器中复制访问
	lang := base.DefaultLanguage.String()
	resetURL := fmt.Sprintf(
		"%s/%s/auth/reset-password?token=%s",
		strings.TrimRight(cfg.FrontendBaseURL, "/"),
		lang,
		token,
	)
	// 入队 mail:send 异步任务，经 locale 模板渲染标题/正文并投递 HTML 邮件
	task, err := mailpkg.NewMailSendTask(mailpkg.MailSendInput{
		To: user.Email,
		Message: message.Message{
			Template:    "password.reset",
			ContentType: base.MediaTypeHTML, // 重置密码邮件在消息定义层声明为 HTML 正文
			Params: map[string]any{
				"Username": user.Username,
				"ResetURL": resetURL,
				"TokenTTL": cfg.PasswordReset.TokenTTL.String(),
			},
		},
		Language: lang,
	})
	if err != nil {
		logger.Errorf(c, nil, "cannot build password reset mail task for user %s, cause: %v", user.UnionID.String(), err)
		response.SimpleOK.AbortWithGinH(c)
		return
	}
	if _, err = deps.PipelineClient.EnqueueContext(c, task, asynq.MaxRetry(3)); err != nil {
		logger.Errorf(c, nil, "cannot enqueue password reset mail for user %s, cause: %v", user.UnionID.String(), err)
		response.SimpleOK.AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// UserPasswordResetByToken 处理通过邮件链接令牌重置密码请求
// 路由：POST /api/v1/user/password/reset
// 功能：校验令牌存在、未使用且未过期，在同一事务中标记令牌已使用并更新用户密码。
func UserPasswordResetByToken(c *gin.Context, deps views.Deps) {
	var in UserPasswordResetByTokenIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	// 计算令牌摘要并查询有效的重置记录（未使用且未过期）
	sum := sha256.Sum256([]byte(in.Token))
	var reset core.UserPasswordReset
	err := db.Where("token_hash = ? AND used = ? AND expired_at > ?", hex.EncodeToString(sum[:]), false, time.Now()).First(&reset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || reset.ID == 0 {
		response.ErrPasswordResetTokenInvalid.AbortWithGinH(c)
		return
	} else if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 加载目标用户（用户已在上次申请后删除时视为令牌无效）
	var user core.User
	if err := db.Take(&user, "union_id = ?", reset.UserUnionID).Error; err != nil {
		response.ErrPasswordResetTokenInvalid.AbortWithGinH(c)
		return
	}
	// 同一事务内作废该用户全部可用的重置令牌并更新密码，保证单次有效与数据一致。
	// 一个用户可能已发送多封有效的重置邮件，任一个链接使用后其余链接应自动失效：
	// 因此将同一用户所有尚未使用的令牌统一标记为已使用，而非仅当前令牌。
	if err := db.Transaction(func(tx *database.DB) error {
		if err := tx.Model(&core.UserPasswordReset{}).
			Where("user_union_id = ? AND used = ?", user.UnionID, false).
			Update("used", true).Error; err != nil {
			return errors.WithStack(err)
		}
		return user.ResetPassword(tx, in.NewPassword)
	}); err != nil {
		logger.Errorf(c, nil, "cannot reset password of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// UserSelfPasswordReset 处理用户密码重置请求
// 路由：POST /api/v1/user/self/password/reset
// 功能：验证旧密码后更新为新密码
func UserSelfPasswordReset(c *gin.Context, deps views.Deps) {
	var in UserPasswordResetIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)
	// 从数据库重新加载用户信息（必须执行SQL查询以确保安全）
	err := db.Take(&user, &core.User{UnionID: user.UnionID, Active: true}).Error
	// 验证旧密码
	passwordValid := user.Password != nil && crypto.CheckPassword(user.Password.Value(), in.OldPassword)
	if err != nil || user.UnionID.IsNil() || !passwordValid {
		response.ErrOldPasswordCheckFailed.AbortWithGinH(c)
		return
	} else if err := user.ResetPassword(db, in.NewPassword); err != nil {
		// 密码重置失败
		logger := middlewares.GetLogger(c)
		logger.Errorf(c, nil, "cannot reset password, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else {
		// 密码重置成功
		response.SimpleOK.AbortWithGinH(c)
		return
	}
}

// UserSelfProfileChange 处理用户个人资料修改请求
// 路由：POST /api/v1/user/self/profile/change
// 功能：更新用户昵称并刷新JWT令牌。
//
// 邮箱是「账号名 + 邮箱」找回密码流程的配对凭据，其变更必须先以当前口令再次认证
// （见 UserSelfEmailChange）：把高危的凭据变更与低危的资料变更拆成两个接口，
// 各自只需最小校验，也避免「改昵称却顺带改掉登录凭据」这类隐式副作用。
func UserSelfProfileChange(c *gin.Context, deps views.Deps) {
	var in UserSelfProfileChangeIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	// 从数据库重新加载用户（必须执行SQL查询以确保安全）：既确认账号仍启用，
	// 也拿到密码列密文用于随后的令牌签发（令牌绑定凭据指纹）
	var current core.User
	if err := db.Take(&current, &core.User{UnionID: user.UnionID, Active: true}).Error; err != nil || current.UnionID.IsNil() {
		logger.Errorf(c, nil, "cannot load user %s for profile change, cause: %v", user.UnionID.String(), err)
		response.ErrUserNotExist.AbortWithGinH(c)
		return
	}
	// 昵称不得与登录用户名相同：同值会让账号展示与登录标识失去区分度
	if codeErr := NickleNameEqualsUsernameError(in.NickleName, current.Username); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	// 只更新昵称：邮箱变更走独立接口，此处不接受也不写入该列
	if err := db.Model(&current).Update("nickle_name", in.NickleName).Error; err != nil {
		logger.Errorf(c, nil, "cannot change user %s's profile, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 更新内存中的用户信息并刷新JWT令牌（令牌含昵称声明，需保持与库内一致）。
	// 复用当前会话的 AuthTime：换发令牌不得重置会话绝对有效期。
	current.NickleName = in.NickleName
	auth := deps.Auth.JWT()
	if token, expiresAt, codeErr := auth.SignSessionWithAuthTime(&current, sessionAuthTime(c)); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	} else {
		// 将新令牌注入Cookie（响应体不返回令牌）
		auth.TokenCookieInject(c, token)
		response.SimpleOK.AbortWithGinW(c, UserSessionOut{ExpiresAt: expiresAt})
		return
	}
}

// UserSelfEmailChange 处理用户自助变更登录邮箱的请求
// 路由：POST /api/v1/user/self/email/change
// 功能：校验当前口令后更新邮箱，并重新签发JWT令牌。
//
// 与昵称不同，邮箱是「账号名 + 邮箱」找回密码流程的配对凭据：若只凭会话就能改绑，
// 持有被窃会话（含 XSS 窃取的令牌）的攻击者可以改邮箱后立即走找回流程设置新口令，
// 把临时入侵升级为永久接管。故本接口独立于资料更新，强制要求当前口令再认证。
func UserSelfEmailChange(c *gin.Context, deps views.Deps) {
	var in UserSelfEmailChangeIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	// 从数据库重新加载用户：取最新邮箱判断是否真的变更，并拿密码列明文用于口令校验
	var current core.User
	if err := db.Take(&current, &core.User{UnionID: user.UnionID, Active: true}).Error; err != nil || current.UnionID.IsNil() {
		logger.Errorf(c, nil, "cannot load user %s for email change, cause: %v", user.UnionID.String(), err)
		response.ErrUserNotExist.AbortWithGinH(c)
		return
	}
	// 与当前邮箱一致时幂等成功：不写库、不轮换令牌，避免无变更的请求打断在途会话
	if current.Email == in.Email {
		response.SimpleOK.AbortWithGinH(c)
		return
	}
	// 当前口令复核：口令缺失或错误一律拒绝，避免「不传即跳过」
	if current.Password == nil || !crypto.CheckPassword(current.Password.Value(), in.Password) {
		response.ErrOldPasswordCheckFailed.AbortWithGinH(c)
		return
	}
	// 邮箱全局唯一：先查重给出明确业务错误，唯一索引仍是并发下的最终兜底
	var occupied int64
	if err := db.Model(&core.User{}).Where("email = ? AND union_id <> ?", in.Email, current.UnionID).Count(&occupied).Error; err != nil {
		logger.Errorf(c, nil, "cannot check email occupation for user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if occupied > 0 {
		response.ErrUsernameOrEmailAlreadyExist.AbortWithGinH(c)
		return
	}
	if err := db.Model(&core.User{}).Where("union_id = ?", current.UnionID).Update("email", in.Email).Error; err != nil {
		logger.Errorf(c, nil, "cannot change user %s's email, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 邮箱已变更：令牌含 email 声明，需重新签发并注入 Cookie（响应体不返回令牌）。
	// 同样继承当前 AuthTime，避免借邮箱变更把会话绝对有效期重置成新的 168h。
	current.Email = in.Email
	auth := deps.Auth.JWT()
	token, expiresAt, codeErr := auth.SignSessionWithAuthTime(&current, sessionAuthTime(c))
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	auth.TokenCookieInject(c, token)
	response.SimpleOK.AbortWithGinW(c, UserSessionOut{ExpiresAt: expiresAt})
}

// UserSelfJwtRefresh 处理JWT令牌刷新请求
// 路由：POST /api/v1/user/jwt/refresh（豁免强制认证与授权，用过期 access token 换发）
// 功能：刷新当前用户的JWT令牌
func UserSelfJwtRefresh(c *gin.Context, deps views.Deps) {
	auth := deps.Auth.JWT()
	// 刷新令牌
	newToken, expiresAt, codeErr := auth.RefreshSession(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	// 将新令牌注入Cookie；响应体只返回过期时间，供前端重排续期定时器
	auth.TokenCookieInject(c, newToken)
	response.SimpleOK.AbortWithGinW(c, UserSessionOut{ExpiresAt: expiresAt})
}

// sessionAuthTime 返回当前请求会话的首次登录时间；无 JWT 声明（如 Access Key 调用）时返回 0，
// 由签发方法按当前时间兜底。
func sessionAuthTime(c *gin.Context) int64 {
	if claims := middlewares.TokenClaims(c); claims != nil {
		return claims.AuthTime
	}
	return 0
}

// UserSignOut 清除登录态：删除 HttpOnly Cookie 中的令牌。
// 路由：POST /api/v1/user/sign-out
// 令牌可能已过期或已失效，清除动作必须幂等可执行，因此挂在公共链上、不做认证。
func UserSignOut(c *gin.Context, deps views.Deps) {
	deps.Auth.JWT().ClearTokenCookie(c)
	response.SimpleOK.AbortWithGinH(c)
}

// UserSelfAuthorizationInfoGet 获取用户授权信息
// 路由：POST /api/v1/user/self/authorization-info/get
// 功能：返回当前用户的成员关系（g 行）、所属用户组的权限策略（p 行）与可访问的租户。
// 前端 can(obj, act) 以当前租户对该结果执行 enforce，角色不参与鉴权故不下发。
func UserSelfAuthorizationInfoGet(c *gin.Context, deps views.Deps) {
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)

	// 单条 SQL 完成：取用户 g 行、按成员组取 p 行、按是否持有 "*" 关系决定租户全集，
	// 并用 PostgreSQL json_agg 直接产出前端 Casbin StringAdapter 所需的 [][]string 形状。
	// 视图层不做去重、排序或逐行结构转换。
	// 租户集合只取 active：已暂停的租户不得进入可见集合，否则切换器仍会展示它，
	// 用户点进去只会得到 1409（租户已暂停），表现为「权限坏了」而不是「租户已停用」。
	const query = `
WITH memberships AS (
    SELECT v1 AS group_node, v2 AS nsp
    FROM rbac_policies
    WHERE ptype = ? AND v0 = ?
),
policy_rows AS (
    SELECT 0 AS ord, ptype, v0, v1, v2,
           json_build_array(ptype, v0, v1, v2, v3) AS policy_json
    FROM rbac_policies
    WHERE ptype = ? AND v0 IN (SELECT group_node FROM memberships)
    UNION ALL
    SELECT 1 AS ord, ptype, v0, v1, v2,
           json_build_array(ptype, v0, v1, v2)
    FROM rbac_policies
    WHERE ptype = ? AND v0 = ?
)
SELECT
    (SELECT COALESCE(json_agg(policy_json ORDER BY ord, ptype, v0, v1, v2), '[]'::json)
       FROM policy_rows) AS policies,
    (SELECT COALESCE(json_agg(name ORDER BY name), '[]'::json)
       FROM tenants
      WHERE (EXISTS (SELECT 1 FROM memberships WHERE nsp = ?)
         OR name IN (SELECT nsp FROM memberships WHERE nsp <> ?))
        AND status = ?
    ) AS tenants`
	var row struct {
		Policies string
		Tenants  string
	}
	if err := db.Raw(query,
		base.GroupLabel, user.UnionID.String(), // memberships
		base.PolicyLabel,                       // 成员组的 p 行
		base.GroupLabel, user.UnionID.String(), // 用户自身的 g 行
		base.WideMatchLabel, base.WideMatchLabel, // 持有 "*" 时返回全部租户
		models.TenantStatusActive, // 只返回处于正常可用状态的租户
	).Scan(&row).Error; err != nil {
		logger.Errorf(c, nil, "bad authorization info, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	out := AuthorizationInfoOut{
		Model: base.RbacModel,
		User: AuthorizationUserOut{
			UnionID:         user.UnionID.String(),
			NickleName:      user.NickleName,
			Email:           user.Email,
			AvatarUpdatedAt: user.AvatarUpdatedAt,
		},
	}
	// 令牌只存在于 HttpOnly Cookie，前端无法解析载荷；过期/签发时间由本次请求的 JWT 声明确认。
	if claims := middlewares.TokenClaims(c); claims != nil {
		if claims.ExpiresAt != nil {
			expiresAt := claims.ExpiresAt.Time
			out.ExpiresAt = &expiresAt
		}
		if claims.IssuedAt != nil {
			issuedAt := claims.IssuedAt.Time
			out.IssuedAt = &issuedAt
		}
	}
	// 库内为 NULL 时下发空串：前端以「空串 = 尚未选择」判定，无需区分 NULL
	if user.CurrentTenant != nil {
		out.CurrentTenant = *user.CurrentTenant
	}
	if err := json.Unmarshal([]byte(row.Policies), &out.Policies); err != nil {
		logger.Errorf(c, nil, "bad authorization policies, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := json.Unmarshal([]byte(row.Tenants), &out.Tenants); err != nil {
		logger.Errorf(c, nil, "bad authorization tenants, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回授权信息
	response.SimpleOK.AbortWithGinW(c, out)
}

// UserSelfAccessKeyListGet 获取用户访问密钥列表
// 路由：POST /api/v1/user/self/access-key/list
// 功能：获取当前用户的所有访问密钥
func UserSelfAccessKeyListGet(c *gin.Context, deps views.Deps) {
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)

	// 查询用户的所有访问密钥
	var keys []*core.AccessKey
	if err := db.Find(&keys, "user_union_id = ?", user.UnionID).Error; err != nil {
		logger.Errorf(c, nil, "bad access key, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 一次取全租户绑定，避免逐条查询
	keyIDs := make([]uint, 0, len(keys))
	for _, key := range keys {
		keyIDs = append(keyIDs, key.ID)
	}
	bindings, err := core.TenantNamesOfAccessKeys(db, keyIDs)
	if err != nil {
		logger.Errorf(c, nil, "bad access key tenants, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 构建返回结果
	// 列表不回显 secret：secret 仅在创建成功响应中返回一次，避免被长期留存或泄露
	out := make([]*UserAccessKeyOut, 0, len(keys))
	for _, key := range keys {
		out = append(out, &UserAccessKeyOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        key.ID,
				CreatedAt: key.CreatedAt,
				UpdatedAt: key.UpdatedAt,
			},
			Enabled:      key.Enabled,
			AccessKeyID:  key.AccessKeyID,
			Description:  key.Description,
			Domains:      key.Domains(),
			Tenants:      bindings[key.ID],
			ExpiredAt:    key.RawExpiredAt,
			LastAccessAt: key.LastAccessAt,
		})
	}

	// 返回访问密钥列表
	response.SimpleOK.AbortWithGinW(c, out)
}

// UserSelfAccessKeyCreate 创建访问密钥
// 路由：POST /api/v1/user/self/access-key/create
// 功能：为用户创建新的访问密钥
func UserSelfAccessKeyCreate(c *gin.Context, deps views.Deps) {
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	var in UserAccessKeyCreateIn
	// 设置默认值
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	logger := middlewares.GetLogger(c)
	// 绑定租户不得超出操作者自身的成员范围，否则等于借密钥把权限外扩到无权租户
	tenants := utils.Unique(in.Tenants)
	if codeErr := ensureTenantsGrantable(db, user.UnionID, tenants); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	// 创建新的访问密钥对象：可用领域与生效租户均由前端显式选择（web / reporter、具体租户），不提供隐式默认
	key, err := core.NewAccessKey(user, in.Enabled, in.Description, in.ExpiredAt, in.Domains, tenants)
	if err != nil {
		if errors.Is(err, auth.ErrAccessKeyDomainRequired) || errors.Is(err, auth.ErrAccessKeyDomainInvalid) ||
			errors.Is(err, auth.ErrAccessKeyTenantRequired) || errors.Is(err, auth.ErrAccessKeyTenantNotFound) {
			response.CreateBadBodyError(err).AbortWithGinH(c)
			return
		}
		logger.Errorf(c, nil, "cannot build access key for user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 获取配置信息
	cfg := deps.Config

	// 使用复用方法在事务中创建访问密钥
	if err := key.CreateWithLimit(db, int(cfg.Auth.AccessKeyCount)); err != nil {
		if err == core.ErrTooManyAccessKey {
			response.ErrTooManyAccessKey.AbortWithGinH(c)
		} else {
			response.CreateAccidentError(err).AbortWithGinH(c)
		}
		return
	}

	// 创建成功，返回创建的访问密钥信息（secret 仅此一次返回，前端须提示用户立即保存）
	response.SimpleOK.AbortWithGinW(c, UserAccessKeyOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        key.ID,
			CreatedAt: key.CreatedAt,
			UpdatedAt: key.UpdatedAt,
		},
		Enabled:         key.Enabled,
		AccessKeyID:     key.AccessKeyID,
		AccessKeySecret: key.Secret(),
		Description:     key.Description,
		Domains:         key.Domains(),
		Tenants:         key.Tenants(),
		ExpiredAt:       key.RawExpiredAt,
		LastAccessAt:    key.LastAccessAt,
	})
}

// UserSelfAccessKeyUpdate 更新访问密钥的可用领域与生效租户
// 路由：POST /api/v1/user/self/access-key/:id/update
// 功能：调整指定访问密钥的可用领域（web / reporter）与生效租户（整体替换）。
//
// 领域决定凭据可用于哪些对外服务（管理端 Web API / 采集端上报），租户决定凭据能在哪些租户内使用。
// 认证侧每次请求都从数据库读取密钥与绑定，故更新后立即生效，无需清理缓存。查询与更新都以 user_union_id 收敛，
// 他人的密钥一律按不存在处理，避免泄露密钥是否存在。
func UserSelfAccessKeyUpdate(c *gin.Context, deps views.Deps) {
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 获取URL路径参数
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}

	var in UserAccessKeyUpdateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 去重：绑定校验只保证取值合法，重复项会让 JSONB 数组与绑定表出现冗余元素
	domains := utils.Unique(in.Domains)
	tenants := utils.Unique(in.Tenants)
	// 领域取值在模型层再校验一次，与创建路径的口径保持一致
	if err := auth.ValidateDomains(domains); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	key := core.AccessKey{}
	if err := db.First(&key, "id = ? AND user_union_id = ?", id, user.UnionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 与创建同口径：绑定集合不得超出操作者自身的成员范围
	if codeErr := ensureTenantsGrantable(db, user.UnionID, tenants); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	key.DomainsJSON = datatypes.NewJSONSlice(domains)
	if err := db.Model(&key).Update("domains", key.DomainsJSON).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 租户为整体替换语义（内部先清后插，同一事务）
	if err := key.ReplaceTenants(db, tenants); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回更新后的访问密钥信息（与列表一致：不回显 secret）
	response.SimpleOK.AbortWithGinW(c, UserAccessKeyOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        key.ID,
			CreatedAt: key.CreatedAt,
			UpdatedAt: key.UpdatedAt,
		},
		Enabled:      key.Enabled,
		AccessKeyID:  key.AccessKeyID,
		Description:  key.Description,
		Domains:      key.Domains(),
		Tenants:      key.Tenants(),
		ExpiredAt:    key.RawExpiredAt,
		LastAccessAt: key.LastAccessAt,
	})
}

// ensureTenantsGrantable 校验所选租户存在，且操作者在其中都具备成员关系（含 "*" 超级管理员）。
// 访问密钥是权限上限，若允许绑定到自己无权的租户，就会绕过 RBAC 把权限外扩到其他租户；
// 因此创建与更新都必须先做这道校验，运行期 RBAC 仍在此基础上继续生效（两者取交集）。
//
// 参数:
//   - db: 核心数据库连接
//   - unionID: 操作者用户标识
//   - tenants: 待绑定的租户集合
//
// 返回:
//   - *response.CodeError: 未指定租户返回参数错误，租户不存在返回 ErrTenantDoesNotExist，
//     存在无权租户时返回 response.ErrPrivilegeEscalationDenied，查询失败返回意外错误
func ensureTenantsGrantable(db *database.DB, unionID serializer.HexUUID, tenants []string) *response.CodeError {
	if len(tenants) == 0 {
		return response.CreateBadBodyError(auth.ErrAccessKeyTenantRequired)
	}
	// 先校验存在性：绑定表对 tenants(name) 有外键，未命中会让落库以 500 收场
	for _, tenant := range tenants {
		if !core.TenantExist(tenant) {
			return response.ErrTenantDoesNotExist
		}
	}
	// 成员关系判定与认证期同源（含 "*" 通配），一次查询覆盖全部租户
	member, err := core.IsTenantMember(db, unionID.String(), tenants...)
	if err != nil {
		return response.CreateAccidentError(err)
	}
	if !member {
		return response.ErrPrivilegeEscalationDenied
	}
	return nil
}

// UserSelfAccessKeyRemove 删除访问密钥
// 路由：POST /api/v1/user/self/access-key/:id/remove
// 功能：删除指定ID的访问密钥
func UserSelfAccessKeyRemove(c *gin.Context, deps views.Deps) {
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 获取URL路径参数
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}

	// 删除访问密钥
	db := deps.Core.Database(c)
	if err := db.Delete(&core.AccessKey{}, "id = ? AND user_union_id = ?", id, user.UnionID).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回成功响应
	response.SimpleOK.AbortWithGinH(c)
}

// UserSelfAccessKeyEnabled 启用或禁用访问密钥
// 路由：
//
//	POST /api/v1/user/self/access-key/:id/activate   - 启用
//	POST /api/v1/user/self/access-key/:id/deactivate - 禁用
//
// 功能：更新访问密钥的启用状态
func UserSelfAccessKeyEnabled(enabled bool) views.HandlerFunc {
	return func(c *gin.Context, deps views.Deps) {
		// 从上下文中获取当前用户
		user, codeErr := middlewares.GetUser(c)
		if codeErr != nil {
			codeErr.AbortWithGinH(c)
			return
		}

		// 获取URL路径参数
		id, ok := views.GetUint64Param(c, "id")
		if !ok {
			return
		}

		// 更新访问密钥的启用状态
		db := deps.Core.Database(c)
		var key core.AccessKey
		if err := db.Model(&key).Where("id = ? AND user_union_id = ?", id, user.UnionID).Update("enabled", enabled).Scan(&key).Error; err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		// 回填租户绑定，保持与列表 / 其他写接口的出参一致
		bindings, err := core.TenantNamesOfAccessKeys(db, []uint{key.ID})
		if err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		key.TenantNames = bindings[key.ID]

		// 返回更新后的访问密钥信息（与列表一致：不回显 secret）
		response.SimpleOK.AbortWithGinW(c, UserAccessKeyOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        key.ID,
				CreatedAt: key.CreatedAt,
				UpdatedAt: key.UpdatedAt,
			},
			Enabled:      key.Enabled,
			AccessKeyID:  key.AccessKeyID,
			Description:  key.Description,
			Domains:      key.Domains(),
			Tenants:      key.Tenants(),
			ExpiredAt:    key.RawExpiredAt,
			LastAccessAt: key.LastAccessAt,
		})
	}
}

// UserSelfFrontendConfigGet 获取当前用户的前端页面配置
// 路由：POST /api/v1/user/self/frontend-config/get
// 功能：返回用户保存的配置内容、哈希、版本号与同步开关状态，
// 前端登录后据此恢复跨主机的页面配置
func UserSelfFrontendConfigGet(c *gin.Context, deps views.Deps) {
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	// 从数据库重新加载用户配置（必须执行 SQL 查询以确保安全）
	var target core.User
	if err := db.Take(&target, &core.User{UnionID: user.UnionID}).Error; err != nil {
		logger.Errorf(c, nil, "cannot load frontend config of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 返回配置状态
	response.SimpleOK.AbortWithGinW(c, UserFrontendConfigOut{
		SyncEnabled: target.FrontendConfigSyncEnabled,
		Hash:        target.FrontendConfigHash,
		Version:     target.FrontendConfigVersion,
		Config:      target.FrontendConfig,
	})
}

// UserSelfFrontendConfigSync 同步上传当前用户的前端页面配置
// 路由：POST /api/v1/user/self/frontend-config/sync
// 功能：使用乐观锁条件更新保存配置，并发安全：
//   - 必须携带上一次同步的哈希与版本号，与数据库任一不一致则拒绝写入（其他浏览器已抢先更新）
//   - 同步开关未开启时拒绝接收配置
//
// 响应：返回同步后的最新配置状态（哈希、版本号、配置内容）
func UserSelfFrontendConfigSync(c *gin.Context, deps views.Deps) {
	var in UserFrontendConfigSyncIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	// 从数据库重新加载用户配置（必须执行 SQL 查询以确保安全）
	var target core.User
	if err := db.Take(&target, &core.User{UnionID: user.UnionID}).Error; err != nil {
		logger.Errorf(c, nil, "cannot load frontend config of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 校验同步开关，未开启时拒绝接收配置上传
	if !target.FrontendConfigSyncEnabled {
		response.ErrFrontendConfigSyncDisabled.AbortWithGinH(c)
		return
	}
	// 计算新配置的哈希与版本号
	newHash := frontendConfigHash(in.Config)
	newVersion := target.FrontendConfigVersion + 1
	// 乐观锁条件更新：哈希与版本号任一不一致（其他浏览器已更新）则 RowsAffected 为 0
	result := db.Model(&core.User{}).
		Where("union_id = ? AND frontend_config_hash = ? AND frontend_config_version = ?",
			user.UnionID.String(), in.PrevHash, in.PrevVersion).
		Updates(map[string]any{
			"frontend_config":         in.Config,
			"frontend_config_hash":    newHash,
			"frontend_config_version": newVersion,
		})
	if result.Error != nil {
		logger.Errorf(c, nil, "cannot sync frontend config of user %s, cause: %v", user.UnionID.String(), result.Error)
		response.CreateAccidentError(result.Error).AbortWithGinH(c)
		return
	} else if result.RowsAffected == 0 {
		// 并发竞态：其他浏览器已抢先更新，拒绝本次写入
		response.ErrFrontendConfigConflict.AbortWithGinH(c)
		return
	}
	// 返回同步后的最新配置状态
	response.SimpleOK.AbortWithGinW(c, UserFrontendConfigOut{
		SyncEnabled: true,
		Hash:        newHash,
		Version:     newVersion,
		Config:      in.Config,
	})
}

// UserSelfFrontendConfigSyncEnabledSet 设置当前用户的前端配置同步开关
// 路由：POST /api/v1/user/self/frontend-config/sync-enabled/set
// 功能：开启后允许浏览器上传配置，关闭后后端拒绝接收配置上传
func UserSelfFrontendConfigSyncEnabledSet(c *gin.Context, deps views.Deps) {
	var in UserFrontendConfigSyncEnabledIn
	// 绑定并验证请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 从上下文中获取当前用户
	user, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	logger := middlewares.GetLogger(c)
	db := deps.Core.Database(c)
	if err := db.Model(&core.User{}).Where("union_id = ?", user.UnionID.String()).
		Update("frontend_config_sync_enabled", in.Enabled).Error; err != nil {
		logger.Errorf(c, nil, "cannot set frontend config sync enabled of user %s, cause: %v", user.UnionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 返回成功响应
	response.SimpleOK.AbortWithGinH(c)
}
