// 本文件（configsync.go）提供「配置同步」监控面板的管理端接口：
// 通道列表（各配置域的最新 revision、实例落后量与运行状态）、审计事件分页列表，
// 以及向指定配置域发布一次全量重同步信号。
//
// 数据来源分三处，口径互不复用：
//   - 运行状态：etcd 的 hotsync/status/<instance>/<scope> 键（带租约，进程退出即消失）；
//   - 最新 revision：etcd 事件键 hotsync/<scope>/change 的 ModRevision（写入方与服务端时钟同源，
//     不使用各实例自报时间，避免时钟漂移把落后量算错）；
//   - 审计时间线：core 库的 config_change_events 表（广播成功后写入，保留 30 天）。
package admin

import (
	// 标准库
	"context"
	"encoding/json"
	"sort"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	clientv3 "go.etcd.io/etcd/client/v3"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

const (
	// configSyncRequestTimeout 单次面板请求访问 etcd / 数据库的超时上限。
	configSyncRequestTimeout = 5 * time.Second
	// configSyncEvents24hWindow 汇总中「24h 变更数」的统计窗口。
	configSyncEvents24hWindow = 24 * time.Hour
	// configSyncPanelResyncReason 手动全量重同步事件的 reason，用于审计追溯操作来源。
	configSyncPanelResyncReason = "panel-resync"
)

// configSyncScopes 是面板展示的通道顺序，取值全部来自 hotsync 的 scope 常量，
// 同时作为「手动重同步」的合法 scope 集合（不接受任何字符串字面量）。
var configSyncScopes = []hotsync.Scope{
	hotsync.ScopeDatasource,
	hotsync.ScopeTagRule,
	hotsync.ScopeRBAC,
	hotsync.ScopeAPITree,
	hotsync.ScopeAI,
}

// ConfigSyncChannelSummaryOut 配置同步面板的顶部指标块。
type ConfigSyncChannelSummaryOut struct {
	// ChannelCount 通道数（即配置域数量）
	ChannelCount int `json:"channelCount"`
	// HealthyChannels 健康通道数（全部实例在线、无落后、无降级）
	HealthyChannels int `json:"healthyChannels"`
	// LaggingInstances 落后实例总数（落后量大于 0 的实例求和）
	LaggingInstances int `json:"laggingInstances"`
	// Events24h 最近 24 小时的变更事件数
	Events24h int64 `json:"events24h"`
}

// ConfigSyncInstanceOut 单个实例在单个通道上的运行状态输出项。
// 字段为基本类型，逐字段映射自 hotsync.ChannelStatus，不引用总线内部结构体。
type ConfigSyncInstanceOut struct {
	// Instance 实例标识（主机名-进程号）
	Instance string `json:"instance"`
	// Role 实例所属进程角色（web / worker 等）
	Role string `json:"role"`
	// AppliedRev 实例已消费的最大 revision
	AppliedRev int64 `json:"appliedRev"`
	// LastEventAt 实例最近一次收到事件的时间
	LastEventAt time.Time `json:"lastEventAt"`
	// LastResyncAt 实例最近一次全量收敛成功的时间
	LastResyncAt time.Time `json:"lastResyncAt"`
	// PendingKeys 实例队列中待收敛的键数量
	PendingKeys int `json:"pendingKeys"`
	// Failures 实例累计收敛与广播失败次数
	Failures int64 `json:"failures"`
	// Degraded 实例通道是否处于降级状态
	Degraded bool `json:"degraded"`
	// LastError 实例最近一次失败的错误信息
	LastError string `json:"lastError"`
}

// ConfigSyncChannelOut 单个配置通道的明细输出项。
type ConfigSyncChannelOut struct {
	// Scope 配置域标识（datasource / tagrule / rbac / apitree / ai）
	Scope string `json:"scope"`
	// LatestRevision 通道事件键当前的 ModRevision，无事件时为 0
	LatestRevision int64 `json:"latestRevision"`
	// MaxLag 该通道全部实例中的最大落后量
	MaxLag int64 `json:"maxLag"`
	// DegradedInstances 处于降级状态的实例数
	DegradedInstances int `json:"degradedInstances"`
	// LaggingInstances 落后实例数（落后量大于 0）
	LaggingInstances int `json:"laggingInstances"`
	// LastEventAt 该通道最近一次变更事件的发生时间（取自审计表）
	LastEventAt time.Time `json:"lastEventAt"`
	// LastResyncAt 该通道各实例中最近一次全量收敛成功的时间
	LastResyncAt time.Time `json:"lastResyncAt"`
	// Healthy 通道是否健康（至少一个实例在线、无落后、无降级）
	Healthy bool `json:"healthy"`
	// Instances 订阅该通道的实例状态列表，按实例标识升序
	Instances []ConfigSyncInstanceOut `json:"instances"`
}

// ConfigSyncChannelListOut 通道列表接口的输出：顶部指标 + 每通道明细。
type ConfigSyncChannelListOut struct {
	// Summary 顶部指标块
	Summary ConfigSyncChannelSummaryOut `json:"summary"`
	// Items 各配置通道的明细
	Items []ConfigSyncChannelOut `json:"items"`
}

// ConfigSyncEventOut 单条配置变更审计事件的输出项。
type ConfigSyncEventOut struct {
	// ID 审计记录主键
	ID uint `json:"id"`
	// Scope 变更所属配置域
	Scope string `json:"scope"`
	// Tenant 变更影响的租户，空字符串表示平台级变更
	Tenant string `json:"tenant" gorm:"column:tenant_name"`
	// ChangeKey 精准收敛键，空字符串表示全量信号
	ChangeKey string `json:"changeKey"`
	// Revision 事件写入 etcd 后的 revision
	Revision int64 `json:"revision"`
	// Source 事件来源实例
	Source string `json:"source"`
	// Role 事件来源进程角色
	Role string `json:"role"`
	// Reason 变更原因
	Reason string `json:"reason"`
	// OccurredAt 事件发生时间
	OccurredAt time.Time `json:"occurredAt"`
	// BaseTotalOut 列表查询的总数（窗口计数列，不参与 JSON 序列化）
	utils.BaseTotalOut
}

// ConfigSyncResyncIn 手动全量重同步的请求参数。
type ConfigSyncResyncIn struct {
	// Scope 目标配置域，只能是已注册的配置域之一
	Scope string `json:"scope" binding:"required"`
}

// ConfigSyncResyncOut 手动全量重同步的输出（无业务字段，仅表达已受理）。
type ConfigSyncResyncOut struct {
}

// configSyncInstanceState 状态心跳键的解析结果：实例标识与其上报的通道状态。
type configSyncInstanceState struct {
	// instance 实例标识（取自状态键路径）
	instance string
	// status 状态键负载反序列化后的通道状态
	status hotsync.ChannelStatus
}

// ConfigSyncChannelList 处理配置同步通道列表请求。
//
// 请求方式：POST（无请求体）
//
// 处理流程：
//  1. 读取 hotsync/status/ 前缀下全部实例状态键，按实例聚合到对应 scope
//  2. 读取 hotsync/ 前缀下以 /change 结尾的事件键，取其 ModRevision 作为该 scope 的最新 revision
//  3. 从审计表取每个 scope 最近一条事件时间与最近 24h 事件总数
//  4. 按 configSyncScopes 的固定顺序逐通道计算落后量、异常实例数与健康状态
//
// 无任何实例上报状态时仍返回该 scope 的空实例列表与 healthy=false，面板据此提示「无订阅者」。
//
// 错误处理：
//   - etcd 读取失败 → 500 意外错误
//   - 审计表查询失败 → 500 意外错误
func ConfigSyncChannelList(c *gin.Context, deps views.Deps) {
	ctx, cancel := context.WithTimeout(c, configSyncRequestTimeout)
	defer cancel()
	states, err := readConfigSyncStatuses(ctx, deps.Etcd)
	if err != nil {
		response.CreateAccidentError(errors.WithStack(err)).AbortWithGinH(c)
		return
	}
	revisions, err := readConfigSyncRevisions(ctx, deps.Etcd)
	if err != nil {
		response.CreateAccidentError(errors.WithStack(err)).AbortWithGinH(c)
		return
	}
	lastEvents, events24h, err := readConfigSyncAuditSummary(deps.Core.Database(c))
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	items := make([]ConfigSyncChannelOut, 0, len(configSyncScopes))
	summary := ConfigSyncChannelSummaryOut{Events24h: events24h}
	for _, scope := range configSyncScopes {
		item := buildConfigSyncChannelOut(scope, revisions[scope], lastEvents[string(scope)], states)
		summary.ChannelCount++
		if item.Healthy {
			summary.HealthyChannels++
		}
		summary.LaggingInstances += item.LaggingInstances
		items = append(items, item)
	}
	response.SimpleOK.AbortWithGinW(c, ConfigSyncChannelListOut{Summary: summary, Items: items})
}

// ConfigSyncEventListGet 处理配置变更审计事件列表请求。
//
// 请求方式：POST
// 请求体：views.ConfigSyncEventListGetSearchIn（标准搜索入参：分页、关键词、排序、过滤与字段投影）
//
// 处理流程：经标准搜索组件构建带窗口计数的查询，按 occurred_at 倒序取指定页，
// 再按请求字段投影输出；未指定 fields 时返回全部白名单字段。
//
// 错误处理：
//   - 默认值设置失败 → 500 意外错误
//   - 请求体绑定失败或过滤字段非法 → 400 请求体错误
//   - 查询失败 → 500 意外错误
func ConfigSyncEventListGet(c *gin.Context, deps views.Deps) {
	var in views.ConfigSyncEventListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	var items []*ConfigSyncEventOut
	query, err := utils.BuildSearchCountQuery(deps.Core.Database(c).Model(&core.ConfigChangeEvent{}), &in)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **ConfigSyncEventOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// ConfigSyncResync 处理手动全量重同步请求：向目标配置域发布一次空 key 的信号，
// 由全部订阅进程（含本进程）各自读库全量收敛。
//
// 请求方式：POST
// 请求体：ConfigSyncResyncIn（scope 必填且必须属于已注册配置域）
//
// 错误处理：
//   - 请求体绑定失败 → 400 请求体错误
//   - scope 非法 → 400 请求体错误
//   - 总线未注入（面板离线装配）或广播失败 → 500 意外错误
func ConfigSyncResync(c *gin.Context, deps views.Deps) {
	var in ConfigSyncResyncIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	scope, ok := resolveConfigSyncScope(in.Scope)
	if !ok {
		response.CreateBadBodyError(errors.Newf("configsync: unknown scope %q", in.Scope)).AbortWithGinH(c)
		return
	}
	if deps.HotSync == nil {
		response.CreateAccidentError(errors.New("configsync: hot sync bus is unavailable")).AbortWithGinH(c)
		return
	}
	// 平台级变更（面板手动全量重同步），租户留空
	if err := deps.HotSync.Broadcast(c, scope, "", "", configSyncPanelResyncReason); err != nil {
		response.CreateAccidentError(errors.WithStack(err)).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, ConfigSyncResyncOut{})
}

// resolveConfigSyncScope 把请求中的 scope 字符串解析为已注册的配置域；
// 合法性判定只来自 configSyncScopes（即 hotsync 的 scope 常量），不接受任意字符串。
func resolveConfigSyncScope(value string) (hotsync.Scope, bool) {
	for _, scope := range configSyncScopes {
		if string(scope) == value {
			return scope, true
		}
	}
	return "", false
}

// parseConfigSyncTime 已由标准搜索组件的 filterBy 时间过滤取代，不再解析独立时间参数。

// readConfigSyncStatuses 读取状态心跳前缀下的全部实例状态，按实例聚合为切片。
// 键布局与解析统一由 hotsync 提供；客户端缺失（离线装配）时返回空列表，
// 单个状态键负载非法时跳过该键，不影响其他实例。
func readConfigSyncStatuses(ctx context.Context, client *etcd.EtcdClient) ([]configSyncInstanceState, error) {
	if client == nil {
		return nil, nil
	}
	prefix := hotsync.StatusPrefix
	resp, err := client.Get(ctx, prefix, clientv3.WithPrefix())
	if err != nil {
		return nil, errors.WithStack(err)
	}
	states := make([]configSyncInstanceState, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		instance, _, ok := hotsync.ParseStatusKey(string(kv.Key))
		if !ok {
			continue
		}
		var status hotsync.ChannelStatus
		if err := json.Unmarshal(kv.Value, &status); err != nil || status.Scope == "" {
			continue
		}
		states = append(states, configSyncInstanceState{instance: instance, status: status})
	}
	return states, nil
}

// readConfigSyncRevisions 读取事件键前缀下以 /change 结尾的键，
// 返回各 scope 的 ModRevision（即该通道当前最新 revision）。
// 键布局与解析统一由 hotsync 提供；客户端缺失（离线装配）或键尚不存在时返回空映射。
func readConfigSyncRevisions(ctx context.Context, client *etcd.EtcdClient) (map[hotsync.Scope]int64, error) {
	if client == nil {
		return map[hotsync.Scope]int64{}, nil
	}
	prefix := hotsync.HotsyncPrefix
	resp, err := client.Get(ctx, prefix, clientv3.WithPrefix())
	if err != nil {
		return nil, errors.WithStack(err)
	}
	revisions := make(map[hotsync.Scope]int64, len(configSyncScopes))
	for _, kv := range resp.Kvs {
		scope, ok := hotsync.ParseChangeKey(string(kv.Key))
		if !ok {
			continue
		}
		revisions[scope] = kv.ModRevision
	}
	return revisions, nil
}

// readConfigSyncAuditSummary 从审计表取每个 scope 最近一条事件时间与最近 24h 事件总数。
func readConfigSyncAuditSummary(db *database.DB) (map[string]time.Time, int64, error) {
	type scopeEventRow struct {
		// Scope 配置域
		Scope string
		// LastEventAt 该配置域最近一条事件的发生时间
		LastEventAt time.Time
	}
	rows := make([]scopeEventRow, 0, len(configSyncScopes))
	if err := db.Model(&core.ConfigChangeEvent{}).
		Select("scope AS scope, MAX(occurred_at) AS last_event_at").
		Group("scope").
		Scan(&rows).Error; err != nil {
		return nil, 0, errors.WithStack(err)
	}
	lastEvents := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		lastEvents[row.Scope] = row.LastEventAt
	}
	var events24h int64
	if err := db.Model(&core.ConfigChangeEvent{}).
		Where("occurred_at >= ?", time.Now().Add(-configSyncEvents24hWindow)).
		Count(&events24h).Error; err != nil {
		return nil, 0, errors.WithStack(err)
	}
	return lastEvents, events24h, nil
}

// buildConfigSyncChannelOut 汇总单个配置通道的明细：逐实例计算落后量并聚合最大落后、
// 异常实例数与最近兜底时间；无实例上报时返回空实例列表且 healthy=false。
func buildConfigSyncChannelOut(
	scope hotsync.Scope,
	latestRevision int64,
	lastEventAt time.Time,
	states []configSyncInstanceState,
) ConfigSyncChannelOut {
	out := ConfigSyncChannelOut{
		Scope:          string(scope),
		LatestRevision: latestRevision,
		LastEventAt:    lastEventAt,
		Instances:      make([]ConfigSyncInstanceOut, 0, len(states)),
	}
	for _, state := range states {
		if state.status.Scope != scope {
			continue
		}
		lag := latestRevision - state.status.AppliedRev
		if lag < 0 {
			lag = 0
		}
		out.Instances = append(out.Instances, ConfigSyncInstanceOut{
			Instance:     state.instance,
			Role:         state.status.Role,
			AppliedRev:   state.status.AppliedRev,
			LastEventAt:  state.status.LastEventAt,
			LastResyncAt: state.status.LastResyncAt,
			PendingKeys:  state.status.PendingKeys,
			Failures:     state.status.Failures,
			Degraded:     state.status.Degraded,
			LastError:    state.status.LastError,
		})
		if lag > out.MaxLag {
			out.MaxLag = lag
		}
		if lag > 0 {
			out.LaggingInstances++
		}
		if state.status.Degraded {
			out.DegradedInstances++
		}
		if state.status.LastResyncAt.After(out.LastResyncAt) {
			out.LastResyncAt = state.status.LastResyncAt
		}
	}
	sort.Slice(out.Instances, func(i, j int) bool {
		return out.Instances[i].Instance < out.Instances[j].Instance
	})
	out.Healthy = len(out.Instances) > 0 && out.LaggingInstances == 0 && out.DegradedInstances == 0
	return out
}
