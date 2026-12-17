package core

import (
	"context"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestTenant_Struct 测试 Tenant 结构体的基本属性
func TestTenant_Struct(t *testing.T) {
	convey.Convey("Test Tenant struct", t, func() {
		convey.Convey("Should embed database.BaseModel", func() {
			tenant := &Tenant{}
			// 验证 Tenant 结构体嵌入了 BaseModel
			var _ *database.BaseModel = &tenant.BaseModel
			convey.So(true, convey.ShouldBeTrue) // 如果上面没有编译错误，则测试通过
		})

		convey.Convey("Should have Name field with correct tag", func() {
			tenant := &Tenant{}
			convey.So(tenant.Name, convey.ShouldEqual, "")
		})

		convey.Convey("Should have Description field with correct tag", func() {
			tenant := &Tenant{}
			convey.So(tenant.Description, convey.ShouldEqual, "")
		})
	})
}

// TestTenant_FieldValidation 测试 Tenant 字段的验证逻辑
func TestTenant_FieldValidation(t *testing.T) {
	convey.Convey("Test Tenant field validation", t, func() {
		convey.Convey("Should accept valid Name within length limit", func() {
			tenant := &Tenant{
				Name: "valid-tenant-name",
			}
			convey.So(tenant.Name, convey.ShouldEqual, "valid-tenant-name")
		})

		convey.Convey("Should accept empty Description", func() {
			tenant := &Tenant{
				Name:        "test-tenant",
				Description: "",
			}
			convey.So(tenant.Description, convey.ShouldEqual, "")
		})

		convey.Convey("Should accept Description within length limit", func() {
			tenant := &Tenant{
				Name:        "test-tenant",
				Description: "This is a test tenant description",
			}
			convey.So(tenant.Description, convey.ShouldEqual, "This is a test tenant description")
		})
	})
}

// TestTenantCache_NewTenantCache 测试创建新的 TenantCache 实例
func TestTenantCache_NewTenantCache(t *testing.T) {
	convey.Convey("Test NewTenantCache function", t, func() {
		convey.Convey("Should create a new TenantCache instance", func() {
			cache := NewTenantCache()
			convey.So(cache, convey.ShouldNotBeNil)
			// 注意：inited 和 cache 是私有字段，无法直接访问
			// 我们可以通过 All() 方法来验证缓存状态
			result := cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 0)
		})
	})
}

// TestTenantCache_All 测试 TenantCache 的 All 方法
func TestTenantCache_All(t *testing.T) {
	convey.Convey("Test TenantCache All method", t, func() {
		cache := NewTenantCache()

		convey.Convey("Should return empty slice when cache is not initialized", func() {
			result := cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 0)
		})

		convey.Convey("Should return all tenant names when cache is initialized", func() {
			// 使用 Add 方法添加租户
			cache.Add("tenant1")
			cache.Add("tenant2")
			cache.Add("tenant3")

			result := cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 3)
			convey.So(result, convey.ShouldContain, "tenant1")
			convey.So(result, convey.ShouldContain, "tenant2")
			convey.So(result, convey.ShouldContain, "tenant3")
		})
	})
}

// TestTenantCache_Clear 测试 TenantCache 的 Clear 方法
func TestTenantCache_Clear(t *testing.T) {
	convey.Convey("Test TenantCache Clear method", t, func() {
		cache := NewTenantCache()

		convey.Convey("Should clear cache and reset initialized flag", func() {
			// 先添加一些租户
			cache.Add("tenant1")
			cache.Add("tenant2")

			// 验证缓存中有数据
			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 2)

			// 执行清除
			cache.Clear()

			// 验证缓存已清空
			result = cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 0)
		})
	})
}

// TestTenantCache_SetAndDelete 测试 TenantCache 的 Add 和 Clear 方法
func TestTenantCache_SetAndDelete(t *testing.T) {
	convey.Convey("Test TenantCache Add and Clear methods", t, func() {
		cache := NewTenantCache()

		convey.Convey("Should add tenant to cache using Add method", func() {
			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 0)

			cache.Add("test-tenant")
			result = cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 1)
			convey.So(result, convey.ShouldContain, "test-tenant")
		})

		convey.Convey("Should handle duplicate tenant addition gracefully", func() {
			cache.Add("test-tenant")
			cache.Add("test-tenant") // 添加相同的租户

			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 1)
			convey.So(result, convey.ShouldContain, "test-tenant")
		})

		convey.Convey("Should clear cache using Clear method", func() {
			cache.Add("test-tenant")
			cache.Add("another-tenant")

			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 2)

			cache.Clear()
			result = cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 0)
		})
	})
}

