package tag_event

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// fakeEnqueuer 实现 eventEnqueuer 接口，追加记录投递的任务供断言使用。
type fakeEnqueuer struct {
	tasks []*asynq.Task
}

// EnqueueContext 记录投递的任务并返回固定 TaskInfo。
func (f *fakeEnqueuer) EnqueueContext(_ context.Context, task *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	f.tasks = append(f.tasks, task)
	return &asynq.TaskInfo{ID: "test"}, nil
}

// TestParseCursorTaskPayload 验证从任务载荷解析游标时间点与固定参数。
func TestParseCursorTaskPayload(t *testing.T) {
	Convey("Test ParseCursorTaskPayload", t, func() {
		trigger := time.Date(2026, 8, 11, 9, 5, 0, 0, time.UTC)
		raw, err := json.Marshal(pipeline.CursorTaskPayload{TriggerAt: trigger, Payload: map[string]any{"region": "cn"}})
		So(err, ShouldBeNil)

		Convey("游标载荷：返回 TriggerAt 与 Payload", func() {
			triggerAt, payload, err := pipeline.ParseCursorTaskPayload(raw)
			So(err, ShouldBeNil)
			So(triggerAt.Equal(trigger), ShouldBeTrue)
			So(payload["region"], ShouldEqual, "cn")
		})

		Convey("空载荷：返回错误", func() {
			_, _, err := pipeline.ParseCursorTaskPayload(nil)
			So(err, ShouldNotBeNil)
		})

		Convey("非法 JSON 载荷：返回错误", func() {
			_, _, err := pipeline.ParseCursorTaskPayload([]byte("not-json"))
			So(err, ShouldNotBeNil)
		})

		Convey("缺失 triggerAt：解析成功但为零值（由处理器拒绝）", func() {
			triggerAt, _, err := pipeline.ParseCursorTaskPayload([]byte(`{"cronSpec":"* * * * *","enabled":true}`))
			So(err, ShouldBeNil)
			So(triggerAt.IsZero(), ShouldBeTrue)
		})
	})
}

// TestEventDetectHandler_LoadConditions 验证仅加载启用规则下的启用条件。
func TestEventDetectHandler_LoadConditions(t *testing.T) {
	Convey("Test EventDetectHandler LoadConditions", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		db := testdb.Core(t)

		// 启用规则：含 1 个启用条件 + 1 个禁用条件
		enabledRule := &tag.TagEventRule{
			TenantName:     "default",
			Name:           "enabled-rule",
			Enabled:        true,
			SuppressWindow: serializer.DurationNS(time.Hour),
		}
		So(db.Create(enabledRule).Error, ShouldBeNil)
		enabledCond := &tag.TagEventCondition{
			TagEventRuleID: enabledRule.ID,
			Name:           "enabled-cond",
			Window:         serializer.DurationNS(5 * time.Minute),
			Threshold:      3,
			Expression:     "A AND B",
			Enabled:        true,
		}
		So(db.Create(enabledCond).Error, ShouldBeNil)
		So(db.Create(&tag.TagEventCondition{
			TagEventRuleID: enabledRule.ID,
			Name:           "disabled-cond",
			Window:         serializer.DurationNS(5 * time.Minute),
			Threshold:      3,
			Expression:     "A",
			Enabled:        false,
		}).Error, ShouldBeNil)

		// 禁用规则：含 1 个启用条件（因规则禁用不应加载）
		disabledRule := &tag.TagEventRule{TenantName: "default", Name: "disabled-rule", Enabled: false}
		So(db.Create(disabledRule).Error, ShouldBeNil)
		So(db.Create(&tag.TagEventCondition{
			TagEventRuleID: disabledRule.ID,
			Name:           "orphan-enabled-cond",
			Window:         serializer.DurationNS(5 * time.Minute),
			Threshold:      3,
			Expression:     "B",
			Enabled:        true,
		}).Error, ShouldBeNil)

		handler := &EventDetectHandler{coreDB: db, logger: logger}
		conds, err := handler.loadConditions(context.Background())
		So(err, ShouldBeNil)
		So(conds, ShouldHaveLength, 1)
		So(conds[0].ConditionID, ShouldEqual, enabledCond.ID)
		So(conds[0].RuleID, ShouldEqual, enabledRule.ID)
		So(conds[0].RuleName, ShouldEqual, "enabled-rule")
		So(conds[0].Tenant, ShouldEqual, "default")
		So(conds[0].Expression, ShouldEqual, "A AND B")
		So(conds[0].SuppressWindow, ShouldEqual, serializer.DurationNS(time.Hour))
	})
}

