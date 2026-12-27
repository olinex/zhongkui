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
	"zhongkuisec.com/zhongkui/internal/models/network"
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

// TestEventDetectHandler_LoadRules 验证按规则加载：只取启用规则下的启用条件，
// 规则主体与规则头取自规则，条件只携带自身字段。
func TestEventDetectHandler_LoadRules(t *testing.T) {
	Convey("Test EventDetectHandler LoadRules", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		db := testdb.Core(t)

		// 启用规则：含 1 个启用条件 + 1 个禁用条件
		enabledRule := &tag.TagEventRule{
			TenantName:      "default",
			Name:            "enabled-rule",
			Enabled:         true,
			MatchAll:        true,
			SuppressWindow:  serializer.DurationNS(time.Hour),
			Model:           models.TaggableModelKeyHttpTransport,
			Dimension:       models.DimensionFPTcpClientSig,
			SubdivideUserID: true,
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

		// 禁用规则：含 1 个启用条件（因规则禁用不应加载）；主体与启用规则不同以满足主体唯一索引
		disabledRule := &tag.TagEventRule{
			TenantName: "default",
			Name:       "disabled-rule",
			Enabled:    false,
			Model:      models.TaggableModelKeyHttpTransport,
			Dimension:  models.DimensionAPI,
		}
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
		rules, err := handler.loadRules(context.Background())
		So(err, ShouldBeNil)
		// 禁用规则与禁用条件都不参与：只剩启用规则及其唯一启用条件
		So(rules, ShouldHaveLength, 1)
		So(rules[0].RuleID, ShouldEqual, enabledRule.ID)
		So(rules[0].RuleName, ShouldEqual, "enabled-rule")
		So(rules[0].Tenant, ShouldEqual, "default")
		So(rules[0].MatchAll, ShouldBeTrue)
		So(rules[0].SuppressWindow, ShouldEqual, serializer.DurationNS(time.Hour))
		// 主体来自规则：条件不再携带主体字段
		So(rules[0].Subject.Model, ShouldEqual, models.TaggableModelKeyHttpTransport)
		So(rules[0].Subject.Dimension, ShouldEqual, models.DimensionFPTcpClientSig)
		So(rules[0].Subject.Item, ShouldEqual, "")
		So(rules[0].Subject.SubdivideUserID, ShouldBeTrue)
		So(rules[0].Subject.SubdivideClientID, ShouldBeFalse)
		So(rules[0].Conditions, ShouldHaveLength, 1)
		So(rules[0].Conditions[0].ConditionID, ShouldEqual, enabledCond.ID)
		So(rules[0].Conditions[0].ConditionName, ShouldEqual, "enabled-cond")
		So(rules[0].Conditions[0].Expression, ShouldEqual, "A AND B")
		So(rules[0].Conditions[0].Window, ShouldEqual, serializer.DurationNS(5*time.Minute))
		So(rules[0].Conditions[0].Threshold, ShouldEqual, 3)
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
		// 种入规则行以满足 tag_event_records.rule_id 外键约束，事件引用其真实 ID；
		// 规则即主体，两条规则的主体必须不同以满足同租户主体唯一索引
		ruleA := &tag.TagEventRule{
			TenantName: "default",
			Name:       "rule-a",
			Enabled:    true,
			Model:      models.TaggableModelKeyHttpTransport,
			Dimension:  models.DimensionFPTcpClientSig,
		}
		So(db.Create(ruleA).Error, ShouldBeNil)
		ruleB := &tag.TagEventRule{
			TenantName:        "default",
			Name:              "rule-b",
			Enabled:           true,
			Model:             models.TaggableModelKeyHttpTransport,
			Dimension:         models.DimensionAPI,
			SubdivideClientID: true,
			SubdivideUserID:   true,
		}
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
					{ConditionID: 1, ConditionName: "cond-1", Model: hitModelTypeKey, Dimension: models.DimensionFPTcpClientSig, Item: "sig-a", ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous, Count: 5, Threshold: 3, Window: serializer.DurationNS(5 * time.Minute), IDs: serializer.HexUUIDs{u1, u2}},
				},
			},
			{
				Tenant: "default", RuleID: ruleB.ID, RuleName: "rule-b", MatchAll: true,
				DetectedAt: detectedAt.Add(time.Minute),
				Hits: []tagengine.TagEventRecordHit{
					{ConditionID: 2, ConditionName: "cond-2", Model: hitModelTypeKey, Dimension: models.DimensionAPI, Item: "GET /users/<int>", ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous, Count: 8, Threshold: 4, Window: serializer.DurationNS(10 * time.Minute)},
					{ConditionID: 3, ConditionName: "cond-3", Model: hitModelTypeKey, Dimension: models.DimensionAPI, Item: "GET /users/<int>", ClientID: "client-a", UserID: "user-a", Count: 1, Threshold: 1, Window: serializer.DurationNS(5 * time.Minute)},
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
			So(string(hits[0].Model), ShouldEqual, hitModelTypeKey)
			So(hits[0].Count, ShouldEqual, uint64(5))
			So(hits[0].Threshold, ShouldEqual, 3)
			So(hits[0].Window, ShouldEqual, serializer.DurationNS(5*time.Minute))
			// IDs 经 JSONB 序列化落库后读回，与 DTO 命中 IDs 一致
			So(hits[0].IDs, ShouldResemble, serializer.HexUUIDs{u1, u2})
			// 未细分的命中明细标识落库为匿名值，列恒非空
			So(hits[0].ClientID, ShouldEqual, network.IdentityAnonymous)
			So(hits[0].UserID, ShouldEqual, network.IdentityAnonymous)

			So(hits[1].TagEventRecordID, ShouldEqual, rowsID(db, 2))
			So(hits[1].ConditionID, ShouldEqual, uint(2))
			// 同一事件的命中明细共享规则主体快照
			So(hits[1].Model, ShouldEqual, models.TaggableModelKey(hitModelTypeKey))
			So(hits[1].Dimension, ShouldEqual, models.DimensionAPI)
			So(hits[1].Item, ShouldEqual, "GET /users/<int>")
			// 未携带 IDs 的命中落库读回为空
			So(hits[1].IDs, ShouldBeEmpty)

			So(hits[2].TagEventRecordID, ShouldEqual, rowsID(db, 2))
			So(hits[2].ConditionID, ShouldEqual, uint(3))
			So(hits[2].Model, ShouldEqual, models.TaggableModelKey(hitModelTypeKey))
			So(hits[2].Dimension, ShouldEqual, models.DimensionAPI)
			// 细分命中的标识透传
			So(hits[2].ClientID, ShouldEqual, "client-a")
			So(hits[2].UserID, ShouldEqual, "user-a")
		})
	})
}