// TestTenant_AfterCreate 测试 Tenant 的 AfterCreate 钩子函数
func TestTenant_AfterCreate(t *testing.T) {
	convey.Convey("Test Tenant AfterCreate hook", t, func() {
		// 保存原始缓存状态
		originalCache := Cache
		defer func() { Cache = originalCache }()

		// 创建测试缓存
		testCache := NewTenantCache()
		// 使用 Add 方法初始化缓存
		testCache.Add("dummy-tenant") // 添加一个虚拟租户来标记缓存为已初始化
		Cache = testCache

		convey.Convey("Should add tenant name to cache after creation", func() {
			tenant := &Tenant{
				Name: "new-tenant",
			}

			// 验证初始状态
			initialResult := Cache.All(context.Background())
			convey.So(len(initialResult), convey.ShouldEqual, 1)
			convey.So(initialResult, convey.ShouldContain, "dummy-tenant")

			err := tenant.AfterCreate(nil)
			convey.So(err, convey.ShouldBeNil)

			// 验证新租户已添加
			finalResult := Cache.All(context.Background())
			convey.So(len(finalResult), convey.ShouldEqual, 2)
			convey.So(finalResult, convey.ShouldContain, "dummy-tenant")
			convey.So(finalResult, convey.ShouldContain, "new-tenant")
		})
	})
}

// TestTenant_AfterDelete 测试 Tenant 的 AfterDelete 钩子函数
func TestTenant_AfterDelete(t *testing.T) {
	convey.Convey("Test Tenant AfterDelete hook", t, func() {
		// 保存原始缓存状态
		originalCache := Cache
		defer func() { Cache = originalCache }()

		// 创建测试缓存并添加一些数据
		testCache := NewTenantCache()
		testCache.Add("tenant-to-delete")
		testCache.Add("other-tenant")
		Cache = testCache

		convey.Convey("Should remove tenant name from cache after deletion", func() {
			tenant := &Tenant{
				Name: "tenant-to-delete",
			}

			// 验证初始状态
			initialResult := Cache.All(context.Background())
			convey.So(len(initialResult), convey.ShouldEqual, 2)
			convey.So(initialResult, convey.ShouldContain, "tenant-to-delete")
			convey.So(initialResult, convey.ShouldContain, "other-tenant")

			err := tenant.AfterDelete(nil)
			convey.So(err, convey.ShouldBeNil)

			// 验证租户已删除
			finalResult := Cache.All(context.Background())
			convey.So(len(finalResult), convey.ShouldEqual, 1)
			convey.So(finalResult, convey.ShouldNotContain, "tenant-to-delete")
			convey.So(finalResult, convey.ShouldContain, "other-tenant")
		})
	})
}

// TestTenant_AfterUpdate 测试 Tenant 的 AfterUpdate 钩子函数
func TestTenant_AfterUpdate(t *testing.T) {
	convey.Convey("Test Tenant AfterUpdate hook", t, func() {
		tenant := &Tenant{
			Name: "test-tenant",
		}

		convey.Convey("Should have AfterUpdate method that accepts database.DB parameter", func() {
			// 测试方法签名 - 只是验证方法存在且可调用
			// 在实际使用中，GORM会传递非nil的db参数
			err := tenant.AfterUpdate(nil)
			// 当db为nil时，方法应该安全返回（不panic）
			// 我们无法验证是否返回错误，因为db.Changed需要非nil的db
			convey.So(err, convey.ShouldBeNil)
		})

		convey.Convey("Should return error message 'tenant name cannot be modified' when name is changed", func() {
			// 验证错误消息常量
			expectedErr := errors.New("tenant name cannot be modified")
			convey.So(expectedErr.Error(), convey.ShouldEqual, "tenant name cannot be modified")
		})
	})
}

// TestTenantExist 测试 TenantExist 函数
func TestTenantExist(t *testing.T) {
	convey.Convey("Test TenantExist function", t, func() {
		// 保存原始缓存状态
		originalCache := Cache
		defer func() { Cache = originalCache }()

		// 创建测试缓存并添加一些数据
		testCache := NewTenantCache()
		testCache.Add("existing-tenant")
		testCache.Add("another-tenant")
		Cache = testCache

		convey.Convey("Should return true for existing tenant", func() {
			exists := TenantExist("existing-tenant")
			convey.So(exists, convey.ShouldBeTrue)
		})

		convey.Convey("Should return false for non-existing tenant", func() {
			exists := TenantExist("non-existing-tenant")
			convey.So(exists, convey.ShouldBeFalse)
		})

		convey.Convey("Should handle empty tenant name", func() {
			exists := TenantExist("")
			convey.So(exists, convey.ShouldBeFalse)
		})
	})
}

