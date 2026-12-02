package tagengine

import (
	"context"
	"encoding/json"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
)

// notifyModel 变更通知测试用的本地结构体。
type notifyModel struct {
	Tenant string `json:"tenant"`
	Method string `json:"method"`
}

// setupNotifyEngine 创建共享已迁移的 PostgreSQL 测试库与标签识别引擎（testdb.Core）。
func setupNotifyEngine(t *testing.T) (*Engine, *database.DB) {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatal(err)
	}
	db := testdb.Core(t)
	// tag_rules.tenant_name 现为 tenants(name) 外键；租户隔离用例使用 tenant-b。
	if err := db.Exec(
		`INSERT INTO tenants (name, description, created_by) VALUES ('tenant-b', '', '00000000-0000-0000-0000-000000000000') ON CONFLICT (name) DO NOTHING`,
	).Error; err != nil {
		t.Fatalf("seed tenant-b tenant: %v", err)
	}
	return NewEngine(db, logger, nil), db
}

// TestRuleChangeKey 测试规则变更广播键的全局前缀。
func TestRuleChangeKey(t *testing.T) {
	Convey("Test RuleChangeKey", t, func() {
		Convey("规则变更键应落在全局前缀下", func() {
			So(ruleChangeKey, ShouldEqual, "zki/tagengine/rule-change")
		})
	})
}

// TestEngineBroadcastChange 测试引擎广播规则变更的行为。
func TestEngineBroadcastChange(t *testing.T) {
	Convey("Test Engine BroadcastChange", t, func() {
		Convey("未绑定 etcd 客户端时广播快速失败", func() {
			engine, _ := setupNotifyEngine(t)
			err := engine.BroadcastChange(context.Background(), "default", "t")
			So(err, ShouldNotBeNil)
			So(err, ShouldEqual, etcd.ErrChangeUnavailable)
		})
	})
}

// TestEngineStartNoEtcd 未绑定 etcd 客户端时 Start 直接返回（无监听能力）。
func TestEngineStartNoEtcd(t *testing.T) {
	Convey("Test Engine Start without etcd", t, func() {
		Convey("watcher 存在但未绑定 etcd 客户端时 Start 直接返回", func() {
			engine, _ := setupNotifyEngine(t)
			So(engine.watcher, ShouldNotBeNil)
			So(engine.Start(context.Background()), ShouldBeNil)
		})

		Convey("watcher 为 nil 时 Start 跳过并返回 nil", func() {
			engine, _ := setupNotifyEngine(t)
			engine.watcher = nil
			So(engine.Start(context.Background()), ShouldBeNil)
		})
	})
}

