package tagengine

import (
	// 标准库
	"context"
	"testing"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// reconcileModel 收敛测试用的本地结构体。
type reconcileModel struct {
	Tenant string `json:"tenant"`
	Method string `json:"method"`
}

// setupReconcileEngine 创建共享已迁移的 PostgreSQL 测试库与标签识别引擎（testdb.Core）。
func setupReconcileEngine(t *testing.T) (*Engine, *database.DB) {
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
	return NewEngine(db, logger), db
}

// TestReconcilerName 收敛器名称固定为 tagrule（总线日志与状态上报标识）。
func TestReconcilerName(t *testing.T) {
	Convey("Test Reconciler Name", t, func() {
		So(NewEngine(nil, nil).Name(), ShouldEqual, "tagrule")
	})
}

// TestChangeKey 测试精准收敛键的构造与解析约定。
func TestChangeKey(t *testing.T) {
	Convey("Test ChangeKey", t, func() {
		Convey("键形如 tenant:model", func() {
			So(ChangeKey("default", "a/b.C"), ShouldEqual, "default:a/b.C")
		})

		Convey("模型类型键内部含 / 时仍能还原", func() {
			model := models.TaggableModelKey("zhongkuisec.com/zhongkui/internal/models/network.HttpTransport")
			tenant, got, ok := splitChangeKey(ChangeKey("tenant-b", model))
			So(ok, ShouldBeTrue)
			So(tenant, ShouldEqual, "tenant-b")
			So(got, ShouldEqual, models.ModelKey(model))
		})

		Convey("无分隔符或任一段为空时解析失败", func() {
			for _, key := range []string{"default", ":model", "default:", ":", ""} {
				_, _, ok := splitChangeKey(key)
				So(ok, ShouldBeFalse)
			}
		})
	})
}

// TestReconcile 测试收敛器按变更键失效本地编译缓存的行为。
func TestReconcile(t *testing.T) {
	Convey("Test Engine Reconcile", t, func() {
		engine, db := setupReconcileEngine(t)
		targetType, err := utils.TypeKey(&reconcileModel{})
		So(err, ShouldBeNil)
		insertReconcileRule(t, db, "default", targetType, "r1", `tags contains "old" if { input.method == "GET" }`)
		insertReconcileRule(t, db, "tenant-b", targetType, "r1b", `tags contains "tenant-old" if { input.method == "GET" }`)
		ctx := context.Background()

		// warm 预热两个租户分组缓存，并断言各自命中自己的规则
		warm := func() {
			defaultTags, err := engine.Recognize(ctx, &reconcileModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			So(defaultTags, ShouldResemble, []string{"old"})
			tenantTags, err := engine.Recognize(ctx, &reconcileModel{Tenant: "tenant-b", Method: "GET"})
			So(err, ShouldBeNil)
			So(tenantTags, ShouldResemble, []string{"tenant-old"})
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeTrue)
			So(cacheHas(engine, "tenant-b", targetType, models.TagRuleKindTag), ShouldBeTrue)
		}

		Convey("空键失效全部分组缓存", func() {
			warm()
			So(engine.Reconcile(ctx, ""), ShouldBeNil)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeFalse)
			So(cacheHas(engine, "tenant-b", targetType, models.TagRuleKindTag), ShouldBeFalse)
		})

		Convey("精准键仅失效对应分组并重新加载最新规则", func() {
			warm()
			// 直接修改 default 组规则，未失效缓存仍返回旧结果
			newRego := `package zki

tags contains "new" if {
    input.method == "GET"
}`
			if err := db.Model(&tag.TagRule{}).Where("name = ?", "r1").Update("rego", newRego).Error; err != nil {
				t.Fatal(err)
			}
			cached, err := engine.Recognize(ctx, &reconcileModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			So(cached, ShouldResemble, []string{"old"})

			So(engine.Reconcile(ctx, ChangeKey("default", models.TaggableModelKey(targetType))), ShouldBeNil)

			// 仅 default 组缓存被失效，tenant-b 组缓存保持（识别会重新填缓存，故先断言再识别）
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeFalse)
			So(cacheHas(engine, "tenant-b", targetType, models.TagRuleKindTag), ShouldBeTrue)

			fresh, err := engine.Recognize(ctx, &reconcileModel{Tenant: "default", Method: "GET"})
			So(err, ShouldBeNil)
			So(fresh, ShouldResemble, []string{"new"})

			// tenant-b 组未失效，仍命中缓存中的旧规则
			tenantAgain, err := engine.Recognize(ctx, &reconcileModel{Tenant: "tenant-b", Method: "GET"})
			So(err, ShouldBeNil)
			So(tenantAgain, ShouldResemble, []string{"tenant-old"})
		})

		Convey("键无法解析时回退全量失效且不返回错误", func() {
			warm()
			So(engine.Reconcile(ctx, "not-a-change-key"), ShouldBeNil)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeFalse)
			So(cacheHas(engine, "tenant-b", targetType, models.TagRuleKindTag), ShouldBeFalse)
		})
	})
}

// cacheHas 检查引擎缓存中是否存在指定租户、模型与规则类别的分组。
func cacheHas(engine *Engine, tenant, targetType string, kind models.TagRuleKind) bool {
	_, ok := engine.cache.Load(groupKey(tenant, models.ModelKey(targetType), kind))
	return ok
}

// insertReconcileRule 插入一条指定租户下启用的识别规则。
func insertReconcileRule(t *testing.T, db *database.DB, tenant, model, name, body string) {
	t.Helper()
	if err := db.Create(&tag.TagRule{
		TenantName: tenant,
		Name:       name,
		Model:      models.TaggableModelKey(model),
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
			So(extractTenant(&reconcileModel{Method: "GET"}), ShouldEqual, base.DefaultTenant)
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
			So(extractTenant(&reconcileModel{Tenant: "tenant-b", Method: "GET"}), ShouldEqual, "tenant-b")
		})

		Convey("nil 指针回退到默认租户", func() {
			var m *reconcileModel
			So(extractTenant(m), ShouldEqual, base.DefaultTenant)
		})

		Convey("非结构体目标回退到默认租户", func() {
			So(extractTenant("not a struct"), ShouldEqual, base.DefaultTenant)
		})
	})
}
