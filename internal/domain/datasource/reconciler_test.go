package datasource

import (
	// 标准库
	"context"
	"sync"
	"testing"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// datasourceTestTenant 数据源收敛测试专用租户，与迁移种子的 default 隔离。
const datasourceTestTenant = "dstest"

var initDatasourceTestKeyOnce sync.Once

// initDatasourceTestKeyDerivation 初始化全局密钥派生：数据源配置经 crypto 序列化器
// 加解密存储，测试须与生产一致地派生密钥，否则写库会报 KeyDerivation not initialized。
func initDatasourceTestKeyDerivation() {
	initDatasourceTestKeyOnce.Do(func() {
		provider := key.NewConfigFileSecretKeyProvider("test-secret-key-for-unit-test")
		book, err := key.LoadPasswordBook("")
		if err != nil {
			panic("failed to load password book: " + err.Error())
		}
		key.InitGlobalKeyDerivation(provider, book)
	})
}

// setupReconciler 创建共享已迁移的 PostgreSQL 测试库（testdb.Core）与本地 vtable 池持有者，
// 并确保测试专用租户存在（满足 datasources 的 tenant_name 外键约束）。
func setupReconciler(t *testing.T) (*Reconciler, *vtab.Pools, *database.DB) {
	t.Helper()
	initDatasourceTestKeyDerivation()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatal(err)
	}
	db := testdb.Core(t)
	ns := core.Tenant{Name: datasourceTestTenant}
	if err := db.Where(core.Tenant{Name: datasourceTestTenant}).FirstOrCreate(&ns).Error; err != nil {
		t.Fatalf("seed datasource test tenant: %v", err)
	}
	pools := vtab.NewPools(nil)
	t.Cleanup(func() { pools.Close(context.Background()) })
	return NewReconciler(db, pools, logger), pools, db
}

// TestChangeKey 测试精准收敛键的构造与解析约定。
func TestChangeKey(t *testing.T) {
	Convey("Test ChangeKey", t, func() {
		Convey("键形如 tenant/name", func() {
			So(ChangeKey(datasourceTestTenant, "dsA"), ShouldEqual, datasourceTestTenant+"/dsA")
		})

		Convey("splitKey 能还原 ChangeKey 构造的键", func() {
			tenant, name, ok := splitKey(ChangeKey(datasourceTestTenant, "dsA"))
			So(ok, ShouldBeTrue)
			So(tenant, ShouldEqual, datasourceTestTenant)
			So(name, ShouldEqual, "dsA")
		})

		Convey("无分隔符或任一段为空时解析失败", func() {
			for _, key := range []string{"dsA", "/dsA", "dstest/", "/", ""} {
				_, _, ok := splitKey(key)
				So(ok, ShouldBeFalse)
			}
		})
	})
}

// TestReconcilerName 收敛器名称固定为 datasource（总线日志与状态上报标识）。
func TestReconcilerName(t *testing.T) {
	Convey("Test Reconciler Name", t, func() {
		So(NewReconciler(nil, nil, nil).Name(), ShouldEqual, "datasource")
	})
}

// TestReconcilerReconcile 测试精准收敛：按 (tenant,name) 从 DB 重读并收敛本地池。
func TestReconcilerReconcile(t *testing.T) {
	Convey("Test Reconciler Reconcile", t, func() {
		reconciler, pools, db := setupReconciler(t)
		insertDatasource(t, db, datasourceTestTenant, "dsA", true)
		insertDatasource(t, db, datasourceTestTenant, "dsB", false)

		Convey("启用数据源精准信号注册裸名 vtable", func() {
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsA")), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldContain, "dsA")
		})

		Convey("停用数据源精准信号注销 vtable", func() {
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsA")), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldContain, "dsA")
			if err := db.Model(&core.Datasource{}).
				Where("tenant_name = ? AND name = ?", datasourceTestTenant, "dsA").
				Update("enabled", false).Error; err != nil {
				t.Fatal(err)
			}
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsA")), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldNotContain, "dsA")
		})

		Convey("已停用数据源精准信号保持未注册", func() {
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsB")), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldNotContain, "dsB")
		})

		Convey("记录已删除时精准信号幂等注销", func() {
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsA")), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldContain, "dsA")
			if err := db.Where("tenant_name = ? AND name = ?", datasourceTestTenant, "dsA").
				Delete(&core.Datasource{}).Error; err != nil {
				t.Fatal(err)
			}
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsA")), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldNotContain, "dsA")
		})

		Convey("空键执行全量重载，注册全部启用数据源", func() {
			So(reconciler.Reconcile(context.Background(), ""), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldContain, "dsA")
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldNotContain, "dsB")
		})

		Convey("键无法解析时回退全量重载", func() {
			// 模拟 dsA 注册后从池中注销的陈旧状态
			So(reconciler.Reconcile(context.Background(), ChangeKey(datasourceTestTenant, "dsA")), ShouldBeNil)
			So(pools.Unregister(context.Background(), datasourceTestTenant, "dsA"), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldNotContain, "dsA")

			// 不可解析的键（无分隔符）回退全量重载，重新注册启用数据源
			So(reconciler.Reconcile(context.Background(), "not-a-change-key"), ShouldBeNil)
			So(pools.Pool(datasourceTestTenant).Datasources(), ShouldContain, "dsA")
		})
	})
}

// insertDatasource 插入一条 redis（struct=string，惰性不联网）数据源记录。
func insertDatasource(t *testing.T, db *database.DB, tenant, name string, enabled bool) {
	t.Helper()
	if err := db.Create(&core.Datasource{
		TenantName: tenant,
		Name:       name,
		Type:       vtab.DatasourceTypeRedis,
		Enabled:    enabled,
		Config:     serializer.NewCrypto([]byte(`{"addr":"127.0.0.1","port":6379,"db":0,"struct":"string"}`)),
	}).Error; err != nil {
		t.Fatal(err)
	}
}
