// Package hotsync 提供统一的配置变更总线：以「事件是变更信号、权威数据在 DB」为固定语义，
// 统一承载各配置域的变更广播与本地收敛。
//
// 总线由三部分构成：
//   - 写路径：Publish / Broadcast 向 scope 对应的事件键写入 Envelope，负载只含 scope、租户、
//     精准 key、revision、时间、来源与原因，不含任何配置内容；订阅端收到事件后各自读库收敛，
//     因此事件本身丢失可由周期兜底覆盖，不存在「事件即数据」的一致性隐患。
//   - 通道：每个 scope 一条串行队列，按 (scope,key) 在合并窗口内去重合并；收敛失败按指数退避重试，
//     重试耗尽降级为一次全量收敛并标记 degraded；watch 会话中断后从已处理的最大 revision 续传，
//     遇到 revision 压缩（ErrCompacted）时回退为全量收敛后继续监听。
//   - 状态上报：每个进程按 scope 向带租约的状态键写入运行状态，供管理端面板聚合订阅关系与落后量。
//
// etcd 键布局（均带项目全局前缀）：事件键为 hotsync/<scope>/change，
// 状态键为 hotsync/status/<instance>/<scope>。
package hotsync

import (
	// 标准库
	"context"
	"encoding/json"
	"strings"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
)

// Scope 配置变更域标识，同时是事件键与状态键的路径段。
type Scope string

const (
	// ScopeDatasource 第三方数据源配置域，收敛语义为按 tenant/name 精准同步本地 vtable 池。
	ScopeDatasource Scope = "datasource"
	// ScopeTagRule 标签规则配置域，收敛语义为失效 tenant/model 分组的编译缓存。
	ScopeTagRule Scope = "tagrule"
	// ScopeRBAC 策略配置域，收敛语义为全量重载策略并刷新租户缓存。
	ScopeRBAC Scope = "rbac"
	// ScopeAPITree API 树快照配置域，收敛语义为按 batch 刷新快照。
	ScopeAPITree Scope = "apitree"
	// ScopeAI AI 运行时配置域，收敛语义为重读数据库整体重建运行时快照。
	ScopeAI Scope = "ai"
)

const (
	// statusSegment 状态心跳键的路径段。
	statusSegment = "status/"
	// changeSuffix 事件键的路径后缀。
	changeSuffix = "/change"
)

var (
	// HotsyncPrefix 是总线键的统一前缀（含项目全局前缀）。
	HotsyncPrefix = etcd.WithPrefix("hotsync/")
	// StatusPrefix 是状态心跳键的公共前缀，键形如 <前缀>/status/<instance>/<scope>。
	StatusPrefix = HotsyncPrefix + statusSegment
)

// scopeValues 是 hotSyncScope 枚举类的取值空间，同时作为 scope 合法性的判定来源。
var scopeValues = []Scope{ScopeDatasource, ScopeTagRule, ScopeRBAC, ScopeAPITree, ScopeAI}

// registered 报告 scope 是否属于已注册的取值空间。
func (s Scope) registered() bool {
	for _, value := range scopeValues {
		if s == value {
			return true
		}
	}
	return false
}

// Reconciler 配置域的本地收敛器，每个 scope 在进程内绑定一个实现。
type Reconciler interface {
	// Name 返回收敛器名称，用于日志与错误上下文标识。
	Name() string
	// Reconcile 收敛指定键的本地状态；key 为空表示全量，实现必须幂等。
	Reconcile(ctx context.Context, key string) error
}

// Envelope 事件负载：只承载变更信号，不含任何配置内容。
type Envelope struct {
	// Scope 事件所属配置域
	Scope Scope `json:"scope"`
	// Tenant 受影响租户：空字符串表示平台级变更，租户级变更填受影响租户。
	// 该字段只作审计与面板过滤的元数据，不参与事件键布局，也不影响 Key 的语义（空=全量）。
	Tenant string `json:"tenant,omitempty"`
	// Key 精准收敛键，为空表示全量信号
	Key string `json:"key,omitempty"`
	// Rev 事件 revision：订阅端以事件键的 ModRevision 为准，写入时该值尚未确定，故负载内可能为 0
	Rev int64 `json:"rev"`
	// At 事件产生时间
	At time.Time `json:"at"`
	// Source 事件来源实例标识
	Source string `json:"source"`
	// Reason 变更原因，用于审计与排障
	Reason string `json:"reason,omitempty"`
}

