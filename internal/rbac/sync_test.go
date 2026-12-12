package rbac

import (
	// 标准库
	"context"
	"strings"
	"testing"

	// 第三方
	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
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

// testPolicy 返回一条测试用 p 行（v0..v3 依次为组键、目标、动作、租户）。
func testPolicy() []string {
	return []string{base.PolicyLabel, "group:*/tenant-admin", "user", "read", base.WideMatchLabel}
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

// TestNew 验证同步器构造：只持有策略引擎与日志记录器，不再有任何监听依赖。
func TestNew(t *testing.T) {
	Convey("Test rbac.New", t, func() {
		logger := newTestLogger(t)
		enforcer := newTestEnforcer(&fakeAdapter{})

		sync := New(enforcer, logger)
		So(sync.enforcer, ShouldEqual, enforcer)
		So(sync.logger, ShouldEqual, logger)
		So(sync.Name(), ShouldEqual, "rbac")
	})
}

// TestSyncReload 验证 Reload 能把共享存储中新增的策略行加载进内存模型。
func TestSyncReload(t *testing.T) {
	Convey("Test Sync Reload", t, func() {
		logger := newTestLogger(t)
		adapter := &fakeAdapter{}
		enforcer := newTestEnforcer(adapter)
		sync := New(enforcer, logger)

		rule := testPolicy()
		ok, err := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4])
		So(err, ShouldBeNil)
		So(ok, ShouldBeFalse)

		adapter.rules = append(adapter.rules, rule)
		So(sync.Reload(context.Background(), "test"), ShouldBeNil)

		ok, err = enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4])
		So(err, ShouldBeNil)
		So(ok, ShouldBeTrue)
	})
}

// TestSyncReconcile 验证收敛语义：无论 key 为空（全量信号）还是携带精准键，
// 都按「全量重载策略」处理，且重复收敛幂等。
func TestSyncReconcile(t *testing.T) {
	Convey("Test Sync Reconcile", t, func() {
		logger := newTestLogger(t)
		adapter := &fakeAdapter{}
		enforcer := newTestEnforcer(adapter)
		sync := New(enforcer, logger)

		rule := testPolicy()
		adapter.rules = append(adapter.rules, rule)

		Convey("全量信号加载新增策略行", func() {
			So(sync.Reconcile(context.Background(), ""), ShouldBeNil)
			ok, err := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4])
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("精准键同样按全量重载处理且幂等", func() {
			So(sync.Reconcile(context.Background(), "any-key"), ShouldBeNil)
			So(sync.Reconcile(context.Background(), "any-key"), ShouldBeNil)
			ok, err := enforcer.HasPolicy(rule[1], rule[2], rule[3], rule[4])
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})
	})
}
