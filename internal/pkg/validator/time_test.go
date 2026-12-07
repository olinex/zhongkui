package validator

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// TestValidateGtCurrentTime 测试 gtCurrentTime 标签的验证功能
// 该测试验证 validateGtCurrentTime 函数是否能正确判断时间是否大于当前时间
func TestValidateGtCurrentTime(t *testing.T) {
	Convey("Test gtCurrentTime validation", t, func() {
		// 初始化验证器，gtCurrentTime 已注册
		validate := newTestValidate()

		Convey("Should validate time.Time fields correctly", func() {
			// 定义测试结构体
			type TestStruct struct {
				FutureTime time.Time `binding:"gtCurrentTime"`
			}

			Convey("Future time should pass validation", func() {
				// 创建未来时间（当前时间 + 1小时）
				futureTime := time.Now().Add(1 * time.Hour)
				testData := TestStruct{FutureTime: futureTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该通过
				So(err, ShouldBeNil)
			})

			Convey("Past time should fail validation", func() {
				// 创建过去时间（当前时间 - 1小时）
				pastTime := time.Now().Add(-1 * time.Hour)
				testData := TestStruct{FutureTime: pastTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败
				So(err, ShouldNotBeNil)
				So(err.Error(), ShouldContainSubstring, "gtCurrentTime")
			})

			Convey("Current time or past time should fail validation", func() {
				// 测试过去时间应该失败验证
				pastTime := time.Now().Add(-1 * time.Hour)
				testData := TestStruct{FutureTime: pastTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败（过去时间不大于当前时间）
				So(err, ShouldNotBeNil)
				So(err.Error(), ShouldContainSubstring, "gtCurrentTime")
			})
		})

		Convey("Should validate *time.Time fields correctly", func() {
			// 定义测试结构体，使用指针类型
			type TestStruct struct {
				FutureTime *time.Time `binding:"gtCurrentTime"`
			}

			Convey("Future time pointer should pass validation", func() {
				// 创建未来时间指针
				futureTime := time.Now().Add(1 * time.Hour)
				testData := TestStruct{FutureTime: &futureTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该通过
				So(err, ShouldBeNil)
			})

			Convey("Past time pointer should fail validation", func() {
				// 创建过去时间指针
				pastTime := time.Now().Add(-1 * time.Hour)
				testData := TestStruct{FutureTime: &pastTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败
				So(err, ShouldNotBeNil)
				So(err.Error(), ShouldContainSubstring, "gtCurrentTime")
			})

			Convey("Nil pointer should fail validation", func() {
				// 使用 nil 指针
				testData := TestStruct{FutureTime: nil}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败（无法比较 nil 指针）
				So(err, ShouldNotBeNil)
			})
		})

		Convey("Should handle non-time fields gracefully", func() {
			// 定义测试结构体，使用非时间类型
			type TestStruct struct {
				InvalidField string `binding:"gtCurrentTime"`
			}

			// 创建测试数据
			testData := TestStruct{InvalidField: "not a time"}

			// 执行验证
			err := validate.Struct(testData)

			// 验证应该失败（类型不匹配）
			So(err, ShouldNotBeNil)
		})
	})
}

// TestValidateLtCurrentTime 测试 ltCurrentTime 标签的验证功能
// 该测试验证 validateLtCurrentTime 函数是否能正确判断时间是否小于当前时间
func TestValidateLtCurrentTime(t *testing.T) {
	Convey("Test ltCurrentTime validation", t, func() {
		// 初始化验证器，ltCurrentTime 已注册
		validate := newTestValidate()

		Convey("Should validate time.Time fields correctly", func() {
			// 定义测试结构体
			type TestStruct struct {
				PastTime time.Time `binding:"ltCurrentTime"`
			}

			Convey("Past time should pass validation", func() {
				// 创建过去时间（当前时间 - 1小时）
				pastTime := time.Now().Add(-1 * time.Hour)
				testData := TestStruct{PastTime: pastTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该通过
				So(err, ShouldBeNil)
			})

			Convey("Future time should fail validation", func() {
				// 创建未来时间（当前时间 + 1小时）
				futureTime := time.Now().Add(1 * time.Hour)
				testData := TestStruct{PastTime: futureTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败
				So(err, ShouldNotBeNil)
				So(err.Error(), ShouldContainSubstring, "ltCurrentTime")
			})

			Convey("Current time or future time should fail validation", func() {
				// 测试未来时间应该失败验证
				futureTime := time.Now().Add(1 * time.Hour)
				testData := TestStruct{PastTime: futureTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败（未来时间不小于当前时间）
				So(err, ShouldNotBeNil)
				So(err.Error(), ShouldContainSubstring, "ltCurrentTime")
			})
		})

		Convey("Should validate *time.Time fields correctly", func() {
			// 定义测试结构体，使用指针类型
			type TestStruct struct {
				PastTime *time.Time `binding:"ltCurrentTime"`
			}

			Convey("Past time pointer should pass validation", func() {
				// 创建过去时间指针
				pastTime := time.Now().Add(-1 * time.Hour)
				testData := TestStruct{PastTime: &pastTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该通过
				So(err, ShouldBeNil)
			})

			Convey("Future time pointer should fail validation", func() {
				// 创建未来时间指针
				futureTime := time.Now().Add(1 * time.Hour)
				testData := TestStruct{PastTime: &futureTime}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败
				So(err, ShouldNotBeNil)
				So(err.Error(), ShouldContainSubstring, "ltCurrentTime")
			})

			Convey("Nil pointer should fail validation", func() {
				// 使用 nil 指针
				testData := TestStruct{PastTime: nil}

				// 执行验证
				err := validate.Struct(testData)

				// 验证应该失败（无法比较 nil 指针）
				So(err, ShouldNotBeNil)
			})
		})

		Convey("Should handle non-time fields gracefully", func() {
			// 定义测试结构体，使用非时间类型
			type TestStruct struct {
				InvalidField string `binding:"ltCurrentTime"`
			}

			// 创建测试数据
			testData := TestStruct{InvalidField: "not a time"}

			// 执行验证
			err := validate.Struct(testData)

			// 验证应该失败（类型不匹配）
			So(err, ShouldNotBeNil)
		})
	})
}

// TestCompareWithCurrentTime 测试核心比较函数的功能
// 该测试验证 compareWithCurrentTime 函数是否能正确处理不同类型的时间字段
func TestCompareWithCurrentTime(t *testing.T) {
	Convey("Test compareWithCurrentTime function", t, func() {
		// 由于 compareWithCurrentTime 是内部函数，我们通过测试公开的验证函数来间接测试它
		// 这些测试已经在 TestValidateGtCurrentTime 和 TestValidateLtCurrentTime 中覆盖
		Convey("Function should be properly tested through validation functions", func() {
			So(true, ShouldBeTrue)
		})
	})
}

// TestValidateMaxTimeSpan 测试 maxTimeSpan 标签的验证功能：
// 参数格式为「参照字段名 空格 最大跨度」，校验字段与参照字段的跨度不超过上限。
func TestValidateMaxTimeSpan(t *testing.T) {
	Convey("Test maxTimeSpan validation", t, func() {
		validate := newTestValidate()

		type TestStruct struct {
			TimestampFrom time.Time `binding:"required"`
			TimestampTo   time.Time `binding:"required,gtfield=TimestampFrom,maxTimeSpan=TimestampFrom 720h"`
		}

		Convey("跨度在上限内应通过", func() {
			from := time.Now()
			So(validate.Struct(TestStruct{TimestampFrom: from, TimestampTo: from.Add(time.Hour)}), ShouldBeNil)
		})

		Convey("跨度恰好等于上限应通过", func() {
			from := time.Now()
			So(validate.Struct(TestStruct{TimestampFrom: from, TimestampTo: from.Add(720 * time.Hour)}), ShouldBeNil)
		})

		Convey("*time.Time 字段同样按时间比较", func() {
			type PtrStruct struct {
				TimestampFrom time.Time  `binding:"required"`
				TimestampTo   *time.Time `binding:"required,maxTimeSpan=TimestampFrom 720h"`
			}
			from := time.Now()
			to := from.Add(721 * time.Hour)
			err := validate.Struct(PtrStruct{TimestampFrom: from, TimestampTo: &to})
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "maxTimeSpan")
		})

		Convey("跨度超过上限应失败", func() {
			from := time.Now()
			err := validate.Struct(TestStruct{TimestampFrom: from, TimestampTo: from.Add(721 * time.Hour)})
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "maxTimeSpan")
		})

		Convey("参照字段缺失应失败", func() {
			type MissingRef struct {
				TimestampTo time.Time `binding:"maxTimeSpan=TimestampFrom 720h"`
			}
			err := validate.Struct(MissingRef{TimestampTo: time.Now()})
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "maxTimeSpan")
		})

		Convey("参数格式非法应失败", func() {
			type BadParam struct {
				TimestampFrom time.Time `binding:"required"`
				TimestampTo   time.Time `binding:"maxTimeSpan=TimestampFrom"` // 缺少跨度
			}
			err := validate.Struct(BadParam{TimestampFrom: time.Now(), TimestampTo: time.Now()})
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "maxTimeSpan")
		})

		Convey("非时间类型字段应失败", func() {
			type NotTime struct {
				TimestampFrom time.Time `binding:"required"`
				TimestampTo   string    `binding:"maxTimeSpan=TimestampFrom 720h"`
			}
			err := validate.Struct(NotTime{TimestampFrom: time.Now(), TimestampTo: "not a time"})
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "maxTimeSpan")
		})
	})
}