// encode 序列化事件负载。
func (e Envelope) encode() ([]byte, error) {
	payload, err := json.Marshal(e)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return payload, nil
}

// decodeEnvelope 反序列化事件负载，空负载与非法 JSON 均返回错误。
func decodeEnvelope(payload []byte) (Envelope, error) {
	var envelope Envelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return Envelope{}, errors.WithStack(err)
	}
	return envelope, nil
}

// AuditSink 变更审计落库接口，由业务侧实现以解耦总线与数据库依赖。
type AuditSink interface {
	// Record 记录一次成功广播；实现内部吞掉自身错误或返回错误由 Bus 记日志。
	Record(ctx context.Context, e Envelope, role string) error
}

// ChannelStatus 单通道运行状态快照，同时也是状态心跳写入 etcd 的负载结构。
type ChannelStatus struct {
	// Scope 通道对应的配置域
	Scope Scope `json:"scope"`
	// Role 上报进程的角色
	Role string `json:"role"`
	// Subscribers 进程内订阅该 scope 的收敛器数量（未启动时为 0）
	Subscribers int `json:"subscribers"`
	// AppliedRev 已从 watch 消费的最大 revision，即续传起点
	AppliedRev int64 `json:"appliedRev"`
	// LastEventAt 最近一次收到事件的时间
	LastEventAt time.Time `json:"lastEventAt"`
	// LastResyncAt 最近一次全量收敛成功的时间
	LastResyncAt time.Time `json:"lastResyncAt"`
	// PendingKeys 串行队列中待收敛的键数量
	PendingKeys int `json:"pendingKeys"`
	// Failures 累计收敛与广播失败次数
	Failures int64 `json:"failures"`
	// ConsecutiveErr 连续收敛失败次数
	ConsecutiveErr int `json:"consecutiveErr"`
	// Degraded 通道是否处于降级状态（最近一次收敛失败）
	Degraded bool `json:"degraded"`
	// LastError 最近一次失败的错误信息
	LastError string `json:"lastError,omitempty"`
}

// encode 序列化通道状态，作为状态心跳键的负载。
func (s ChannelStatus) encode() ([]byte, error) {
	payload, err := json.Marshal(s)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return payload, nil
}

// ChangeKey 返回 scope 的事件键，形如 <全局前缀>/hotsync/<scope>/change。
func ChangeKey(scope Scope) string {
	return HotsyncPrefix + string(scope) + changeSuffix
}

// StatusKey 返回实例在 scope 上的状态心跳键，形如 <全局前缀>/hotsync/status/<instance>/<scope>。
func StatusKey(instance string, scope Scope) string {
	return StatusPrefix + instance + "/" + string(scope)
}

// ParseChangeKey 从事件键解析配置域；key 不属于事件键布局时 ok 为 false。
// 只做路径结构解析，不校验 scope 是否已注册（登记校验由 Scope.registered 负责）。
func ParseChangeKey(key string) (Scope, bool) {
	path, ok := strings.CutPrefix(key, HotsyncPrefix)
	if !ok {
		return "", false
	}
	scope, ok := strings.CutSuffix(path, changeSuffix)
	if !ok || scope == "" {
		return "", false
	}
	return Scope(scope), true
}

// ParseStatusKey 从状态心跳键解析实例标识与配置域；key 不属于状态键布局时 ok 为 false。
// 只做路径结构解析，不校验 scope 是否已注册（登记校验由 Scope.registered 负责）。
func ParseStatusKey(key string) (string, Scope, bool) {
	path, ok := strings.CutPrefix(key, StatusPrefix)
	if !ok {
		return "", "", false
	}
	instance, scope, ok := strings.Cut(path, "/")
	if !ok || instance == "" || scope == "" {
		return "", "", false
	}
	return instance, Scope(scope), true
}

// init 注册枚举类 hotSyncScope（取值空间固定，条目在注册时快照），供前端经统一枚举接口展示。
func init() {
	enum.Register(enum.Type{Name: "hotSyncScope", Entries: enum.EntriesOf(scopeValues)})
}
