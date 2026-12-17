package middlewares

import (
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/redis"
)

// RateLimiterName 标识一个限流场景。场景是限流器的唯一身份：配置来源、Redis 键空间前缀
// 与调用方取用方式都按场景名索引，因此新增一种需要限流的场景只需在 rateLimiterSpecs 中
// 登记「场景名 → 配置读数」一行，无需再新增中间件类型、上下文键或 Get 函数。
type RateLimiterName string

const (
	// RateLimiterPasswordReset 忘记密码申请场景：按请求来源维度限制申请频率，
	// 抬升「账号名 + 邮箱」配对枚举与撞库探测的成本。
	RateLimiterPasswordReset RateLimiterName = "password-reset"
	// RateLimiterLogin 密码登录场景：按请求来源与账号名两个维度限制尝试频率，
	// 抑制在线口令爆破与凭证填充。
	RateLimiterLogin RateLimiterName = "login"
)

// rateLimiterConfig 场景的配置读数签名：从管理端配置中取出该场景的「窗口内次数上限 + 窗口时长」。
type rateLimiterConfig func(*config.Config) (limit int, window time.Duration)

// rateLimiterSpecs 是「限流场景 → 配置来源」的登记表，也是本包的场景清单。
// 新增场景：定义 RateLimiterName 常量并在此登记一行；配置项缺省或非法会在装配期暴露，
// 不会退化为「静默不限流」。
var rateLimiterSpecs = map[RateLimiterName]rateLimiterConfig{
	RateLimiterPasswordReset: func(c *config.Config) (int, time.Duration) {
		return c.PasswordReset.RateLimit, c.PasswordReset.RateLimitWindow
	},
	RateLimiterLogin: func(c *config.Config) (int, time.Duration) {
		return c.Login.RateLimit, c.Login.RateLimitWindow
	},
}

// RateLimiterFactory 是具名限流器的工厂与容器：装配期按场景清单从配置生成固定窗口限流器，
// 作为注册期静态依赖注入视图层（views.Deps.RateLimiterFactory），处理器以场景名调用 Allow。
//
// 为什么收敛为工厂而不是「一个场景一个中间件」：限流是横切关注点，场景只会越来越多，
// 每个场景各写一对注入/取件会让中间件清单与上下文键随场景线性膨胀，且容易在新增
// 路由时漏挂。收敛后注入点只有一处（views.Deps），键空间由场景名统一前缀，新增场景只改场景清单。
type RateLimiterFactory struct {
	// limiters 场景名 → 固定窗口限流器（Redis，跨实例共享计数）
	limiters map[RateLimiterName]*redis.FixedWindowLimiter
	// local 场景名 → 进程内固定窗口限流器（Redis 故障时的降级通道）
	local map[RateLimiterName]*localFixedWindowLimiter
	// fallbackLogged 记录已告警过的场景，避免 Redis 长时间不可用时每个请求都刷一条日志
	fallbackLogged sync.Map
}

// NewRateLimiterFactory 依据管理端配置与缓存客户端装配全部已登记场景的限流器。
//
// 参数:
//   - cfg: 管理端配置（提供各场景的限流参数）
//   - client: Redis 客户端，限流计数落在这里
//
// 返回值:
//   - *RateLimiterFactory: 可直接注入上下文并供处理器取用的工厂实例
//
// 注意: 配置缺失或非法（次数上限或窗口时长不为正）按装配错误直接 panic（fail fast）——
// 限流属纵深防御，与其在运行期静默退化为不限流，不如在启动期暴露配置错误。
func NewRateLimiterFactory(cfg *config.Config, client *redis.Client) *RateLimiterFactory {
	if cfg == nil || client == nil {
		panic("middlewares: rate limiter factory requires config and redis client")
	}
	limiters := make(map[RateLimiterName]*redis.FixedWindowLimiter, len(rateLimiterSpecs))
	local := make(map[RateLimiterName]*localFixedWindowLimiter, len(rateLimiterSpecs))
	for name, read := range rateLimiterSpecs {
		limit, window := read(cfg)
		if limit <= 0 || window <= 0 {
			panic("middlewares: invalid rate limit config for " + string(name))
		}
		limiters[name] = redis.NewFixedWindowLimiter(client, limit, window)
		local[name] = newLocalFixedWindowLimiter(limit, window)
	}
	return &RateLimiterFactory{limiters: limiters, local: local}
}

// Allow 以「场景名 + 维度键」为计数键判定本次请求是否放行。
//
// 键由本函数统一拼成 {场景}:{维度}，调用方只需给出维度内的区分值（如 "ip:..."、"account:..."），
// 因此不同场景的计数空间天然隔离，新增场景不必再自行约定键前缀。
//
// Redis 访问失败时自动降级到进程内限流器并返回 nil 错误：限流属纵深防御，缓存故障不应让所有人
// 失去登录能力；降级期间各实例独立计数，只能抑制单节点暴力尝试。降级告警按场景只记录一次，
// 避免缓存长时间不可用时刷屏。
//
// 参数:
//   - c: Gin 上下文
//   - name: 场景名
//   - dimension: 维度键（同一场景内区分计数主体的字符串）
//
// 返回值:
//   - bool: true 表示未超限可放行
//   - error: 场景未登记时返回错误；Redis 失败已由本地限流器兜底，不再向上返回
func (f *RateLimiterFactory) Allow(c *gin.Context, name RateLimiterName, dimension string) (bool, error) {
	limiter, ok := f.limiters[name]
	if !ok || limiter == nil {
		return false, errors.Newf("middlewares: rate limiter %q is not registered", string(name))
	}
	allowed, err := limiter.Allow(c, string(name)+":"+dimension)
	if err == nil {
		return allowed, nil
	}
	local, ok := f.local[name]
	if !ok || local == nil {
		return false, err
	}
	if _, loaded := f.fallbackLogged.LoadOrStore(name, struct{}{}); !loaded {
		GetLogger(c).Warnf(c, nil, "rate limiter %q unavailable, falling back to in-process limiter, cause: %v", string(name), err)
	}
	return local.Allow(dimension), nil
}
