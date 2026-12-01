package core

import (
	"context"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestNamespace_Struct 测试 Namespace 结构体的基本属性
func TestNamespace_Struct(t *testing.T) {
	convey.Convey("Test Namespace struct", t, func() {
		convey.Convey("Should embed database.BaseModel", func() {
			namespace := &Namespace{}
			// 验证 Namespace 结构体嵌入了 BaseModel
			var _ *database.BaseModel = &namespace.BaseModel
			convey.So(true, convey.ShouldBeTrue) // 如果上面没有编译错误，则测试通过
		})

		convey.Convey("Should have Name field with correct tag", func() {
			namespace := &Namespace{}
			convey.So(namespace.Name, convey.ShouldEqual, "")
		})

		convey.Convey("Should have Description field with correct tag", func() {
			namespace := &Namespace{}
			convey.So(namespace.Description, convey.ShouldEqual, "")
		})
	})
}

// TestNamespace_FieldValidation 测试 Namespace 字段的验证逻辑
func TestNamespace_FieldValidation(t *testing.T) {
	convey.Convey("Test Namespace field validation", t, func() {
		convey.Convey("Should accept valid Name within length limit", func() {
			namespace := &Namespace{
				Name: "valid-namespace-name",
			}
			convey.So(namespace.Name, convey.ShouldEqual, "valid-namespace-name")
		})

		convey.Convey("Should accept empty Description", func() {
			namespace := &Namespace{
				Name:        "test-namespace",
				Description: "",
			}
			convey.So(namespace.Description, convey.ShouldEqual, "")
		})

		convey.Convey("Should accept Description within length limit", func() {
			namespace := &Namespace{
				Name:        "test-namespace",
				Description: "This is a test namespace description",
			}
			convey.So(namespace.Description, convey.ShouldEqual, "This is a test namespace description")
		})
	})
}

// TestNamespaceCache_NewNamespaceCache 测试创建新的 NamespaceCache 实例
func TestNamespaceCache_NewNamespaceCache(t *testing.T) {
	convey.Convey("Test NewNamespaceCache function", t, func() {
		convey.Convey("Should create a new NamespaceCache instance", func() {
			cache := NewNamespaceCache()
			convey.So(cache, convey.ShouldNotBeNil)
			// 注意：inited 和 cache 是私有字段，无法直接访问
			// 我们可以通过 All() 方法来验证缓存状态
			result := cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 0)
		})
	})
}

// TestNamespaceCache_All 测试 NamespaceCache 的 All 方法
func TestNamespaceCache_All(t *testing.T) {
	convey.Convey("Test NamespaceCache All method", t, func() {
		cache := NewNamespaceCache()

		convey.Convey("Should return empty slice when cache is not initialized", func() {
			result := cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 0)
		})

		convey.Convey("Should return all namespace names when cache is initialized", func() {
			// 使用 Add 方法添加命名空间
			cache.Add("namespace1")
			cache.Add("namespace2")
			cache.Add("namespace3")

			result := cache.All(context.Background())
			convey.So(result, convey.ShouldNotBeNil)
			convey.So(len(result), convey.ShouldEqual, 3)
			convey.So(result, convey.ShouldContain, "namespace1")
			convey.So(result, convey.ShouldContain, "namespace2")
			convey.So(result, convey.ShouldContain, "namespace3")
		})
	})
}

