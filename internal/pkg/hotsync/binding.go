package hotsync

import (
	// 标准库
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// defaultResyncEvery 通道周期兜底的默认间隔。
	defaultResyncEvery = 5 * time.Minute
	// defaultCoalesceWindow 通道合并窗口的默认时长。
	defaultCoalesceWindow = 100 * time.Millisecond
)

// Binding 一个配置域的订阅绑定：声明该 scope 的收敛器与兜底策略。
// 通过 NewBinding 构造；零值 Binding 非法（scope 为空、Reconciler 为空），由 Bind 拒绝。
type Binding struct {
	// scope 绑定的配置域
	scope Scope
	// reconciler 本地收敛器，实现必须幂等
	reconciler Reconciler
	// resyncEvery 周期兜底间隔，仅 resyncDisabled 为 false 时生效
	resyncEvery time.Duration
	// resyncDisabled 是否显式关闭周期兜底
	resyncDisabled bool
	// coalesce 合并窗口，0 表示不合并
	coalesce time.Duration
}

// BindingOption 定义 Binding 的可选参数。
type BindingOption func(*Binding)

// NewBinding 构造订阅绑定，默认周期兜底 5 分钟、合并窗口 100 毫秒。
func NewBinding(scope Scope, r Reconciler, opts ...BindingOption) Binding {
	binding := Binding{
		scope:       scope,
		reconciler:  r,
		resyncEvery: defaultResyncEvery,
		coalesce:    defaultCoalesceWindow,
	}
	for _, opt := range opts {
		opt(&binding)
	}
	return binding
}

// WithResyncEvery 覆盖周期兜底间隔；间隔必须为正。
// 非正值属于装配期编程错误，在构造选项时直接 panic，避免非法值进入 Binding 后才在 Bind 暴露。
func WithResyncEvery(d time.Duration) BindingOption {
	if d <= 0 {
		panic(errors.Newf("hotsync: WithResyncEvery requires a positive interval, got %s", d))
	}
	return func(b *Binding) {
		b.resyncEvery = d
		b.resyncDisabled = false
	}
}

// WithoutResync 显式关闭周期兜底，适用于外部已提供其他兜底机制的通道。
func WithoutResync() BindingOption {
	return func(b *Binding) {
		b.resyncEvery = 0
		b.resyncDisabled = true
	}
}

// WithCoalesceWindow 覆盖合并窗口；0 表示事件不合并。
// 负值属于装配期编程错误，在构造选项时直接 panic。
func WithCoalesceWindow(d time.Duration) BindingOption {
	if d < 0 {
		panic(errors.Newf("hotsync: WithCoalesceWindow requires a non-negative window, got %s", d))
	}
	return func(b *Binding) {
		b.coalesce = d
	}
}

// validate 校验绑定合法性：scope 已注册、Reconciler 非空。
// 周期兜底与合并窗口的取值合法性由对应 BindingOption 在构造时保证。
func (b Binding) validate() error {
	if b.scope == "" {
		return errors.New("hotsync: binding scope must not be empty")
	}
	if !b.scope.registered() {
		return errors.Newf("hotsync: binding scope %q is not registered", b.scope)
	}
	if b.reconciler == nil {
		return errors.Newf("hotsync: binding of scope %s has nil reconciler", b.scope)
	}
	return nil
}

// resyncInterval 返回实际生效的周期兜底间隔，显式关闭时为 0。
func (b Binding) resyncInterval() time.Duration {
	if b.resyncDisabled {
		return 0
	}
	return b.resyncEvery
}
