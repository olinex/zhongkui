package configsync

import (
	// 标准库
	"context"
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
)

// TestAuditSinkRejectsNilDatabase 校验 nil 依赖是装配期编程错误：构造与写入都必须 panic，
// 避免审计在运行期静默失效、面板缺失事件却无人察觉。
func TestAuditSinkRejectsNilDatabase(t *testing.T) {
	Convey("Test configsync nil database", t, func() {
		So(func() { NewAuditSink(nil) }, ShouldPanic)
		var sink *AuditSink
		So(func() {
			_ = sink.Record(context.Background(), hotsync.Envelope{}, "web")
		}, ShouldPanic)
		So(func() {
			_ = (&AuditSink{}).Record(context.Background(), hotsync.Envelope{}, "web")
		}, ShouldPanic)
	})
}

// TestAuditSinkRecord 验证审计写入：一行业务字段完整，occurred_at 取事件发生时刻。
// 面板的事件时间线与 24 小时变更计数直接依赖这些列，故逐字段断言而非只看行数。
func TestAuditSinkRecord(t *testing.T) {
	Convey("Test configsync audit record", t, func() {
		db := testdb.Core(t)
		sink := NewAuditSink(db)

		occurredAt := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
		err := sink.Record(context.Background(), hotsync.Envelope{
			Scope:  hotsync.ScopeRBAC,
			Tenant: "tenant-a",
			Key:    "",
			Rev:    42,
			Source: "web-1",
			Reason: "role-updated",
			At:     occurredAt,
		}, "web")
		So(err, ShouldBeNil)

		// 平台级变更（租户为空串）同样落库，供面板展示为「平台级」
		err = sink.Record(context.Background(), hotsync.Envelope{
			Scope:  hotsync.ScopeAI,
			Tenant: "",
			Key:    "model/name",
			Rev:    43,
			Source: "web-1",
			Reason: "ai-model",
			At:     occurredAt,
		}, "web")
		So(err, ShouldBeNil)

		var events []core.ConfigChangeEvent
		So(db.Where("scope = ?", string(hotsync.ScopeRBAC)).Find(&events).Error, ShouldBeNil)
		So(events, ShouldHaveLength, 1)
		got := events[0]
		So(got.Scope, ShouldEqual, "rbac")
		So(got.TenantName, ShouldEqual, "tenant-a")
		So(got.ChangeKey, ShouldEqual, "")
		So(got.Revision, ShouldEqual, 42)
		So(got.Source, ShouldEqual, "web-1")
		So(got.Role, ShouldEqual, "web")
		So(got.Reason, ShouldEqual, "role-updated")
		So(got.OccurredAt.Equal(occurredAt), ShouldBeTrue)

		var platformEvents []core.ConfigChangeEvent
		So(db.Where("scope = ?", string(hotsync.ScopeAI)).Find(&platformEvents).Error, ShouldBeNil)
		So(platformEvents, ShouldHaveLength, 1)
		So(platformEvents[0].TenantName, ShouldEqual, "")
	})
}

// TestAuditSinkCleanup 验证惰性清理：超过保留期（30 天）的记录被删除，新记录保留。
func TestAuditSinkCleanup(t *testing.T) {
	Convey("Test configsync cleanup", t, func() {
		db := testdb.Core(t)
		sink := NewAuditSink(db)

		expired := core.ConfigChangeEvent{
			Scope:      string(hotsync.ScopeAI),
			TenantName: "tenant-a",
			Revision:   1,
			Source:     "web-1",
			Role:       "web",
			OccurredAt: time.Now().Add(-40 * 24 * time.Hour),
		}
		retained := core.ConfigChangeEvent{
			Scope:      string(hotsync.ScopeAI),
			TenantName: "tenant-b",
			Revision:   2,
			Source:     "web-1",
			Role:       "web",
			OccurredAt: time.Now().Add(-time.Hour),
		}
		So(db.Create(&expired).Error, ShouldBeNil)
		So(db.Create(&retained).Error, ShouldBeNil)

		So(sink.cleanup(context.Background()), ShouldBeNil)

		var kept []core.ConfigChangeEvent
		So(db.Where("scope = ?", string(hotsync.ScopeAI)).Find(&kept).Error, ShouldBeNil)
		So(kept, ShouldHaveLength, 1)
		So(kept[0].ID, ShouldEqual, retained.ID)
		So(kept[0].TenantName, ShouldEqual, "tenant-b")
	})
}
