package tag_event

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// cleanupStubTask 实现 etl.Task 的最小桩，用于向清理处理器注入指定载荷。
type cleanupStubTask struct {
	payload []byte
}

// Type 返回清理任务类型标识。
func (t cleanupStubTask) Type() string { return jobs.TagEventCleanup }

// Payload 返回清理任务载荷。
func (t cleanupStubTask) Payload() []byte { return t.payload }

// TestParseCleanupRetention 验证保留期解析：default 标签兜底与 binding 正值校验。
func TestParseCleanupRetention(t *testing.T) {
	Convey("Test ParseCleanupRetention", t, func() {
		Convey("空载荷使用 default 标签的 7 天", func() {
			got, err := parseCleanupRetention(nil)
			So(err, ShouldBeNil)
			So(got, ShouldResemble, 7*24*time.Hour)
		})

		Convey("载荷缺失保留期时使用 default 标签", func() {
			got, err := parseCleanupRetention([]byte(`{}`))
			So(err, ShouldBeNil)
			So(got, ShouldResemble, 7*24*time.Hour)
		})

		Convey("零或负保留期触发 binding 校验错误", func() {
			_, err := parseCleanupRetention([]byte(`{"retention":"0s"}`))
			So(err, ShouldNotBeNil)

			_, err = parseCleanupRetention([]byte(`{"retention":"-1h"}`))
			So(err, ShouldNotBeNil)
		})

		Convey("顶层指定保留期时生效", func() {
			got, err := parseCleanupRetention([]byte(`{"retention":"48h"}`))
			So(err, ShouldBeNil)
			So(got, ShouldResemble, 48*time.Hour)
		})
	})
}

// newCleanupHit 构造一条命中明细：填齐 model / dimension / count / threshold / window 等非空列
// 以满足 tag_event_record_hits 的 NOT NULL 与 CHECK 约束。
func newCleanupHit(recordID uint) *tag.TagEventRecordHit {
	return &tag.TagEventRecordHit{
		TagEventRecordID: recordID,
		ConditionID:      1,
		ConditionName:    "cleanup-cond",
		Model:            models.TaggableModelKeyHttpTransport,
		Dimension:        models.DimensionFPTcpClientSig,
		Count:            1,
		Threshold:        1,
		Window:           serializer.DurationNS(time.Minute),
	}
}

// TestEventCleanupHandler 验证清理仅删除超过保留期的 suppressed 事件，alerting/closed/近期 suppressed 均保留，
// 且被删事件的命中明细经数据库外键级联删除。
func TestEventCleanupHandler(t *testing.T) {
	Convey("Test EventCleanupHandler", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		db := createTagEventStoreTestDB(t)
		// 事件记录对 rule_id 有级联外键约束，需先创建一条真实规则作为父行。
		ruleID := insertSuppressRule(db, time.Hour)

		// 超过默认保留期（7 天）的 suppressed 事件：应删除
		oldSuppressedID := insertEvent(db, newEvent(ruleID, "Kold", models.EventStatusSuppressed))
		setEventDetectedAt(db, oldSuppressedID, time.Now().Add(-8*24*time.Hour))
		So(db.Create(newCleanupHit(oldSuppressedID)).Error, ShouldBeNil)

		// 保留期内的 suppressed 事件：应保留
		recentSuppressedID := insertEvent(db, newEvent(ruleID, "Krecent", models.EventStatusSuppressed))
		setEventDetectedAt(db, recentSuppressedID, time.Now().Add(-1*24*time.Hour))
		So(db.Create(newCleanupHit(recentSuppressedID)).Error, ShouldBeNil)

		// 告警中 / 已关闭（已通知历史）事件：应保留
		alertID := insertEvent(db, newEvent(ruleID, "Ka", models.EventStatusAlerting))
		closedID := insertEvent(db, newEvent(ruleID, "Kc", models.EventStatusClosed))

		handler := &EventCleanupHandler{coreDB: db, logger: logger}
		So(handler.Do(context.Background(), cleanupStubTask{}), ShouldBeNil)

		So(eventStatus(db, oldSuppressedID), ShouldBeEmpty)
		So(eventStatus(db, recentSuppressedID), ShouldEqual, models.EventStatusSuppressed)
		So(eventStatus(db, alertID), ShouldEqual, models.EventStatusAlerting)
		So(eventStatus(db, closedID), ShouldEqual, models.EventStatusClosed)

		// 被删事件的命中明细应级联删除
		var hitCount int64
		So(db.Model(&tag.TagEventRecordHit{}).Where("tag_event_record_id = ?", oldSuppressedID).Count(&hitCount).Error, ShouldBeNil)
		So(hitCount, ShouldEqual, 0)
	})
}
