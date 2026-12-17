package hotsync

import (
	// 标准库
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestKeys 覆盖事件键与状态键布局。
func TestKeys(t *testing.T) {
	Convey("Test hotsync keys", t, func() {
		Convey("事件键为全局前缀 + hotsync/<scope>/change", func() {
			So(ChangeKey(ScopeDatasource), ShouldEqual, base.GlobalPrefix+"/hotsync/datasource/change")
			So(ChangeKey(ScopeAI), ShouldEqual, base.GlobalPrefix+"/hotsync/ai/change")
		})

		Convey("状态键为全局前缀 + hotsync/status/<instance>/<scope>", func() {
			So(StatusKey("web-1", ScopeRBAC), ShouldEqual, base.GlobalPrefix+"/hotsync/status/web-1/rbac")
			So(StatusPrefix, ShouldEqual, base.GlobalPrefix+"/hotsync/status/")
			So(HotsyncPrefix, ShouldEqual, base.GlobalPrefix+"/hotsync/")
		})

		Convey("事件键解析回 scope，非法键返回 false", func() {
			scope, ok := ParseChangeKey(ChangeKey(ScopeTagRule))
			So(ok, ShouldBeTrue)
			So(scope, ShouldEqual, ScopeTagRule)

			_, ok = ParseChangeKey(StatusKey("web-1", ScopeRBAC))
			So(ok, ShouldBeFalse)
			_, ok = ParseChangeKey(HotsyncPrefix + "change")
			So(ok, ShouldBeFalse)
			_, ok = ParseChangeKey("unrelated-key")
			So(ok, ShouldBeFalse)
		})

		Convey("状态键解析回实例与 scope，非法键返回 false", func() {
			instance, scope, ok := ParseStatusKey(StatusKey("web-1", ScopeAI))
			So(ok, ShouldBeTrue)
			So(instance, ShouldEqual, "web-1")
			So(scope, ShouldEqual, ScopeAI)

			_, _, ok = ParseStatusKey(ChangeKey(ScopeAI))
			So(ok, ShouldBeFalse)
			_, _, ok = ParseStatusKey(StatusPrefix + "web-1")
			So(ok, ShouldBeFalse)
			_, _, ok = ParseStatusKey("unrelated-key")
			So(ok, ShouldBeFalse)
		})

		Convey("不同 scope 的事件键互不相同", func() {
			seen := make(map[string]struct{}, len(scopeValues))
			for _, scope := range scopeValues {
				key := ChangeKey(scope)
				_, duplicated := seen[key]
				So(duplicated, ShouldBeFalse)
				seen[key] = struct{}{}
			}
		})
	})
}

// TestScopeEnumRegistration 覆盖 hotSyncScope 枚举类注册与取空间。
func TestScopeEnumRegistration(t *testing.T) {
	Convey("Test hotSyncScope enum", t, func() {
		class, ok := enum.Get("hotSyncScope")
		So(ok, ShouldBeTrue)
		So(class.Entries, ShouldHaveLength, len(scopeValues))
		for _, scope := range scopeValues {
			_, found := class.EntryByValue(string(scope))
			So(found, ShouldBeTrue)
		}
		So(ScopeAI.registered(), ShouldBeTrue)
		So(Scope("unknown").registered(), ShouldBeFalse)
	})
}

// TestNewBinding 覆盖绑定默认值与选项覆盖。
func TestNewBinding(t *testing.T) {
	reconciler := newFakeReconciler("test")

	Convey("Test NewBinding", t, func() {
		Convey("默认兜底 5 分钟、合并窗口 100 毫秒", func() {
			binding := NewBinding(ScopeRBAC, reconciler)
			So(binding.scope, ShouldEqual, ScopeRBAC)
			So(binding.reconciler, ShouldEqual, reconciler)
			So(binding.resyncEvery, ShouldEqual, 5*time.Minute)
			So(binding.coalesce, ShouldEqual, 100*time.Millisecond)
			So(binding.validate(), ShouldBeNil)
		})

		Convey("WithResyncEvery 覆盖兜底间隔", func() {
			binding := NewBinding(ScopeRBAC, reconciler, WithResyncEvery(time.Minute))
			So(binding.resyncEvery, ShouldEqual, time.Minute)
			So(binding.resyncInterval(), ShouldEqual, time.Minute)
		})

		Convey("WithoutResync 显式关闭兜底", func() {
			binding := NewBinding(ScopeRBAC, reconciler, WithoutResync())
			So(binding.resyncDisabled, ShouldBeTrue)
			So(binding.resyncInterval(), ShouldEqual, time.Duration(0))
			So(binding.validate(), ShouldBeNil)
		})

		Convey("WithCoalesceWindow 覆盖合并窗口", func() {
			binding := NewBinding(ScopeRBAC, reconciler, WithCoalesceWindow(0))
			So(binding.coalesce, ShouldEqual, time.Duration(0))
		})
	})
}

// TestBindingValidate 覆盖非法绑定的判定。
func TestBindingValidate(t *testing.T) {
	reconciler := newFakeReconciler("test")

	Convey("Test Binding validate", t, func() {
		Convey("scope 为空非法", func() {
			So(NewBinding("", reconciler).validate(), ShouldNotBeNil)
		})

		Convey("scope 未注册非法", func() {
			So(NewBinding(Scope("unknown"), reconciler).validate(), ShouldNotBeNil)
		})

		Convey("Reconciler 为空非法", func() {
			So(NewBinding(ScopeRBAC, nil).validate(), ShouldNotBeNil)
		})

		Convey("WithResyncEvery 非正值在构造选项时即 panic", func() {
			So(func() { WithResyncEvery(0) }, ShouldPanic)
			So(func() { WithResyncEvery(-time.Second) }, ShouldPanic)
		})

		Convey("WithCoalesceWindow 负值在构造选项时即 panic", func() {
			So(func() { WithCoalesceWindow(-time.Millisecond) }, ShouldPanic)
			So(func() { WithCoalesceWindow(0) }, ShouldNotPanic)
		})
	})
}
