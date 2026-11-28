package rbac

import (
	// 标准库
	"context"
	"strings"
	"testing"
	"time"

	// 第三方
	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// fakeAdapter 是测试专用的 Casbin 适配器：
// 策略行保存在内存切片中，LoadPolicy 按当前切片重建模型，
// 使测试可在「重载前修改数据」后验证 Sync 的全量重载语义。
type fakeAdapter struct {
	// rules 模拟共享存储中的策略行，每行为 ptype + 各字段
	rules [][]string
}

// LoadPolicy 按当前内存数据重建策略模型，模拟从共享存储全量读取。
//
// 参数:
//   - mdl: Casbin 模型
//
// 返回值:
//   - error: 始终为 nil
func (a *fakeAdapter) LoadPolicy(mdl model.Model) error {
	for _, rule := range a.rules {
		persist.LoadPolicyLine(strings.Join(rule, ", "), mdl)
	}
	return nil
}

// SavePolicy 测试替身：不做持久化。
//
// 参数:
//   - mdl: Casbin 模型
//
// 返回值:
//   - error: 始终为 nil
func (a *fakeAdapter) SavePolicy(model.Model) error { return nil }

// AddPolicy 测试替身：不做持久化。
//
// 参数:
//   - sec: 策略段
//   - ptype: 策略类型
//   - rule: 策略行
//
// 返回值:
//   - error: 始终为 nil
func (a *fakeAdapter) AddPolicy(string, string, []string) error { return nil }

// RemovePolicy 测试替身：不做持久化。
//
// 参数:
//   - sec: 策略段
//   - ptype: 策略类型
//   - rule: 策略行
//
// 返回值:
//   - error: 始终为 nil
func (a *fakeAdapter) RemovePolicy(string, string, []string) error { return nil }

// RemoveFilteredPolicy 测试替身：不做持久化。
//
// 参数:
//   - sec: 策略段
//   - ptype: 策略类型
//   - fieldIndex: 过滤起始字段下标
//   - fieldValues: 过滤值
//
// 返回值:
//   - error: 始终为 nil
func (a *fakeAdapter) RemoveFilteredPolicy(string, string, int, ...string) error { return nil }

// newTestEnforcer 基于内存适配器创建 Casbin enforcer（使用 base.RbacModel）。
//
// 参数:
//   - adapter: 内存适配器
//
// 返回值:
//   - *casbin.SyncedEnforcer: 初始化完成的 enforcer
func newTestEnforcer(adapter *fakeAdapter) *casbin.SyncedEnforcer {
	mdl, err := model.NewModelFromString(base.RbacModel)
	if err != nil {
		panic("failed to create rbac model: " + err.Error())
	}
	enforcer, err := casbin.NewSyncedEnforcer(mdl, adapter)
	if err != nil {
		panic("failed to create rbac enforcer: " + err.Error())
	}
	return enforcer
}

// testPolicy 返回一条测试用 p 行（v0..v4 依次为组键、目标、动作、命名空间、效果）。
func testPolicy() []string {
	return []string{base.PolicyLabel, "group:*/tenant-admin", "user", "read", base.WideMatchLabel, base.EffectAllow}
}

// newTestLogger 创建测试用日志记录器。
func newTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.NewDebugLogger()
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	return logger
}

// TestNew 验证同步器构造：未绑定 etcd 客户端时不构造监听器并保留兜底间隔。
func TestNew(t *testing.T) {
	Convey("Test rbac.New", t, func() {
		logger := newTestLogger(t)
		enforcer := newTestEnforcer(&fakeAdapter{})

		Convey("client 为 nil 时无监听器且使用默认兜底间隔", func() {
			sync := New(enforcer, nil, logger)
			So(sync.watcher, ShouldBeNil)
			So(sync.fallbackPeriod, ShouldEqual, fallbackReloadInterval)
			So(sync.enforcer, ShouldEqual, enforcer)
		})

		Convey("client 非 nil 时构造监听器", func() {
			sync := New(enforcer, &etcd.EtcdClient{}, logger)
			So(sync.watcher, ShouldNotBeNil)
		})
	})
}

