// Package feedbackloop 提供反馈闭环域（识别反馈与指标窗口快照）的 API 处理器与
// 视图 In/Out 结构体。
//
// 反馈读写 core 库，统一经 internal/domain/feedbackloop 的服务完成枚举校验
// 与状态流转；识别指标明细（otel_metric_points）的查询接口归属系统管理的「指标序列」，
// 见 views/admin/metrics.go。
//
// 租户隔离贯穿全部接口：反馈恒按本租户过滤，只有系统租户可通过可选的
// tenant 参数跨租户总览。
package feedbackloop

import (
	// 标准库
	"net/http"

	// 第三方
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// RegisterRoutes 注册 /api/v1/feedback-loop 反馈闭环接口路由。
// 识别反馈与指标窗口快照同属反馈闭环分类；认证 / RBAC / 租户等公共中间件挂在父组上
// 继承，核心库 / raw 库等静态依赖经 views.Bind 在注册期注入。
func RegisterRoutes(group *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	feedbackLoopGroup := group.Group(
		"/feedback-loop", // 反馈闭环接口路径前缀
		// 统一访问控制链：租户提取 → 租户校验 → 认证（租户范围内）→ RBAC → 授权
		access.Tenant...,
	)

	// ========== 识别反馈：/api/v1/feedback-loop/feedback ==========
	{
		feedbackGroup := feedbackLoopGroup.Group("/feedback")
		// 反馈列表 - 分页返回识别反馈，按创建时间倒序
		feedbackGroup.POST("/list", views.Bind(deps, FeedbackListGet))
		// 反馈列表元信息：搜索型入参（过滤 / 排序 / 字段投影）与逐条输出项
		views.RegisterListApi[*views.FeedbackListGetSearchIn, *FeedbackOut](feedbackGroup, "/list", "识别反馈列表查询 - 分页返回各识别域的复核结论与原因，按创建时间倒序",
			views.WithCapability(views.CapabilityMeta{
				ID:        "feedbackloop.feedback.list",
				Domain:    "feedbackloop",
				Intent:    "查看识别反馈列表",
				Entities:  []string{"identification_feedbacks"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 主体候选 - 按识别域返回已有反馈涉及的相关主体与目标主体去重列表，供列表筛选直接选取
		feedbackGroup.POST("/subjects", views.Bind(deps, FeedbackSubjectsGet))
		// 主体候选元信息：只读查询，不产生写入
		views.RegisterApi(feedbackGroup, "/subjects", "识别反馈主体候选 - 按识别域返回已有反馈的相关主体与目标主体去重列表（含主体模型与描述），供列表筛选直接选取",
			views.WithMethod(http.MethodPost, views.WithBodyInput[FeedbackSubjectsIn](), views.WithBodyOutput[FeedbackSubjectsOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "feedbackloop.feedback.subjects",
				Domain:    "feedbackloop",
				Intent:    "查看识别反馈主体候选",
				Entities:  []string{"identification_feedbacks"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 提交反馈 - 对单条识别结果标记正确 / 误判并附原因
		feedbackGroup.POST("/create", views.Bind(deps, FeedbackCreate))
		// 提交反馈元信息：写入能力，需用户在页面上确认后提交
		views.RegisterApi(feedbackGroup, "/create", "提交识别反馈 - 对单条识别结果标记正确 / 误判并附原因（归属当前请求租户）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[FeedbackCreateIn](), views.WithBodyOutput[FeedbackOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "feedbackloop.feedback.create",
				Domain:    "feedbackloop",
				Intent:    "提交识别结果的人工复核结论（写入）",
				Entities:  []string{"identification_feedbacks"},
				Access:    capability.AccessWrite,
				Invokable: false,
			}),
		)
	}

	// ========== 识别指标目录：/api/v1/feedback-loop/metrics ==========
	{
		metricsGroup := feedbackLoopGroup.Group("/metrics")
		// 指标目录 - 返回注册表条目的口径（分层 / 适用域 / 单位 / 统计方式 / 公式）
		// 与按请求语言本地化的展示名、定义，供指标看板与口径说明直接消费
		metricsGroup.POST("/catalog", views.Bind(deps, MetricCatalogGet))
		// 指标目录元信息：只读查询，不读取业务库
		views.RegisterApi(metricsGroup, "/catalog", "识别指标目录 - 返回注册表条目的分层、适用域、单位、统计方式、公式与本地化展示名 / 定义，可按识别域过滤",
			views.WithMethod(http.MethodPost, views.WithBodyInput[MetricCatalogIn](), views.WithBodyOutput[MetricCatalogOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "feedbackloop.metrics.catalog",
				Domain:    "feedbackloop",
				Intent:    "查看识别指标口径目录",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 指标快照 - 分页返回 L2 / L3 指标快照（含趋势字段与本地化展示名、定义），
		// 普通租户按本租户隔离，系统租户可跨租户总览
		metricsGroup.POST("/rollups/list", views.Bind(deps, MetricRollupListGet))
		// 指标快照元信息：列表搜索入参（过滤 / 排序 / 字段投影）与逐条输出项
		views.RegisterListApi[*views.MetricRollupListGetSearchIn, *MetricRollupOut](metricsGroup, "/rollups/list", "识别指标快照列表 - 分页返回 L2 / L3 指标窗口快照（主值与分位、样本量、状态、趋势字段与本地化展示名 / 定义），可按识别域、分层、指标键与窗口区间过滤",
			views.WithCapability(views.CapabilityMeta{
				ID:        "feedbackloop.metrics.rollups",
				Domain:    "feedbackloop",
				Intent:    "查看识别指标窗口快照与趋势",
				Entities:  []string{"identification_metric_rollups"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}
}

// preloadOperator 预加载列表行的操作人账号：只取 union_id 与昵称列，
// 账号名与凭据等鉴权信息既不参与展示也不进入查询结果。
func preloadOperator(db *database.DB) *database.DB {
	return db.Preload("Operator", func(tx *gorm.DB) *gorm.DB {
		return tx.Select("union_id", "nickle_name")
	})
}

// operatorNickname 返回预加载的操作人昵称；关联缺失（未预加载或用户不存在）时为空串。
func operatorNickname(user *core.User) string {
	if user == nil {
		return ""
	}
	return user.NickleName
}