// TestEventDetectHandler_DetectSubject 端到端验证检测任务在「规则即主体」上的行为：
// 同一主体实例命中的多个条件汇总为一条事件、match_all 未满足时不落库、命中明细写入规则主体快照、
// 不同主体实例得到不同抑制指纹。
func TestEventDetectHandler_DetectSubject(t *testing.T) {
	Convey("Test EventDetectHandler detect on rule subject", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		db := testdb.Core(t)
		rawDB := testdb.Raw(t)
		// 每个叶子外层体重建各自事务，叶子末尾回滚释放行锁
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})

		// 规则一：任一条件命中即触发，按客户端标识细分实例
		ruleAny := &tag.TagEventRule{
			TenantName:        "default",
			Name:              "any-rule",
			Enabled:           true,
			MatchAll:          false,
			Model:             models.TaggableModelKeyHttpTransport,
			Dimension:         models.DimensionFPTcpClientSig,
			SubdivideClientID: true,
		}
		So(db.Create(ruleAny).Error, ShouldBeNil)
		condA := &tag.TagEventCondition{
			TagEventRuleID: ruleAny.ID,
			Name:           "cond-a",
			Window:         serializer.DurationNS(30 * time.Minute),
			Threshold:      1,
			Expression:     "A",
			Enabled:        true,
		}
		So(db.Create(condA).Error, ShouldBeNil)
		condB := &tag.TagEventCondition{
			TagEventRuleID: ruleAny.ID,
			Name:           "cond-b",
			Window:         serializer.DurationNS(30 * time.Minute),
			Threshold:      1,
			Expression:     "B",
			Enabled:        true,
		}
		So(db.Create(condB).Error, ShouldBeNil)

		// 规则二：要求全部条件命中；主体仅细分开关不同（同租户主体唯一索引要求主体互不相同）
		ruleAll := &tag.TagEventRule{
			TenantName:      "default",
			Name:            "all-rule",
			Enabled:         true,
			MatchAll:        true,
			Model:           models.TaggableModelKeyHttpTransport,
			Dimension:       models.DimensionFPTcpClientSig,
			SubdivideUserID: true,
		}
		So(db.Create(ruleAll).Error, ShouldBeNil)
		So(db.Create(&tag.TagEventCondition{
			TagEventRuleID: ruleAll.ID,
			Name:           "cond-all-a",
			Window:         serializer.DurationNS(30 * time.Minute),
			Threshold:      1,
			Expression:     "A",
			Enabled:        true,
		}).Error, ShouldBeNil)
		So(db.Create(&tag.TagEventCondition{
			TagEventRuleID: ruleAll.ID,
			Name:           "cond-all-b",
			Window:         serializer.DurationNS(30 * time.Minute),
			Threshold:      5,
			Expression:     "B",
			Enabled:        true,
		}).Error, ShouldBeNil)

		now := time.Now().UTC().Truncate(time.Minute)
		minute := now.Add(-time.Minute)
		// 按（客户端标识, 标签组合）落聚合行：c1 两个条件均达阈值，c2 只有条件 A 达阈值
		seed := func(clientID string, tags []string, cnt uint) {
			row := &tag.TagSumming{
				Tenant:    "default",
				Minute:    minute,
				Model:     models.TaggableModelKeyHttpTransport,
				Dimension: models.DimensionFPTcpClientSig,
				Item:      "sig-a",
				ClientID:  clientID,
				UserID:    network.IdentityAnonymous,
				Cnt:       cnt,
			}
			row.Tags = tags
			So(rawDB.Create(row).Error, ShouldBeNil)
		}
		seed("c1", []string{"A"}, 3)
		seed("c1", []string{"B"}, 3)
		seed("c2", []string{"A"}, 3)
		seed("c2", []string{"B"}, 1)

		handler := &EventDetectHandler{coreDB: db, rawDB: rawDB, logger: logger}
		So(handler.Do(context.Background(), newDetectTask(t, now)), ShouldBeNil)

		var records []*tag.TagEventRecord
		So(db.Preload("Hits").Order("id ASC").Find(&records).Error, ShouldBeNil)
		// 仅规则一的两个主体实例落库：规则二 match_all 下同一实例的条件 B 未达阈值，不生成残缺事件
		So(records, ShouldHaveLength, 2)
		So(records[0].RuleID, ShouldEqual, ruleAny.ID)
		So(records[1].RuleID, ShouldEqual, ruleAny.ID)
		So(records[0].Status, ShouldEqual, models.EventStatusPending)
		So(records[1].Status, ShouldEqual, models.EventStatusPending)
		// 不同主体实例的抑制指纹不同
		So(records[0].DedupKey, ShouldNotEqual, records[1].DedupKey)

		hitsByClient := make(map[string][]tag.TagEventRecordHit, len(records))
		for _, record := range records {
			So(record.Hits, ShouldNotBeEmpty)
			hitsByClient[record.Hits[0].ClientID] = record.Hits
		}
		So(hitsByClient, ShouldHaveLength, 2)
		// c1 实例同时命中条件 A 与 B，汇总为一条事件的两条命中明细
		So(hitsByClient["c1"], ShouldHaveLength, 2)
		So(hitsByClient["c2"], ShouldHaveLength, 1)
		for clientID, hits := range hitsByClient {
			for _, hit := range hits {
				// 命中明细写入规则主体快照；item 取自命中分组（主体 item 为空表示维度值不限）
				So(string(hit.Model), ShouldEqual, string(models.TaggableModelKeyHttpTransport))
				So(hit.Dimension, ShouldEqual, models.DimensionFPTcpClientSig)
				So(hit.Item, ShouldEqual, "sig-a")
				// 未参与细分的标识轴归一为匿名标识
				So(hit.UserID, ShouldEqual, network.IdentityAnonymous)
				So(hit.ClientID, ShouldEqual, clientID)
			}
		}
		c1Hits := hitsByClient["c1"]
		So(c1Hits[0].ConditionID, ShouldEqual, condA.ID)
		So(c1Hits[0].Count, ShouldEqual, uint64(3))
		So(c1Hits[1].ConditionID, ShouldEqual, condB.ID)
		So(c1Hits[1].Count, ShouldEqual, uint64(3))
		So(hitsByClient["c2"][0].ConditionID, ShouldEqual, condA.ID)
	})
}

// rowsID 查询 tag_event_records 第 n 行（按 id 升序）的主键。
func rowsID(db *database.DB, n int) uint {
	var id uint
	So(db.Model(&tag.TagEventRecord{}).Order("id ASC").Offset(n-1).Limit(1).Pluck("id", &id).Error, ShouldBeNil)
	return id
}
