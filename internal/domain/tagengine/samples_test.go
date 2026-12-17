package tagengine_test

import (
	// 标准库
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// testSampleModel 测试用的自定义目标模型（无预置样例，验证懒供给 default）。
// ID 字段为共享类型锚点 serializer.HexUUID，满足注册表的 ID 约束。
type testSampleModel struct {
	ID  serializer.HexUUID `json:"id"`
	Foo string             `json:"foo"`
}

// customModelType 自定义模型 testSampleModel 的可打标模型键。
var customModelType = func() models.TaggableModelKey {
	t, err := utils.TypeKey(&testSampleModel{})
	if err != nil {
		panic("failed to compute custom model type key: " + err.Error())
	}
	return models.TaggableModelKey(t)
}()

// registerCustomModelOnce 保证自定义模型在测试进程中仅注册一次（重复注册会 panic）。
var registerCustomModelOnce sync.Once

// registerCustomModel 注册自定义目标模型到全局注册表。
func registerCustomModel() {
	registerCustomModelOnce.Do(func() {
		tagengine.Register(tagengine.Target{Type: &testSampleModel{}})
	})
}

// TestListModelSamples 验证模型样例列表查询与租户隔离。
func TestListModelSamples(t *testing.T) {
	Convey("Test ListModelSamples", t, func() {
		db := setupSampleDB(t)

		Convey("未注册模型返回 ErrModelNotRegistered", func() {
			_, err := tagengine.ListModelSamples(context.Background(), db, "default", "unregistered.model.Type")
			So(errors.Is(err, tagengine.ErrModelNotRegistered), ShouldBeTrue)
		})

		Convey("供给后按 name 排序返回样例列表", func() {
			_, err := tagengine.EnsureModelSamples(context.Background(), db, sampleTestTenant, httpTransportType)
			So(err, ShouldBeNil)

			samples, err := tagengine.ListModelSamples(context.Background(), db, sampleTestTenant, httpTransportType)
			So(err, ShouldBeNil)
			So(len(samples), ShouldEqual, 2)
			So(samples[0].Name, ShouldEqual, "default")
			So(samples[1].Name, ShouldEqual, "http-example")
		})

		Convey("样例按租户隔离", func() {
			_, err := tagengine.EnsureModelSamples(context.Background(), db, "tenant-a", httpTransportType)
			So(err, ShouldBeNil)

			// tenant-b 未供给样例，列表为空
			samples, err := tagengine.ListModelSamples(context.Background(), db, "tenant-b", httpTransportType)
			So(err, ShouldBeNil)
			So(len(samples), ShouldEqual, 0)

			// 租户隔离的懒供给互不干扰
			_, err = tagengine.EnsureModelSamples(context.Background(), db, "tenant-b", httpTransportType)
			So(err, ShouldBeNil)
			samplesB, err := tagengine.ListModelSamples(context.Background(), db, "tenant-b", httpTransportType)
			So(err, ShouldBeNil)
			So(len(samplesB), ShouldEqual, 2)
		})
	})
}

// TestEnsureModelSamples 验证模型样例的懒供给、幂等性与自定义模型缺省样例。
func TestEnsureModelSamples(t *testing.T) {
	Convey("Test EnsureModelSamples", t, func() {
		db := setupSampleDB(t)

		Convey("未注册模型返回 ErrModelNotRegistered", func() {
			_, err := tagengine.EnsureModelSamples(context.Background(), db, "default", "unregistered.model.Type")
			So(errors.Is(err, tagengine.ErrModelNotRegistered), ShouldBeTrue)
		})

		Convey("HttpTransport 懒供给 default 与 http-example 两条样例", func() {
			samples, err := tagengine.EnsureModelSamples(context.Background(), db, sampleTestTenant, httpTransportType)
			So(err, ShouldBeNil)
			So(len(samples), ShouldEqual, 2)

			names := []string{samples[0].Name, samples[1].Name}
			So(names, ShouldContain, "default")
			So(names, ShouldContain, "http-example")

			// 每条样例 Input 均可反序列化回 *network.HttpTransport
			for _, sample := range samples {
				var transport network.HttpTransport
				So(json.Unmarshal(sample.Input, &transport), ShouldBeNil)
			}

			// http-example 的 Input 含 method 与 reqHdrAuthorization（空密文占位）
			var example *tag.TagRuleSample
			for _, sample := range samples {
				if sample.Name == "http-example" {
					example = sample
				}
			}
			So(example, ShouldNotBeNil)
			var input map[string]any
			So(json.Unmarshal(example.Input, &input), ShouldBeNil)
			So(input["method"], ShouldEqual, "POST")
			So(input["reqHdrAuthorization"], ShouldEqual, "")
		})

		Convey("重复调用 EnsureModelSamples 幂等（样例数量不变）", func() {
			_, err := tagengine.EnsureModelSamples(context.Background(), db, sampleTestTenant, httpTransportType)
			So(err, ShouldBeNil)
			samples, err := tagengine.EnsureModelSamples(context.Background(), db, sampleTestTenant, httpTransportType)
			So(err, ShouldBeNil)
			So(len(samples), ShouldEqual, 2)
		})

		Convey("无预置样例模型首次供给 default，再次调用不新增", func() {
			registerCustomModel()
			samples, err := tagengine.EnsureModelSamples(context.Background(), db, "default", customModelType)
			So(err, ShouldBeNil)
			So(len(samples), ShouldEqual, 1)
			So(samples[0].Name, ShouldEqual, "default")
			// PostgreSQL jsonb 规范输出会为冒号后补充空格（如 {"id": "..."}），
			// 故按语义反序列化比较而非断言字节级 JSON，避免受方言空白规范化影响。
			// 零值实例序列化后 id 为全零 UUID 字符串。
			var actualInput map[string]any
			So(json.Unmarshal(samples[0].Input, &actualInput), ShouldBeNil)
			So(actualInput, ShouldResemble, map[string]any{
				"id":  "00000000-0000-0000-0000-000000000000",
				"foo": "",
			})

			samples, err = tagengine.EnsureModelSamples(context.Background(), db, "default", customModelType)
			So(err, ShouldBeNil)
			So(len(samples), ShouldEqual, 1)
		})
	})
}