// TestRuleChangeHandler 测试规则变更事件处理器失效编译缓存的行为。
func TestRuleChangeHandler(t *testing.T) {
	Convey("Test RuleChangeHandler", t, func() {
		engine, db := setupNotifyEngine(t)
		handler := &ruleChangeHandler{e: engine}
		targetType, err := TypeKey(&notifyModel{})
		if err != nil {
			t.Fatal(err)
		}
		insertNotifyRule(t, db, "default", targetType, "r1", `tags contains "old" if { input.method == "GET" }`)
		insertNotifyRule(t, db, "tenant-b", targetType, "r1b", `tags contains "tenant-old" if { input.method == "GET" }`)

		Convey("收到精准事件后仅失效对应分组，其他分组缓存保持", func() {
			// 预热两个租户分组缓存
			defaultFirst, err := engine.Recognize(context.Background(), &notifyModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			So(defaultFirst, ShouldResemble, []string{"old"})
			tenantFirst, err := engine.Recognize(context.Background(), &notifyModel{Tenant: "tenant-b", Method: "GET"})
			So(err, ShouldBeNil)
			So(tenantFirst, ShouldResemble, []string{"tenant-old"})
			So(cacheHas(engine, "default", targetType), ShouldBeTrue)
			So(cacheHas(engine, "tenant-b", targetType), ShouldBeTrue)

			// 直接修改 default 组规则，未失效缓存仍返回旧结果
			newRego := `package zki

tags contains "new" if {
    input.method == "GET"
}`
			if err := db.Model(&tag.TagRule{}).Where("name = ?", "r1").Update("rego", newRego).Error; err != nil {
				t.Fatal(err)
			}
			cached, err := engine.Recognize(context.Background(), &notifyModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			So(cached, ShouldResemble, []string{"old"})

			// 处理器收到仅含 default 分组的事件
			So(handler.HandleChange(context.Background(), eventPayload(&RuleChangeEvent{Tenant: "default", Model: targetType})), ShouldBeNil)

			// 仅 default 组缓存被失效，tenant-b 组缓存保持（在重新识别前检查，识别会重新填充缓存）
			So(cacheHas(engine, "default", targetType), ShouldBeFalse)
			So(cacheHas(engine, "tenant-b", targetType), ShouldBeTrue)

			// default 组重新加载命中新规则
			fresh, err := engine.Recognize(context.Background(), &notifyModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			So(fresh, ShouldResemble, []string{"new"})

			// tenant-b 组缓存未被失效，仍命中缓存中的旧规则
			tenantAgain, err := engine.Recognize(context.Background(), &notifyModel{Tenant: "tenant-b", Method: "GET"})
			So(err, ShouldBeNil)
			So(tenantAgain, ShouldResemble, []string{"tenant-old"})
		})

		Convey("负载无法解析时回退全量失效", func() {
			_, err := engine.Recognize(context.Background(), &notifyModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			_, err = engine.Recognize(context.Background(), &notifyModel{Tenant: "tenant-b", Method: "GET"})
			So(err, ShouldBeNil)
			So(cacheHas(engine, "default", targetType), ShouldBeTrue)
			So(cacheHas(engine, "tenant-b", targetType), ShouldBeTrue)

			// 发送不可解析负载（非 JSON 且无分组信息），处理返回 nil 且全量失效
			So(handler.HandleChange(context.Background(), []byte("not-json")), ShouldBeNil)

			So(cacheHas(engine, "default", targetType), ShouldBeFalse)
			So(cacheHas(engine, "tenant-b", targetType), ShouldBeFalse)
		})
	})
}

// cacheHas 检查引擎缓存中是否存在指定租户下的分组。
func cacheHas(engine *Engine, tenant, targetType string) bool {
	_, ok := engine.cache.Load(groupKey(tenant, targetType))
	return ok
}

// eventPayload 序列化规则变更事件为处理器负载。
func eventPayload(event *RuleChangeEvent) []byte {
	payload, err := json.Marshal(event)
	if err != nil {
		panic("failed to marshal rule change event: " + err.Error())
	}
	return payload
}

// insertNotifyRule 插入一条指定租户下启用的识别规则。
func insertNotifyRule(t *testing.T, db *database.DB, tenant, model, name, body string) {
	t.Helper()
	if err := db.Create(&tag.TagRule{
		TenantName: tenant,
		Name:       name,
		Model:      model,
		Rego:       "package zki\n\n" + body,
		Enabled:    true,
	}).Error; err != nil {
		t.Fatal(err)
	}
}

// TestExtractTenant 测试 extractTenant 的租户提取与缺省回退行为。
func TestExtractTenant(t *testing.T) {
	Convey("Test extractTenant", t, func() {
		Convey("缺失 Tenant 字段的结构体回退到默认租户", func() {
			So(extractTenant(&struct{ Method string }{Method: "GET"}), ShouldEqual, base.DefaultTenant)
		})

		Convey("Tenant 字段为空的实例回退到默认租户", func() {
			So(extractTenant(&notifyModel{Method: "GET"}), ShouldEqual, base.DefaultTenant)
		})

		Convey("TenantName 字符串字段优先返回其值", func() {
			// GORM 模型以嵌入 Struct 的 Tenant 表达关联，真正的租户字符串在
			// TenantName 列上；本用例以 Tenant 为结构体、TenantName 为字符串模拟。
			type gormModel struct {
				Tenant     struct{}
				TenantName string
			}
			So(extractTenant(&gormModel{TenantName: "tenant-c"}), ShouldEqual, "tenant-c")
		})

		Convey("Tenant 字段非空的实例返回其值", func() {
			So(extractTenant(&notifyModel{Tenant: "tenant-b", Method: "GET"}), ShouldEqual, "tenant-b")
		})

		Convey("nil 指针回退到默认租户", func() {
			var m *notifyModel
			So(extractTenant(m), ShouldEqual, base.DefaultTenant)
		})

		Convey("非结构体目标回退到默认租户", func() {
			So(extractTenant("not a struct"), ShouldEqual, base.DefaultTenant)
		})
	})
}
