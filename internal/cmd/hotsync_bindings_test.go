package cmd

import (
	// 标准库
	"sort"
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/domain/datasource"
	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// bindingScopes 用总线收集绑定集合声明的 scope 名称（升序），作为订阅矩阵的守卫断言。
// 顺带由 Bind 的启动期校验保证「每个绑定都携带非空 Reconciler」：任一为 nil 时 Bind 返回错误。
//
// 参数:
//   - t: 测试上下文
//   - bindings: 待校验的绑定集合
//
// 返回值:
//   - []string: 已绑定 scope 的名称列表（升序）
func bindingScopes(t *testing.T, bindings []hotsync.Binding) []string {
	t.Helper()
	bus := hotsync.New(nil, nil, "test-instance", "test")
	if err := bus.Bind(bindings...); err != nil {
		t.Fatalf("bind hot sync scopes failed: %v", err)
	}
	scopes := make([]string, 0, len(bindings))
	for _, status := range bus.Snapshot() {
		scopes = append(scopes, string(status.Scope))
	}
	sort.Strings(scopes)
	return scopes
}

// newBindingTestLogger 创建绑定测试用日志记录器（快照刷新器构造需要非空 logger）。
func newBindingTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.NewDebugLogger()
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	return logger
}

// TestWebHotSyncBindings 守卫 web 进程的订阅矩阵：策略 / AI / 标签规则 / 数据源四域，
// 且每个绑定都携带非空收敛器（由总线 Bind 校验）。
// 绑定函数的形参是各域的具体类型（而非 hotsync.Reconciler 接口），故以最小可用实例构造：
// 本测试只校验声明本身，不启动总线、不触发任何收敛动作。
func TestWebHotSyncBindings(t *testing.T) {
	Convey("Test web hot sync bindings", t, func() {
		bindings := webHotSyncBindings(
			&datasource.Reconciler{},
			&tagengine.Engine{},
			&rbac.Sync{},
			&ai.Runtime{},
		)
		So(bindings, ShouldHaveLength, 4)
		So(bindingScopes(t, bindings), ShouldResemble, []string{"ai", "datasource", "rbac", "tagrule"})
	})
}

// TestWorkerHotSyncBindings 守卫 worker 进程的订阅矩阵：标签规则 / 数据源 / API 树快照 / AI
// 四域，且每个绑定都携带非空收敛器（由总线 Bind 校验）。
func TestWorkerHotSyncBindings(t *testing.T) {
	Convey("Test worker hot sync bindings", t, func() {
		logger := newBindingTestLogger(t)
		apiSnapshotRefresher := recognizer.NewSnapshotRefresher(
			nil,
			logger,
			&recognizer.Config{RefreshInterval: time.Minute},
			nil,
			nil,
		)
		bindings := workerHotSyncBindings(
			&datasource.Reconciler{},
			&tagengine.Engine{},
			apiSnapshotRefresher,
			&ai.Runtime{},
		)
		So(bindings, ShouldHaveLength, 4)
		So(bindingScopes(t, bindings), ShouldResemble, []string{"ai", "apitree", "datasource", "tagrule"})
	})
}