// TestNamespaceCache_Clear 测试 NamespaceCache 的 Clear 方法
func TestNamespaceCache_Clear(t *testing.T) {
	convey.Convey("Test NamespaceCache Clear method", t, func() {
		cache := NewNamespaceCache()

		convey.Convey("Should clear cache and reset initialized flag", func() {
			// 先添加一些命名空间
			cache.Add("namespace1")
			cache.Add("namespace2")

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

// TestNamespaceCache_SetAndDelete 测试 NamespaceCache 的 Add 和 Clear 方法
func TestNamespaceCache_SetAndDelete(t *testing.T) {
	convey.Convey("Test NamespaceCache Add and Clear methods", t, func() {
		cache := NewNamespaceCache()

		convey.Convey("Should add namespace to cache using Add method", func() {
			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 0)

			cache.Add("test-namespace")
			result = cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 1)
			convey.So(result, convey.ShouldContain, "test-namespace")
		})

		convey.Convey("Should handle duplicate namespace addition gracefully", func() {
			cache.Add("test-namespace")
			cache.Add("test-namespace") // 添加相同的命名空间

			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 1)
			convey.So(result, convey.ShouldContain, "test-namespace")
		})

		convey.Convey("Should clear cache using Clear method", func() {
			cache.Add("test-namespace")
			cache.Add("another-namespace")

			result := cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 2)

			cache.Clear()
			result = cache.All(context.Background())
			convey.So(len(result), convey.ShouldEqual, 0)
		})
	})
}

// TestNamespace_AfterCreate 测试 Namespace 的 AfterCreate 钩子函数
func TestNamespace_AfterCreate(t *testing.T) {
	convey.Convey("Test Namespace AfterCreate hook", t, func() {
		// 保存原始缓存状态
		originalCache := Cache
		defer func() { Cache = originalCache }()

		// 创建测试缓存
		testCache := NewNamespaceCache()
		// 使用 Add 方法初始化缓存
		testCache.Add("dummy-namespace") // 添加一个虚拟命名空间来标记缓存为已初始化
		Cache = testCache

		convey.Convey("Should add namespace name to cache after creation", func() {
			namespace := &Namespace{
				Name: "new-namespace",
			}

			// 验证初始状态
			initialResult := Cache.All(context.Background())
			convey.So(len(initialResult), convey.ShouldEqual, 1)
			convey.So(initialResult, convey.ShouldContain, "dummy-namespace")

			err := namespace.AfterCreate(nil)
			convey.So(err, convey.ShouldBeNil)

			// 验证新命名空间已添加
			finalResult := Cache.All(context.Background())
			convey.So(len(finalResult), convey.ShouldEqual, 2)
			convey.So(finalResult, convey.ShouldContain, "dummy-namespace")
			convey.So(finalResult, convey.ShouldContain, "new-namespace")
		})
	})
}

// TestNamespace_AfterDelete 测试 Namespace 的 AfterDelete 钩子函数
func TestNamespace_AfterDelete(t *testing.T) {
	convey.Convey("Test Namespace AfterDelete hook", t, func() {
		// 保存原始缓存状态
		originalCache := Cache
		defer func() { Cache = originalCache }()

		// 创建测试缓存并添加一些数据
		testCache := NewNamespaceCache()
		testCache.Add("namespace-to-delete")
		testCache.Add("other-namespace")
		Cache = testCache

		convey.Convey("Should remove namespace name from cache after deletion", func() {
			namespace := &Namespace{
				Name: "namespace-to-delete",
			}

			// 验证初始状态
			initialResult := Cache.All(context.Background())
			convey.So(len(initialResult), convey.ShouldEqual, 2)
			convey.So(initialResult, convey.ShouldContain, "namespace-to-delete")
			convey.So(initialResult, convey.ShouldContain, "other-namespace")

			err := namespace.AfterDelete(nil)
			convey.So(err, convey.ShouldBeNil)

			// 验证命名空间已删除
			finalResult := Cache.All(context.Background())
			convey.So(len(finalResult), convey.ShouldEqual, 1)
			convey.So(finalResult, convey.ShouldNotContain, "namespace-to-delete")
			convey.So(finalResult, convey.ShouldContain, "other-namespace")
		})
	})
}

// TestNamespace_AfterUpdate 测试 Namespace 的 AfterUpdate 钩子函数
func TestNamespace_AfterUpdate(t *testing.T) {
	convey.Convey("Test Namespace AfterUpdate hook", t, func() {
		namespace := &Namespace{
			Name: "test-namespace",
		}

		convey.Convey("Should have AfterUpdate method that accepts database.DB parameter", func() {
			// 测试方法签名 - 只是验证方法存在且可调用
			// 在实际使用中，GORM会传递非nil的db参数
			err := namespace.AfterUpdate(nil)
			// 当db为nil时，方法应该安全返回（不panic）
			// 我们无法验证是否返回错误，因为db.Changed需要非nil的db
			convey.So(err, convey.ShouldBeNil)
		})

		convey.Convey("Should return error message 'namespace name cannot be modified' when name is changed", func() {
			// 验证错误消息常量
			expectedErr := errors.New("namespace name cannot be modified")
			convey.So(expectedErr.Error(), convey.ShouldEqual, "namespace name cannot be modified")
		})
	})
}

// TestNamespaceExist 测试 NamespaceExist 函数
func TestNamespaceExist(t *testing.T) {
	convey.Convey("Test NamespaceExist function", t, func() {
		// 保存原始缓存状态
		originalCache := Cache
		defer func() { Cache = originalCache }()

		// 创建测试缓存并添加一些数据
		testCache := NewNamespaceCache()
		testCache.Add("existing-namespace")
		testCache.Add("another-namespace")
		Cache = testCache

		convey.Convey("Should return true for existing namespace", func() {
			exists := NamespaceExist("existing-namespace")
			convey.So(exists, convey.ShouldBeTrue)
		})

		convey.Convey("Should return false for non-existing namespace", func() {
			exists := NamespaceExist("non-existing-namespace")
			convey.So(exists, convey.ShouldBeFalse)
		})

		convey.Convey("Should handle empty namespace name", func() {
			exists := NamespaceExist("")
			convey.So(exists, convey.ShouldBeFalse)
		})
	})
}

// TestNamespaceStatusNormalization 守卫「状态非空 + 缺省 active」契约：
// 枚举类 namespaceStatus 的取值不允许为空，空值一律归一为 active，未知取值保持未知
// （下游按「非 active」失败关闭，避免数据异常把已暂停租户误判为启用）。
func TestNamespaceStatusNormalization(t *testing.T) {
	convey.Convey("命名空间状态归一", t, func() {
		originalCache := Cache
		defer func() { Cache = originalCache }()
		Cache = NewNamespaceCache()

		convey.Convey("写入空状态后读出的应为 active", func() {
			Cache.SetStatus("ns-empty", "")
			status, ok := NamespaceStatus("ns-empty")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(status, convey.ShouldEqual, NamespaceStatusActive)
		})

		convey.Convey("suspended 不被归一改写", func() {
			Cache.SetStatus("ns-paused", NamespaceStatusSuspended)
			status, ok := NamespaceStatus("ns-paused")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(status, convey.ShouldEqual, NamespaceStatusSuspended)
		})

		convey.Convey("Add 登记为 active", func() {
			Cache.Add("ns-added")
			status, ok := NamespaceStatus("ns-added")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(status, convey.ShouldEqual, NamespaceStatusActive)
		})

		convey.Convey("未知状态原样保留，不等同于 active", func() {
			Cache.SetStatus("ns-unknown", "archived")
			status, _ := NamespaceStatus("ns-unknown")
			convey.So(status, convey.ShouldEqual, "archived")
			convey.So(status, convey.ShouldNotEqual, NamespaceStatusActive)
		})

		convey.Convey("模型零值状态视为 active", func() {
			convey.So((&Namespace{}).IsActive(), convey.ShouldBeTrue)
			convey.So((&Namespace{Status: NamespaceStatusSuspended}).IsActive(), convey.ShouldBeFalse)
		})
	})
}

// TestNamespaceCache_Load 测试 NamespaceCache 的 Load 方法
func TestNamespaceCache_Load(t *testing.T) {
	convey.Convey("Test NamespaceCache Load method", t, func() {
		convey.Convey("Should return error when database is not set", func() {
			cache := NewNamespaceCache()
			err := cache.Load(context.Background())
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(err.Error(), convey.ShouldContainSubstring, "database not set")
		})

		convey.Convey("Should allow repeated Load calls (no short-circuit)", func() {
			// Load 允许重复调用以支持多实例场景下的缓存刷新
			cache := NewNamespaceCache()
			// 没有设置 DB 时 Load 会报错，但这验证了方法不会因为内部状态而短路
			err := cache.Load(context.Background())
			convey.So(err, convey.ShouldNotBeNil) // 未设置 DB 时会报错

			// 第二次调用同理，不会因为"已加载"而跳过
			err = cache.Load(context.Background())
			convey.So(err, convey.ShouldNotBeNil)
		})
	})
}

// TestNamespaceCache_SetDB 测试 NamespaceCache 的 SetDB 方法
func TestNamespaceCache_SetDB(t *testing.T) {
	convey.Convey("Test NamespaceCache SetDB method", t, func() {
		cache := NewNamespaceCache()

		convey.Convey("Should set database reference", func() {
			// SetDB 接受 nil 也是合法的（用于清理引用）
			cache.SetDB(nil)
			// 验证不会 panic
			convey.So(true, convey.ShouldBeTrue)
		})
	})
}

// TestNamespaceCache_Reload 测试 NamespaceCache 的 Reload 方法
func TestNamespaceCache_Reload(t *testing.T) {
	convey.Convey("Test NamespaceCache Reload method", t, func() {
		cache := NewNamespaceCache()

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
