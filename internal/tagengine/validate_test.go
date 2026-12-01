package tagengine

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestValidateRego 验证 ValidateRego 对各类 rego 源码的合法性判定。
func TestValidateRego(t *testing.T) {
	Convey("Test ValidateRego", t, func() {
		Convey("合法的 contains 规则应返回 nil", func() {
			source := "package zki\n" + `tags contains "x" if { input.method == "GET" }`
			So(ValidateRego(source), ShouldBeNil)
		})

		Convey("合法的整体赋值规则应返回 nil", func() {
			So(ValidateRego("package zki\n"+`tags := {"x", "y"}`), ShouldBeNil)
			So(ValidateRego("package zki\n"+`tags := {"x", "y"} if { input.method == "GET" }`), ShouldBeNil)
		})

		Convey("语法错误应返回非 nil 错误", func() {
			So(ValidateRego("package zki\n"+`tags contains (`), ShouldNotBeNil)
		})

		Convey("同名完整赋值与部分定义并存应返回非 nil 错误", func() {
			source := "package zki\n" +
				"tags := {\"x\"}\n" +
				`tags contains "y" if { input.method == "GET" }`
			So(ValidateRego(source), ShouldNotBeNil)
		})

		Convey("包名非 zki 应返回 ErrInvalidRego", func() {
			err := ValidateRego("package other\n" + `tags contains "x" if { input.method == "GET" }`)
			So(errors.Is(err, ErrInvalidRego), ShouldBeTrue)
		})

		Convey("无 tags 规则应返回 ErrInvalidRego", func() {
			err := ValidateRego("package zki\n" + `allow := true`)
			So(errors.Is(err, ErrInvalidRego), ShouldBeTrue)
		})

		Convey("空字符串应返回非 nil 错误", func() {
			So(ValidateRego(""), ShouldNotBeNil)
		})
	})
}

// TestInspectRegoTagValueLiteral 验证标签值必须是字符串字面量：
// 禁止 crypto.reveal / 函数调用 / input 引用生成标签，避免明文或动态数据被当作标签外传。
func TestInspectRegoTagValueLiteral(t *testing.T) {
	Convey("Test tag value literal contract", t, func() {
		Convey("字面量标签合法", func() {
			for _, source := range []string{
				"package zki\n" + `tags contains "x" if { input.method == "GET" }`,
				"package zki\n" + `tags := {"x", "y"}`,
				"package zki\n" + `tags := {"x", "y"} if { input.method == "GET" }`,
			} {
				errs, ok := InspectRego(source)
				So(ok, ShouldBeTrue)
				So(errs, ShouldBeEmpty)
			}
		})

		Convey("crypto.reveal 生成的标签被拒绝", func() {
			errs, ok := InspectRego(`package zki

tags contains crypto.reveal("auth") if {
	true
}`)
			So(ok, ShouldBeFalse)
			So(errs, ShouldHaveLength, 1)
			So(errs[0].Message, ShouldEqual, "tagrule.tag-not-literal")
			So(errs[0].Line, ShouldBeGreaterThan, 0)
		})

		Convey("函数调用生成的标签被拒绝", func() {
			errs, ok := InspectRego(`package zki

tags contains sprintf("%s-login", [input.method]) if {
	true
}`)
			So(ok, ShouldBeFalse)
			So(errs, ShouldHaveLength, 1)
			So(errs[0].Message, ShouldEqual, "tagrule.tag-not-literal")
		})

		Convey("input 引用生成的标签被拒绝", func() {
			errs, ok := InspectRego(`package zki

tags contains input.method if {
	true
}`)
			So(ok, ShouldBeFalse)
			So(errs[0].Message, ShouldEqual, "tagrule.tag-not-literal")
		})

		Convey("整体赋值中出现非字面量元素被拒绝", func() {
			errs, ok := InspectRego(`package zki

tags := {"static", crypto.reveal("body")}`)
			So(ok, ShouldBeFalse)
			So(errs, ShouldHaveLength, 1)
			So(errs[0].Message, ShouldEqual, "tagrule.tag-not-literal")
		})

		Convey("ValidateRego 同样拒绝非字面量标签", func() {
			So(ValidateRego(`package zki

tags contains crypto.reveal("auth") if {
	true
}`), ShouldNotBeNil)
		})
	})
}

// TestInspectRego 验证 InspectRego 返回的错误列表与行列定位。
func TestInspectRego(t *testing.T) {
	Convey("Test InspectRego", t, func() {
		Convey("合法规则应返回空错误列表与 true", func() {
			errs, ok := InspectRego("package zki\n" + `tags contains "x" if { input.method == "GET" }`)
			So(ok, ShouldBeTrue)
			So(errs, ShouldBeEmpty)
		})

		Convey("语法错误应返回 false 且错误带行号", func() {
			errs, ok := InspectRego("package zki\n" + `tags contains (`)
			So(ok, ShouldBeFalse)
			So(errs, ShouldNotBeEmpty)
			So(errs[0].Line, ShouldBeGreaterThan, 0)
		})

		Convey("包名非 zki 应返回契约错误消息键且无行列定位", func() {
			errs, ok := InspectRego("package other\n" + `tags contains "x"`)
			So(ok, ShouldBeFalse)
			So(errs, ShouldHaveLength, 1)
			// Message 为 i18n 消息键，文案由接口层按请求语言翻译后输出
			So(errs[0].Message, ShouldEqual, "tagrule.rego-invalid")
			So(errs[0].Line, ShouldEqual, 0)
			So(errs[0].Column, ShouldEqual, 0)
		})

		Convey("空字符串应返回 false", func() {
			_, ok := InspectRego("")
			So(ok, ShouldBeFalse)
		})
	})
}

// TestValidateGroup 验证规则组内跨规则的冲突检测。
func TestValidateGroup(t *testing.T) {
	Convey("Test ValidateGroup", t, func() {
		Convey("多条 contains 规则共存应通过", func() {
			rules := []*tag.TagRule{
				{Name: "r1", Rego: "package zki\n" + `tags contains "a" if { input.method == "GET" }`},
				{Name: "r2", Rego: "package zki\n" + `tags contains "b" if { input.method == "POST" }`},
			}
			So(ValidateGroup(context.Background(), rules), ShouldBeNil)
		})

		Convey("完整赋值与 contains 跨规则冲突应被拦截", func() {
			rules := []*tag.TagRule{
				{Name: "r1", Rego: "package zki\n" + `tags := {"a"}`},
				{Name: "r2", Rego: "package zki\n" + `tags contains "b" if { input.method == "POST" }`},
			}
			So(ValidateGroup(context.Background(), rules), ShouldNotBeNil)
		})

		Convey("空规则集合应通过", func() {
			So(ValidateGroup(context.Background(), nil), ShouldBeNil)
		})
	})
}
