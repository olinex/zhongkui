package tagengine_test

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// registryValidModel 含共享 ID 锚点（serializer.HexUUID）的合法目标模型。
type registryValidModel struct {
	ID  serializer.HexUUID
	Foo string
}

// registryNoIDModel 缺少 ID 字段的非法目标模型。
type registryNoIDModel struct {
	Foo string
}

// registryWrongIDModel ID 字段类型与共享锚点不一致的非法目标模型。
type registryWrongIDModel struct {
	ID uint64
}

// registryValidTypeKey registryValidModel 的可打标模型键，断言 TargetInfo 命中时使用。
var registryValidTypeKey = func() models.TaggableModelKey {
	t, err := utils.TypeKey(&registryValidModel{})
	if err != nil {
		panic("failed to compute registry valid model type key: " + err.Error())
	}
	return models.TaggableModelKey(t)
}()

// TestRegister 校验 Register 的 ID 约束：
// 目标模型必须具有唯一 ID 字段且类型为 serializer.HexUUID，违规注册直接 panic。
func TestRegister(t *testing.T) {
	Convey("Test Register", t, func() {
		Convey("含唯一 ID 字段（serializer.HexUUID）的模型注册成功", func() {
			tagengine.Register(tagengine.Target{Type: &registryValidModel{}})
			target, ok := tagengine.TargetInfo(registryValidTypeKey)
			So(ok, ShouldBeTrue)
			So(target.Type, ShouldNotBeNil)
			So(target.Dimensions, ShouldBeEmpty)

			// TypeKeys 返回已注册模型的类型键（不含 label；模型展示 label 由 tagRuleModel
			// 枚举类推导键 enum.tagRuleModel.<短展示键> 经统一枚举接口本地化）
			So(tagengine.TypeKeys(), ShouldContain, registryValidTypeKey)
		})

		Convey("缺少 ID 字段的模型注册时 panic", func() {
			recovered := recoverPanic(func() {
				tagengine.Register(tagengine.Target{Type: &registryNoIDModel{}})
			})
			So(recovered, ShouldNotBeNil)
			msg, ok := recovered.(string)
			So(ok, ShouldBeTrue)
			So(msg, ShouldContainSubstring, "unique ID field")
		})

		Convey("ID 字段类型不为 serializer.HexUUID 的模型注册时 panic", func() {
			recovered := recoverPanic(func() {
				tagengine.Register(tagengine.Target{Type: &registryWrongIDModel{}})
			})
			So(recovered, ShouldNotBeNil)
			msg, ok := recovered.(string)
			So(ok, ShouldBeTrue)
			So(msg, ShouldContainSubstring, "ID field type")
		})
	})
}

// TestDimensions 校验登记模型的维度清单：两个传输模型均包含指纹签名、API 与
// 客户端 / 用户标识维度（与 ClickHouse 物化视图的展开列一致）。
func TestDimensions(t *testing.T) {
	Convey("Test Dimensions", t, func() {
		for _, typeKey := range []models.TaggableModelKey{
			models.TaggableModelKeyHttpTransport,
			models.TaggableModelKeyHttp2Transport,
		} {
			dims := tagengine.Dimensions(typeKey)
			So(dims, ShouldContain, models.DimensionFPTcpClientSig)
			So(dims, ShouldContain, models.DimensionFPTcpServerSig)
			So(dims, ShouldContain, models.DimensionAPI)
			So(dims, ShouldContain, models.DimensionClientID)
			So(dims, ShouldContain, models.DimensionUserID)
		}

		Convey("跨模型维度并集包含两个标识维度", func() {
			all := tagengine.AllDimensions()
			So(all, ShouldContain, models.DimensionClientID)
			So(all, ShouldContain, models.DimensionUserID)
		})
	})
}

// recoverPanic 执行 fn 并捕获其 panic 值，未 panic 时返回 nil。
func recoverPanic(fn func()) (recovered any) {
	defer func() { recovered = recover() }()
	fn()
	return nil
}