// TestSyncReload 验证 Reload 能把共享存储中新增的策略行加载进内存模型。
func TestSyncReload(t *testing.T) {
	Convey("Test Sync Reload", t, func() {
		logger := newTestLogger(t)
		adapter := &fakeAdapter{}
		enforcer := newTestEnforcer(adapter)
		sync := New(enforcer, nil, logger)

		rule := testPolicy()
		ok, err := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4], rule[5])
		So(err, ShouldBeNil)
		So(ok, ShouldBeFalse)

		adapter.rules = append(adapter.rules, rule)
		So(sync.Reload(context.Background(), "test"), ShouldBeNil)

		ok, err = enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4], rule[5])
		So(err, ShouldBeNil)
		So(ok, ShouldBeTrue)
	})
}

// TestChangeHandlerReload 验证事件处理器在负载可解析与不可解析时都执行全量重载。
func TestChangeHandlerReload(t *testing.T) {
	Convey("Test changeHandler HandleChange", t, func() {
		logger := newTestLogger(t)
		adapter := &fakeAdapter{}
		enforcer := newTestEnforcer(adapter)
		sync := New(enforcer, nil, logger)
		handler := &changeHandler{sync: sync}

		rule := testPolicy()
		adapter.rules = append(adapter.rules, rule)

		Convey("合法负载按事件原因重载", func() {
			err := handler.HandleChange(context.Background(), []byte(`{"reason":"role-permission"}`))
			So(err, ShouldBeNil)
			ok, hasErr := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4], rule[5])
			So(hasErr, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("非法负载回退全量重载且不报错", func() {
			err := handler.HandleChange(context.Background(), []byte("not-json"))
			So(err, ShouldBeNil)
			ok, hasErr := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4], rule[5])
			So(hasErr, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})
	})
}

// TestSyncFallbackLoop 验证未绑定 etcd 时 Start 启动的后台协程按兜底间隔周期重载，
// 且 Shutdown 能取消并等待其退出。
func TestSyncFallbackLoop(t *testing.T) {
	Convey("Test Sync fallback loop", t, func() {
		logger := newTestLogger(t)
		adapter := &fakeAdapter{}
		enforcer := newTestEnforcer(adapter)
		sync := New(enforcer, nil, logger)
		sync.fallbackPeriod = time.Millisecond

		rule := testPolicy()
		adapter.rules = append(adapter.rules, rule)

		So(sync.Start(context.Background()), ShouldBeNil)
		defer func() {
			_ = sync.Shutdown(context.Background())
		}()

		deadline := time.After(10 * time.Second)
		loaded := false
		for !loaded {
			select {
			case <-deadline:
				t.Fatal("fallback reload did not load policy in time")
			case <-time.After(5 * time.Millisecond):
			}
			ok, err := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4], rule[5])
			if err != nil {
				t.Fatalf("HasPolicy failed: %v", err)
			}
			loaded = ok
		}

		So(sync.Shutdown(context.Background()), ShouldBeNil)
	})
}

// TestSyncStartShutdown 验证 Start 幂等、未启动时 Shutdown 直接返回。
func TestSyncStartShutdown(t *testing.T) {
	Convey("Test Sync Start and Shutdown", t, func() {
		logger := newTestLogger(t)

		Convey("未启动时 Shutdown 直接返回 nil", func() {
			sync := New(newTestEnforcer(&fakeAdapter{}), nil, logger)
			So(sync.Shutdown(context.Background()), ShouldBeNil)
		})

		Convey("重复 Start 无副作用，Shutdown 可正常退出", func() {
			sync := New(newTestEnforcer(&fakeAdapter{}), nil, logger)
			sync.fallbackPeriod = time.Hour
			So(sync.Start(context.Background()), ShouldBeNil)
			So(sync.Start(context.Background()), ShouldBeNil)
			So(sync.Shutdown(context.Background()), ShouldBeNil)
		})
	})
}

// TestBroadcastWithoutClient 验证未绑定 etcd 客户端时广播快速失败并返回可识别错误。
func TestBroadcastWithoutClient(t *testing.T) {
	Convey("Test Sync Broadcast without etcd client", t, func() {
		logger := newTestLogger(t)
		sync := New(newTestEnforcer(&fakeAdapter{}), nil, logger)
		err := sync.Broadcast(context.Background(), "test")
		So(err, ShouldNotBeNil)
		So(err, ShouldEqual, etcd.ErrChangeUnavailable)
	})
}