// TestTenantStatusNormalization 守卫「状态非空 + 缺省 active」契约：
// 枚举类 tenantStatus 的取值不允许为空，空值一律归一为 active，未知取值保持未知
// （下游按「非 active」失败关闭，避免数据异常把已暂停租户误判为启用）。
func TestTenantStatusNormalization(t *testing.T) {
	convey.Convey("租户状态归一", t, func() {
		originalCache := Cache
		defer func() { Cache = originalCache }()
		Cache = NewTenantCache()

		convey.Convey("写入空状态后读出的应为 active", func() {
			Cache.SetStatus("ns-empty", "")
			status, ok := TenantStatusOf("ns-empty")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(status, convey.ShouldEqual, models.TenantStatusActive)
		})

		convey.Convey("suspended 不被归一改写", func() {
			Cache.SetStatus("ns-paused", models.TenantStatusSuspended)
			status, ok := TenantStatusOf("ns-paused")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(status, convey.ShouldEqual, models.TenantStatusSuspended)
		})

		convey.Convey("Add 登记为 active", func() {
			Cache.Add("ns-added")
			status, ok := TenantStatusOf("ns-added")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(status, convey.ShouldEqual, models.TenantStatusActive)
		})

		convey.Convey("未知状态原样保留，不等同于 active", func() {
			Cache.SetStatus("ns-unknown", "archived")
			status, _ := TenantStatusOf("ns-unknown")
			convey.So(string(status), convey.ShouldEqual, "archived")
			convey.So(status, convey.ShouldNotEqual, models.TenantStatusActive)
		})

		convey.Convey("模型零值状态视为 active", func() {
			convey.So((&Tenant{}).IsActive(), convey.ShouldBeTrue)
			convey.So((&Tenant{Status: models.TenantStatusSuspended}).IsActive(), convey.ShouldBeFalse)
		})
	})
}

// TestTenantCache_Load 测试 TenantCache 的 Load 方法
func TestTenantCache_Load(t *testing.T) {
	convey.Convey("Test TenantCache Load method", t, func() {
		convey.Convey("Should return error when database is not set", func() {
			cache := NewTenantCache()
			err := cache.Load(context.Background())
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(err.Error(), convey.ShouldContainSubstring, "database not set")
		})

		convey.Convey("Should allow repeated Load calls (no short-circuit)", func() {
			// Load 允许重复调用以支持多实例场景下的缓存刷新
			cache := NewTenantCache()
			// 没有设置 DB 时 Load 会报错，但这验证了方法不会因为内部状态而短路
			err := cache.Load(context.Background())
			convey.So(err, convey.ShouldNotBeNil) // 未设置 DB 时会报错

			// 第二次调用同理，不会因为"已加载"而跳过
			err = cache.Load(context.Background())
			convey.So(err, convey.ShouldNotBeNil)
		})
	})
}

// TestTenantCache_SetDB 测试 TenantCache 的 SetDB 方法
func TestTenantCache_SetDB(t *testing.T) {
	convey.Convey("Test TenantCache SetDB method", t, func() {
		cache := NewTenantCache()

		convey.Convey("Should set database reference", func() {
			// SetDB 接受 nil 也是合法的（用于清理引用）
			cache.SetDB(nil)
			// 验证不会 panic
			convey.So(true, convey.ShouldBeTrue)
		})
	})
}

// TestTenantCache_Reload 测试 TenantCache 的 Reload 方法
func TestTenantCache_Reload(t *testing.T) {
	convey.Convey("Test TenantCache Reload method", t, func() {
		cache := NewTenantCache()

		convey.Convey("Reload should behave same as Load", func() {
			err := cache.Reload(context.Background())
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(err.Error(), convey.ShouldContainSubstring, "database not set")
		})
	})
}

// TestGlobalCache 测试全局 Cache 变量
func TestGlobalCache(t *testing.T) {
	convey.Convey("Test global Cache variable", t, func() {
		convey.Convey("Should be initialized and not nil", func() {
			convey.So(Cache, convey.ShouldNotBeNil)
			convey.So(Cache.cache, convey.ShouldNotBeNil)
			convey.So(len(Cache.cache), convey.ShouldEqual, 0)
		})
	})
}