// TestEventDetectHandler_PersistEvents 验证检测命中事件批量入库：事件状态固定 pending、
// dedup_key 等于 DedupKey(ev)、detected_at 透传，命中明细与所属事件正确关联。
func TestEventDetectHandler_PersistEvents(t *testing.T) {
	Convey("Test EventDetectHandler persistEvents", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		db := createTagEventStoreTestDB(t)
		// 每个叶子外层体重建各自事务（含规则、事件与命中明细），叶子末尾回滚释放行锁，
		// 避免 goconvey 多叶子在 PostgreSQL 下事务重叠持有行锁导致挂死。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		// 种入规则行以满足 tag_event_records.rule_id 外键约束，事件引用其真实 ID
		ruleA := &tag.TagEventRule{TenantName: "default", Name: "rule-a", Enabled: true}
		So(db.Create(ruleA).Error, ShouldBeNil)
		ruleB := &tag.TagEventRule{TenantName: "default", Name: "rule-b", Enabled: true}
		So(db.Create(ruleB).Error, ShouldBeNil)
		// 构造不含 client 的处理器：编译期即证明检测处理器不具备任何任务投递能力
		handler := &EventDetectHandler{coreDB: db, logger: logger}

		detectedAt := time.Date(2026, 8, 11, 9, 5, 0, 0, time.UTC)
		u1 := serializer.MustHexUUIDv4FromString("11111111-2222-3333-4444-555555555555")
		u2 := serializer.MustHexUUIDv4FromString("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
		// hitModelTypeKey 命中明细携带的完整类型键（数据库存储语义），
		// 验证 toEventModel 原样透传、不做短键收敛。
		const hitModelTypeKey = "zhongkuisec.com/zhongkui/internal/models/network.HttpTransport"
		events := []*tagengine.TagEventRecord{
			{
				Tenant: "default", RuleID: ruleA.ID, RuleName: "rule-a", MatchAll: false,
				DetectedAt: detectedAt,
				Hits: []tagengine.TagEventRecordHit{
					{ConditionID: 1, ConditionName: "cond-1", Model: hitModelTypeKey, Dimension: "d1", Item: "i1", Count: 5, Threshold: 3, Window: serializer.DurationNS(5 * time.Minute), IDs: serializer.HexUUIDs{u1, u2}},
				},
			},
			{
				Tenant: "default", RuleID: ruleB.ID, RuleName: "rule-b", MatchAll: true,
				DetectedAt: detectedAt.Add(time.Minute),
				Hits: []tagengine.TagEventRecordHit{
					{ConditionID: 2, ConditionName: "cond-2", Model: "m2", Dimension: "d2", Item: "i2", Count: 8, Threshold: 4, Window: serializer.DurationNS(10 * time.Minute)},
					{ConditionID: 3, ConditionName: "cond-3", Model: "m3", Dimension: "d3", Item: "i3", Count: 1, Threshold: 1, Window: serializer.DurationNS(5 * time.Minute)},
				},
			},
		}

		So(handler.persistEvents(context.Background(), events), ShouldBeNil)

		Convey("tag_event_records 新增 2 行：pending、dedup_key 正确、detected_at 透传", func() {
			var rows []*tag.TagEventRecord
			So(db.Order("id ASC").Find(&rows).Error, ShouldBeNil)
			So(rows, ShouldHaveLength, 2)
			for i, ev := range events {
				So(rows[i].TenantName, ShouldEqual, ev.Tenant)
				So(rows[i].RuleID, ShouldEqual, ev.RuleID)
				So(rows[i].RuleName, ShouldEqual, ev.RuleName)
				So(rows[i].MatchAll, ShouldEqual, ev.MatchAll)
				So(rows[i].Status, ShouldEqual, models.EventStatusPending)
				So(rows[i].DedupKey, ShouldNotBeEmpty)
				So(rows[i].DedupKey, ShouldEqual, DedupKey(ev))
				So(rows[i].DetectedAt.Equal(ev.DetectedAt), ShouldBeTrue)
			}
		})

		Convey("tag_event_record_hits 新增对应明细行且 TagEventRecordID 关联正确", func() {
			var hits []*tag.TagEventRecordHit
			So(db.Order("id ASC").Find(&hits).Error, ShouldBeNil)
			So(hits, ShouldHaveLength, 3)

			So(hits[0].TagEventRecordID, ShouldEqual, rowsID(db, 1))
			So(hits[0].ConditionID, ShouldEqual, uint(1))
			So(hits[0].ConditionName, ShouldEqual, "cond-1")
			// Model 原样落库完整类型键（value），不做短键收敛
			So(hits[0].Model, ShouldEqual, hitModelTypeKey)
			So(hits[0].Count, ShouldEqual, uint64(5))
			So(hits[0].Threshold, ShouldEqual, 3)
			So(hits[0].Window, ShouldEqual, serializer.DurationNS(5*time.Minute))
			// IDs 经 JSONB 序列化落库后读回，与 DTO 命中 IDs 一致
			So(hits[0].IDs, ShouldResemble, serializer.HexUUIDs{u1, u2})

			So(hits[1].TagEventRecordID, ShouldEqual, rowsID(db, 2))
			So(hits[1].ConditionID, ShouldEqual, uint(2))
			So(hits[1].Model, ShouldEqual, "m2")
			// 未携带 IDs 的命中落库读回为空
			So(hits[1].IDs, ShouldBeEmpty)

			So(hits[2].TagEventRecordID, ShouldEqual, rowsID(db, 2))
			So(hits[2].ConditionID, ShouldEqual, uint(3))
			So(hits[2].Model, ShouldEqual, "m3")
		})
	})
}

// rowsID 查询 tag_event_records 第 n 行（按 id 升序）的主键。
func rowsID(db *database.DB, n int) uint {
	var id uint
	So(db.Model(&tag.TagEventRecord{}).Order("id ASC").Offset(n-1).Limit(1).Pluck("id", &id).Error, ShouldBeNil)
	return id
}
