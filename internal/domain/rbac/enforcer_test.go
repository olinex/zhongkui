package rbac

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestNewEnforcer 验证模块层装配的 enforcer 能按迁移种子加载策略行。
func TestNewEnforcer(t *testing.T) {
	Convey("Test rbac.NewEnforcer", t, func() {
		db := testdb.Core(t)

		enforcer, err := NewEnforcer(db)
		So(err, ShouldBeNil)
		So(enforcer, ShouldNotBeNil)

		policies, err := enforcer.GetPolicy()
		So(err, ShouldBeNil)
		So(len(policies), ShouldBeGreaterThan, 0)
	})
}
