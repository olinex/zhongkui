package tagengine

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestTranslateExpression 表驱动验证标签组合表达式翻译为 clause 表达式树的渲染结果与参数顺序。
func TestTranslateExpression(t *testing.T) {
	Convey("Test TranslateExpression", t, func() {
		db := testdb.Core(t)
		testCases := []struct {
			name      string
			expr      string
			predicate string
			args      []string
			valid     bool
		}{
			{name: "单个标签", expr: "A", predicate: "has(tags, ?)", args: []string{"A"}, valid: true},
			{name: "AND 组合", expr: "A AND B", predicate: "(has(tags, ?) AND has(tags, ?))", args: []string{"A", "B"}, valid: true},
			{name: "NOT 单标签", expr: "NOT A", predicate: "NOT has(tags, ?)", args: []string{"A"}, valid: true},
			{name: "OR 组合", expr: "A OR B", predicate: "(has(tags, ?) OR has(tags, ?))", args: []string{"A", "B"}, valid: true},
			{name: "括号与 AND", expr: "(A OR B) AND C", predicate: "((has(tags, ?) OR has(tags, ?)) AND has(tags, ?))", args: []string{"A", "B", "C"}, valid: true},
			{name: "NOT 括号", expr: "NOT (A AND B)", predicate: "NOT (has(tags, ?) AND has(tags, ?))", args: []string{"A", "B"}, valid: true},
			{name: "非法表达式", expr: "A AND", valid: false},
		}
		for _, tc := range testCases {
			Convey(tc.name, func() {
				expr, err := TranslateExpression(tc.expr)
				if tc.valid {
					So(err, ShouldBeNil)
					So(expr, ShouldNotBeNil)
					predicate, vars := renderClause(db, expr)
					So(normalizePlaceholders(predicate), ShouldEqual, tc.predicate)
					args := make([]any, len(tc.args))
					for i, a := range tc.args {
						args[i] = a
					}
					So(vars, ShouldResemble, args)
				} else {
					So(err, ShouldNotBeNil)
				}
			})
		}
	})
}

// renderClause 在 DryRun 会话中渲染 clause.Expression 为 SQL 片段并收集绑定参数，供测试断言使用。
func renderClause(db *gorm.DB, e clause.Expression) (string, []any) {
	stmt := db.Session(&gorm.Session{DryRun: true}).Statement
	stmt.SQL.Reset()
	stmt.Vars = nil
	e.Build(stmt)
	return stmt.SQL.String(), stmt.Vars
}

// normalizePlaceholders 将 SQL 中的数据库占位符统一为 '?'。
// PostgreSQL 驱动的 gorm 会渲染成 $N 形式的占位符（如 $1、$5），而 SQLite/MySQL 渲染为 '?'，
// 该函数在断言前归一化，使 SQL 片段断言不受所在测试库方言影响。
func normalizePlaceholders(sql string) string {
	return regexp.MustCompile(`\$\d+`).ReplaceAllString(sql, "?")
}

// newTestCondition 构造一条只含自身字段的检测条件。
func newTestCondition(id uint, name string) DetectionCondition {
	return DetectionCondition{
		ConditionID:   id,
		ConditionName: name,
		Window:        serializer.DurationNS(5 * time.Minute),
		Threshold:     3,
		Expression:    "A",
	}
}

// newTestRule 构造一条带主体的检测规则：主体由规则承载，条件只描述判定口径。
func newTestRule(id uint, name string, matchAll bool, subject DetectionSubject, conds ...DetectionCondition) DetectionRule {
	return DetectionRule{
		Tenant:     "default",
		RuleID:     id,
		RuleName:   name,
		MatchAll:   matchAll,
		Subject:    subject,
		Conditions: conds,
	}
}

// TestBuildDetectionQuery 验证以规则为单位组装的 UNION ALL 查询与参数顺序。
func TestBuildDetectionQuery(t *testing.T) {
	Convey("Test BuildDetectionQuery", t, func() {
		db := testdb.Core(t)
		now := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
		window := serializer.DurationNS(5 * time.Minute)
		windowStart := database.ToUTCDatetime64(now.Add(-window.Std()), 6)
		windowEnd := database.ToUTCDatetime64(now, 6)

		Convey("单条件生成单个 SELECT 分支，主体过滤取自规则", func() {
			rules := []DetectionRule{{
				Tenant:   "default",
				RuleID:   10,
				RuleName: "rule-a",
				Subject: DetectionSubject{
					Model:     models.TaggableModelKeyHttpTransport,
					Dimension: models.DimensionAPI,
				},
				Conditions: []DetectionCondition{{
					ConditionID: 1,
					Window:      window,
					Threshold:   3,
					Expression:  "A AND B",
				}},
			}}
			query, args, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(query, ShouldNotContainSubstring, "UNION ALL")
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"SELECT ? AS condition_id, tenant, model, dimension, item, SUM(cnt) AS total, arrayDistinct(arrayFlatten(groupArray(ids))) AS ids")
			// 阈值判定不下推到 SQL：低于阈值的分组同样回传，由 GroupEvents 过滤
			So(normalizePlaceholders(query), ShouldContainSubstring, "GROUP BY tenant, model, dimension, item HAVING SUM(cnt) > 0")
			// 未开启细分：SELECT 与 GROUP BY 不出现标识列
			So(query, ShouldNotContainSubstring, "client_id")
			So(query, ShouldNotContainSubstring, "user_id")
			// 主体 item 为空表示维度值不限，不附加 item 过滤
			So(normalizePlaceholders(query), ShouldContainSubstring, " AND model = ?")
			So(normalizePlaceholders(query), ShouldContainSubstring, " AND dimension = ?")
			So(normalizePlaceholders(query), ShouldNotContainSubstring, " AND item = ?")
			So(args, ShouldResemble, []any{
				uint(1),
				"default",
				windowStart,
				windowEnd,
				"A",
				"B",
				models.TaggableModelKeyHttpTransport,
				models.DimensionAPI,
			})
		})

		Convey("主体 item 非空时附加 item 等值过滤", func() {
			rules := []DetectionRule{{
				Tenant: "default",
				Subject: DetectionSubject{
					Model:     models.TaggableModelKeyHttpTransport,
					Dimension: models.DimensionAPI,
					Item:      "GET /login",
				},
				Conditions: []DetectionCondition{{ConditionID: 7, Window: window, Threshold: 3, Expression: "A"}},
			}}
			query, args, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(normalizePlaceholders(query), ShouldContainSubstring, " AND item = ?")
			So(args, ShouldResemble, []any{
				uint(7),
				"default",
				windowStart,
				windowEnd,
				"A",
				models.TaggableModelKeyHttpTransport,
				models.DimensionAPI,
				"GET /login",
			})
		})

		Convey("主体模型与维度为空时不附加等值过滤", func() {
			rules := []DetectionRule{{
				Tenant:     "default",
				Conditions: []DetectionCondition{{ConditionID: 1, Window: window, Threshold: 3, Expression: "A"}},
			}}
			query, _, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(normalizePlaceholders(query), ShouldNotContainSubstring, " AND model = ?")
			So(normalizePlaceholders(query), ShouldNotContainSubstring, " AND dimension = ?")
			So(normalizePlaceholders(query), ShouldNotContainSubstring, " AND item = ?")
		})

		Convey("主体开启客户端标识细分：SELECT 与 GROUP BY 增加 client_id 且仅该列", func() {
			rules := []DetectionRule{{
				Tenant:  "default",
				Subject: DetectionSubject{Model: models.TaggableModelKeyHttpTransport, SubdivideClientID: true},
				Conditions: []DetectionCondition{
					{ConditionID: 1, Window: window, Threshold: 3, Expression: "A"},
				},
			}}
			query, _, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"SELECT ? AS condition_id, tenant, model, dimension, item, client_id, SUM(cnt) AS total")
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"GROUP BY tenant, model, dimension, item, client_id HAVING SUM(cnt) > 0")
			So(query, ShouldNotContainSubstring, "user_id")
		})

		Convey("主体同时开启两个细分开关：SELECT 与 GROUP BY 依次增加 client_id 与 user_id", func() {
			rules := []DetectionRule{{
				Tenant: "default",
				Subject: DetectionSubject{
					Model:             models.TaggableModelKeyHttpTransport,
					SubdivideClientID: true,
					SubdivideUserID:   true,
				},
				Conditions: []DetectionCondition{{ConditionID: 1, Window: window, Threshold: 3, Expression: "A"}},
			}}
			query, _, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"SELECT ? AS condition_id, tenant, model, dimension, item, client_id, user_id, SUM(cnt) AS total")
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"GROUP BY tenant, model, dimension, item, client_id, user_id HAVING SUM(cnt) > 0")
		})

		Convey("同一规则的多条件共用一个主体，各自生成分支", func() {
			rules := []DetectionRule{{
				Tenant:     "default",
				RuleID:     10,
				Subject:    DetectionSubject{Model: models.TaggableModelKeyHttpTransport, Dimension: models.DimensionAPI},
				Conditions: []DetectionCondition{newTestCondition(1, "cond1"), newTestCondition(2, "cond2")},
			}}
			query, _, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(query, ShouldContainSubstring, "UNION ALL")
			So(strings.Count(normalizePlaceholders(query), "SELECT ? AS condition_id"), ShouldEqual, 2)
			// 两个分支的模型过滤都来自规则主体
			So(strings.Count(normalizePlaceholders(query), " AND model = ?"), ShouldEqual, 2)
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"GROUP BY tenant, model, dimension, item HAVING SUM(cnt) > 0")
		})

		Convey("多条规则各按自身主体拼装分支", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, DetectionSubject{Model: models.TaggableModelKeyHttpTransport},
					newTestCondition(1, "cond1")),
				newTestRule(20, "rule-b", false, DetectionSubject{Model: models.TaggableModelKeyHttpTransport, SubdivideUserID: true},
					newTestCondition(2, "cond2")),
			}
			query, _, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"GROUP BY tenant, model, dimension, item HAVING SUM(cnt) > 0")
			So(normalizePlaceholders(query), ShouldContainSubstring,
				"GROUP BY tenant, model, dimension, item, user_id HAVING SUM(cnt) > 0")
		})

		Convey("非法表达式条件被跳过，全部非法时返回错误", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, DetectionSubject{}, newTestCondition(1, "cond1")),
			}
			rules[0].Conditions = append(rules[0].Conditions, DetectionCondition{
				ConditionID: 2, Window: window, Threshold: 3, Expression: "A AND",
			})
			query, _, err := BuildDetectionQuery(db, rules, now)
			So(err, ShouldBeNil)
			So(strings.Count(normalizePlaceholders(query), "SELECT ? AS condition_id"), ShouldEqual, 1)

			allInvalid := []DetectionRule{
				newTestRule(30, "rule-c", false, DetectionSubject{}, DetectionCondition{
					ConditionID: 3, Window: window, Threshold: 3, Expression: "A AND",
				}),
			}
			_, _, err = BuildDetectionQuery(db, allInvalid, now)
			So(err, ShouldNotBeNil)
		})

		Convey("空规则集合返回错误", func() {
			_, _, err := BuildDetectionQuery(db, nil, now)
			So(err, ShouldNotBeNil)
		})
	})
}

// TestGroupEvents 验证命中分组按规则主体实例聚合为标签事件的语义。
func TestGroupEvents(t *testing.T) {
	Convey("Test GroupEvents", t, func() {
		now := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
		subject := DetectionSubject{
			Model:     models.TaggableModelKeyHttpTransport,
			Dimension: models.DimensionAPI,
		}
		// newHit 构造一条未细分主体下的命中分组：标识列未参与分组，取值为空串
		newHit := func(condID uint, item string, total uint64) DetectionHit {
			return DetectionHit{
				ConditionID: condID,
				Tenant:      "default",
				Model:       models.TaggableModelKeyHttpTransport,
				Dimension:   models.DimensionAPI,
				Item:        item,
				Total:       total,
			}
		}

		Convey("单条件达到阈值触发一条事件", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subject, newTestCondition(1, "cond1")),
			}
			events := GroupEvents(rules, []DetectionHit{newHit(1, "/login", 4)}, now)
			So(events, ShouldHaveLength, 1)
			So(events[0].Tenant, ShouldEqual, "default")
			So(events[0].RuleID, ShouldEqual, uint(10))
			So(events[0].RuleName, ShouldEqual, "rule-a")
			So(events[0].MatchAll, ShouldBeFalse)
			So(events[0].DetectedAt, ShouldResemble, now)
			So(events[0].Hits, ShouldHaveLength, 1)
			So(events[0].Hits[0].ConditionID, ShouldEqual, uint(1))
			So(events[0].Hits[0].ConditionName, ShouldEqual, "cond1")
			So(events[0].Hits[0].Item, ShouldEqual, "/login")
			So(events[0].Hits[0].Count, ShouldEqual, uint64(4))
			So(events[0].Hits[0].Threshold, ShouldEqual, 3)
			So(events[0].Hits[0].ClientID, ShouldEqual, network.IdentityAnonymous)
			So(events[0].Hits[0].UserID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("同一实例多条件命中聚合为一条事件，明细按条件顺序排列", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subject,
					newTestCondition(1, "cond1"), newTestCondition(2, "cond2")),
			}
			events := GroupEvents(rules, []DetectionHit{
				newHit(2, "/login", 6),
				newHit(1, "/login", 4),
			}, now)
			So(events, ShouldHaveLength, 1)
			So(events[0].Hits, ShouldHaveLength, 2)
			// 明细顺序按规则内条件顺序，与查询回传顺序无关
			So(events[0].Hits[0].ConditionID, ShouldEqual, uint(1))
			So(events[0].Hits[0].Count, ShouldEqual, uint64(4))
			So(events[0].Hits[1].ConditionID, ShouldEqual, uint(2))
			So(events[0].Hits[1].Count, ShouldEqual, uint64(6))
		})

		Convey("主体 item 为空时按实际维度值分实例，互不合并", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subject,
					newTestCondition(1, "cond1"), newTestCondition(2, "cond2")),
			}
			events := GroupEvents(rules, []DetectionHit{
				newHit(1, "/login", 4),
				newHit(1, "/admin", 5),
				newHit(2, "/login", 6),
			}, now)
			So(events, ShouldHaveLength, 2)
			So(events[0].Hits[0].Item, ShouldEqual, "/login")
			So(events[0].Hits, ShouldHaveLength, 2)
			So(events[1].Hits[0].Item, ShouldEqual, "/admin")
			So(events[1].Hits, ShouldHaveLength, 1)
		})

		Convey("单轴细分：同一维度值按用户标识分实例", func() {
			subdivided := subject
			subdivided.SubdivideUserID = true
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subdivided, newTestCondition(1, "cond1")),
			}
			hits := []DetectionHit{
				{ConditionID: 1, Tenant: "default", Item: "/login", UserID: "u1", Total: 4},
				{ConditionID: 1, Tenant: "default", Item: "/login", UserID: "u2", Total: 5},
			}
			events := GroupEvents(rules, hits, now)
			So(events, ShouldHaveLength, 2)
			So(events[0].Hits[0].UserID, ShouldEqual, "u1")
			So(events[0].Hits[0].ClientID, ShouldEqual, network.IdentityAnonymous)
			So(events[1].Hits[0].UserID, ShouldEqual, "u2")
		})

		Convey("双轴细分：客户端与用户标识共同构成实例", func() {
			subdivided := subject
			subdivided.SubdivideClientID = true
			subdivided.SubdivideUserID = true
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subdivided,
					newTestCondition(1, "cond1"), newTestCondition(2, "cond2")),
			}
			hits := []DetectionHit{
				{ConditionID: 1, Tenant: "default", Item: "/login", ClientID: "c1", UserID: "u1", Total: 4},
				{ConditionID: 1, Tenant: "default", Item: "/login", ClientID: "c1", UserID: "u2", Total: 5},
				{ConditionID: 2, Tenant: "default", Item: "/login", ClientID: "c1", UserID: "u1", Total: 6},
				{ConditionID: 2, Tenant: "default", Item: "/login", ClientID: "c2", UserID: "u1", Total: 7},
			}
			events := GroupEvents(rules, hits, now)
			So(events, ShouldHaveLength, 3)
			// (c1,u1) 两个条件命中聚合为一条事件
			So(events[0].Hits, ShouldHaveLength, 2)
			So(events[0].Hits[0].ClientID, ShouldEqual, "c1")
			So(events[0].Hits[0].UserID, ShouldEqual, "u1")
			So(events[1].Hits, ShouldHaveLength, 1)
			So(events[1].Hits[0].UserID, ShouldEqual, "u2")
			So(events[2].Hits, ShouldHaveLength, 1)
			So(events[2].Hits[0].ConditionID, ShouldEqual, uint(2))
			So(events[2].Hits[0].ClientID, ShouldEqual, "c2")
		})

		Convey("match_all 且部分条件未命中：该实例不触发", func() {
			rules := []DetectionRule{
				newTestRule(20, "rule-b", true, subject,
					newTestCondition(1, "cond1"), newTestCondition(2, "cond2")),
			}
			events := GroupEvents(rules, []DetectionHit{newHit(1, "/login", 4)}, now)
			So(events, ShouldBeEmpty)
		})

		Convey("match_all 且全部条件命中：聚合为一条事件并覆盖全部条件", func() {
			rules := []DetectionRule{
				newTestRule(20, "rule-b", true, subject,
					newTestCondition(1, "cond1"), newTestCondition(2, "cond2")),
			}
			events := GroupEvents(rules, []DetectionHit{
				newHit(1, "/login", 4),
				newHit(2, "/login", 5),
			}, now)
			So(events, ShouldHaveLength, 1)
			So(events[0].MatchAll, ShouldBeTrue)
			So(events[0].Hits, ShouldHaveLength, 2)
			So(events[0].Hits[0].ConditionID, ShouldEqual, uint(1))
			So(events[0].Hits[1].ConditionID, ShouldEqual, uint(2))
		})

		Convey("match_all 按实例独立判定：仅全覆盖实例触发", func() {
			subdivided := subject
			subdivided.SubdivideUserID = true
			rules := []DetectionRule{
				newTestRule(20, "rule-b", true, subdivided,
					newTestCondition(1, "cond1"), newTestCondition(2, "cond2")),
			}
			hits := []DetectionHit{
				{ConditionID: 1, Tenant: "default", Item: "/login", UserID: "u1", Total: 4},
				{ConditionID: 1, Tenant: "default", Item: "/login", UserID: "u2", Total: 4},
				{ConditionID: 2, Tenant: "default", Item: "/login", UserID: "u1", Total: 5},
			}
			events := GroupEvents(rules, hits, now)
			So(events, ShouldHaveLength, 1)
			So(events[0].Hits, ShouldHaveLength, 2)
			So(events[0].Hits[0].UserID, ShouldEqual, "u1")
			So(events[0].Hits[1].UserID, ShouldEqual, "u1")
		})

		Convey("低于阈值的分组不计命中，等于阈值同样不计", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subject, newTestCondition(1, "cond1")),
			}
			events := GroupEvents(rules, []DetectionHit{
				newHit(1, "/login", 3),
				newHit(1, "/admin", 4),
			}, now)
			So(events, ShouldHaveLength, 1)
			So(events[0].Hits, ShouldHaveLength, 1)
			So(events[0].Hits[0].Item, ShouldEqual, "/admin")
		})

		Convey("阈值非正的条件不计命中", func() {
			zeroThreshold := newTestCondition(1, "cond1")
			zeroThreshold.Threshold = 0
			rules := []DetectionRule{newTestRule(10, "rule-a", false, subject, zeroThreshold)}
			So(GroupEvents(rules, []DetectionHit{newHit(1, "/login", 100)}, now), ShouldBeEmpty)
		})

		Convey("不属于给定规则集合的命中被忽略", func() {
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subject, newTestCondition(1, "cond1")),
			}
			So(GroupEvents(rules, []DetectionHit{newHit(99, "/login", 9)}, now), ShouldBeEmpty)
			So(GroupEvents(nil, []DetectionHit{newHit(1, "/login", 9)}, now), ShouldBeEmpty)
		})

		Convey("多条规则互不干扰", func() {
			other := DetectionSubject{Model: models.TaggableModelKeyHttpTransport, SubdivideClientID: true}
			rules := []DetectionRule{
				newTestRule(10, "rule-a", false, subject, newTestCondition(1, "cond1")),
				newTestRule(20, "rule-b", true, other,
					newTestCondition(2, "cond2"), newTestCondition(3, "cond3")),
			}
			hits := []DetectionHit{
				newHit(1, "/login", 4),
				{ConditionID: 2, Tenant: "default", Item: "/login", ClientID: "c1", Total: 5},
				{ConditionID: 3, Tenant: "default", Item: "/login", ClientID: "c1", Total: 6},
			}
			events := GroupEvents(rules, hits, now)
			So(events, ShouldHaveLength, 2)
			So(events[0].RuleID, ShouldEqual, uint(10))
			So(events[0].MatchAll, ShouldBeFalse)
			So(events[0].Hits, ShouldHaveLength, 1)
			So(events[1].RuleID, ShouldEqual, uint(20))
			So(events[1].MatchAll, ShouldBeTrue)
			So(events[1].Hits, ShouldHaveLength, 2)
			So(events[1].Hits[0].ClientID, ShouldEqual, "c1")
		})
	})
}

// TestConditionStats 验证条件级统计：按（规则, 条件）取最大命中次数，并按阈值判定命中与否。
func TestConditionStats(t *testing.T) {
	Convey("Test ConditionStats", t, func() {
		th1 := newTestCondition(1, "cond1")
		th2 := newTestCondition(2, "cond2")
		th2.Threshold = 5
		th3 := newTestCondition(3, "cond3")
		th3.Threshold = 2
		rules := []DetectionRule{
			newTestRule(10, "rule-a", false, DetectionSubject{}, th1, th2),
			newTestRule(20, "rule-b", false, DetectionSubject{}, th3),
		}
		hits := []DetectionHit{
			{ConditionID: 1, Total: 2},
			{ConditionID: 1, Total: 7},
			{ConditionID: 2, Total: 5},
		}
		stats := conditionStats(rules, hits)
		So(stats, ShouldHaveLength, 3)

		So(stats[0].ConditionID, ShouldEqual, uint(1))
		So(stats[0].RuleID, ShouldEqual, uint(10))
		So(stats[0].MaxTotal, ShouldEqual, 7)
		So(stats[0].Hit, ShouldBeTrue)
		So(stats[0].RuleName, ShouldEqual, "rule-a")

		// 命中次数等于阈值不算命中（口径为严格大于）
		So(stats[1].MaxTotal, ShouldEqual, 5)
		So(stats[1].Hit, ShouldBeFalse)

		// 无任何命中分组时仍产出统计，MaxTotal 为 0
		So(stats[2].RuleID, ShouldEqual, uint(20))
		So(stats[2].MaxTotal, ShouldEqual, 0)
		So(stats[2].Hit, ShouldBeFalse)
	})
}

// TestDetect 端到端验证核心识别函数：按传入规则与时间点查询聚合统计并聚合为标签事件。
func TestDetect(t *testing.T) {
	Convey("Test Detect", t, func() {
		db := testdb.Raw(t)
		// tag_summings 表已由 raw 库迁移（001_init.sql）建好（ClickHouse SummingMergeTree，
		// tags 为 Array(String)，ids 为 Array(UUID)），此处按模型 TagSumming 写入测试数据。
		// client_id / user_id 带非空 CHECK：未细分场景统一写入匿名标识。
		insert := func(minute time.Time, tenant, model, dimension, item string, tags []string, cnt uint, ids serializer.HexUUIDs) {
			sum := &tag.TagSumming{
				Tenant:    tenant,
				Minute:    minute,
				Model:     models.TaggableModelKey(model),
				Dimension: models.Dimension(dimension),
				Item:      item,
				ClientID:  network.IdentityAnonymous,
				UserID:    network.IdentityAnonymous,
				Cnt:       cnt,
				IDs:       ids,
			}
			sum.Tags = tags
			So(db.Create(sum).Error, ShouldBeNil)
		}
		var now = time.Now().UTC().Add(-6 * time.Minute).Truncate(time.Minute)
		window := serializer.DurationNS(5 * time.Minute)
		// hitModelTypeKey 命中分组使用的完整类型键（数据库存储语义），
		// 验证 toEventHit 对 Model 不做 value->key 收敛、直接存完整类型键。
		const hitModelTypeKey = "zhongkuisec.com/zhongkui/internal/models/network.HttpTransport"
		// 确定性 UUID：两组内 u2 重复出现，用于验证命中 IDs 的去重聚合
		u1 := serializer.MustHexUUIDv4FromString("11111111-2222-3333-4444-555555555555")
		u2 := serializer.MustHexUUIDv4FromString("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
		u3 := serializer.MustHexUUIDv4FromString("bbbbbbbb-cccc-dddd-eeee-ffffffffffff")
		// 命中组：窗口内两行合计 4 > 阈值 3，ids 为 {u1,u2} 与 {u2,u3}，去重后应得 {u1,u2,u3}
		insert(now.Add(-4*time.Minute), "default", hitModelTypeKey, "d1", "i1", []string{"A", "B"}, 2, serializer.HexUUIDs{u1, u2})
		insert(now.Add(-2*time.Minute), "default", hitModelTypeKey, "d1", "i1", []string{"A", "B"}, 2, serializer.HexUUIDs{u2, u3})
		// 未命中组：缺少标签 B
		insert(now.Add(-3*time.Minute), "default", "m2", "d2", "i2", []string{"A"}, 5, nil)
		// 窗口外数据：应被时间边界排除
		insert(now.Add(-10*time.Minute), "default", "m3", "d3", "i3", []string{"A", "B"}, 5, nil)
		// 不同租户：应被租户过滤排除
		insert(now.Add(-3*time.Minute), "other", "m4", "d4", "i4", []string{"A", "B"}, 5, nil)

		Convey("窗口内标签组合达到阈值触发事件", func() {
			rules := []DetectionRule{{
				Tenant:   "default",
				RuleID:   10,
				RuleName: "rule-a",
				Conditions: []DetectionCondition{{
					ConditionID:   1,
					ConditionName: "cond1",
					Window:        window,
					Threshold:     3,
					Expression:    "A AND B",
				}},
			}}
			events, err := Detect(context.Background(), db, rules, now)
			So(err, ShouldBeNil)
			So(events, ShouldHaveLength, 1)
			So(events[0].RuleID, ShouldEqual, uint(10))
			So(events[0].RuleName, ShouldEqual, "rule-a")
			So(events[0].MatchAll, ShouldBeFalse)
			So(events[0].DetectedAt, ShouldResemble, now)
			So(events[0].Hits, ShouldHaveLength, 1)
			So(events[0].Hits[0].ConditionID, ShouldEqual, uint(1))
			// Model 存完整类型键（value），不做短键收敛
			So(string(events[0].Hits[0].Model), ShouldEqual, hitModelTypeKey)
			So(events[0].Hits[0].Count, ShouldEqual, uint64(4))
			// IDs 去重聚合：{u1,u2} + {u2,u3} -> {u1,u2,u3}，ClickHouse 不保证数组顺序，按集合断言
			So(events[0].Hits[0].IDs, ShouldHaveLength, 3)
			So(sortedHexUUIDStrings(events[0].Hits[0].IDs), ShouldResemble, []string{
				u1.String(), u2.String(), u3.String(),
			})
		})

		Convey("同一实例多条件命中聚合为一条事件", func() {
			rules := []DetectionRule{{
				Tenant:   "default",
				RuleID:   10,
				RuleName: "rule-a",
				Subject:  DetectionSubject{Model: hitModelTypeKey, Dimension: "d1", Item: "i1"},
				Conditions: []DetectionCondition{
					{ConditionID: 1, ConditionName: "cond1", Window: window, Threshold: 3, Expression: "A AND B"},
					{ConditionID: 2, ConditionName: "cond2", Window: window, Threshold: 1, Expression: "A"},
				},
			}}
			events, stats, err := DetectWithStats(context.Background(), db, rules, now)
			So(err, ShouldBeNil)
			So(events, ShouldHaveLength, 1)
			So(events[0].Hits, ShouldHaveLength, 2)
			So(events[0].Hits[0].ConditionID, ShouldEqual, uint(1))
			So(events[0].Hits[1].ConditionID, ShouldEqual, uint(2))
			// 条件级统计按（规则, 条件）产出且两个条件均命中
			So(stats, ShouldHaveLength, 2)
			So(stats[0].Hit, ShouldBeTrue)
			So(stats[1].Hit, ShouldBeTrue)
			So(stats[1].MaxTotal, ShouldEqual, uint64(4))
		})

		Convey("主体 item 为空时按实际维度值分实例", func() {
			insert(now.Add(-3*time.Minute), "default", hitModelTypeKey, "d1", "i2", []string{"A", "B"}, 4, nil)
			rules := []DetectionRule{{
				Tenant:   "default",
				RuleID:   10,
				RuleName: "rule-a",
				Subject:  DetectionSubject{Model: hitModelTypeKey, Dimension: "d1"},
				Conditions: []DetectionCondition{
					{ConditionID: 1, ConditionName: "cond1", Window: window, Threshold: 3, Expression: "A AND B"},
				},
			}}
			events, err := Detect(context.Background(), db, rules, now)
			So(err, ShouldBeNil)
			So(events, ShouldHaveLength, 2)
			items := []string{events[0].Hits[0].Item, events[1].Hits[0].Item}
			sort.Strings(items)
			So(items, ShouldResemble, []string{"i1", "i2"})
		})

		Convey("命中分组无 ids 时命中 IDs 为空", func() {
			insert(now.Add(-1*time.Minute), "default", "m5", "d5", "i5", []string{"A"}, 2, nil)
			rules := []DetectionRule{{
				Tenant:   "default",
				RuleID:   10,
				RuleName: "rule-a",
				// 主体限定仅命中 m5/d5/i5 分组：该分组种入的 ids 为 nil，验证命中 IDs 为空；
				// 不加过滤时 m1（cnt 4）与 m2（cnt 5）同样满足 has(tags,'A') 且 SUM(cnt)>1
				Subject: DetectionSubject{Model: "m5", Dimension: "d5", Item: "i5"},
				Conditions: []DetectionCondition{
					{ConditionID: 2, ConditionName: "cond2", Window: window, Threshold: 1, Expression: "A"},
				},
			}}
			events, err := Detect(context.Background(), db, rules, now)
			So(err, ShouldBeNil)
			So(events, ShouldHaveLength, 1)
			So(events[0].Hits, ShouldHaveLength, 1)
			So(events[0].Hits[0].Count, ShouldEqual, uint64(2))
			So(events[0].Hits[0].IDs, ShouldHaveLength, 0)
		})

		Convey("空规则返回空结果", func() {
			events, err := Detect(context.Background(), db, nil, now)
			So(err, ShouldBeNil)
			So(events, ShouldBeEmpty)
		})

		Convey("全部条件非法返回空结果而非错误", func() {
			rules := []DetectionRule{{
				Tenant: "default",
				Conditions: []DetectionCondition{
					{ConditionID: 1, Window: window, Threshold: 3, Expression: "A AND"},
				},
			}}
			events, stats, err := DetectWithStats(context.Background(), db, rules, now)
			So(err, ShouldBeNil)
			So(events, ShouldBeEmpty)
			So(stats, ShouldBeEmpty)
		})
	})
}

// sortedHexUUIDStrings 将 IDs 转为排序后的字符串切片，供集合相等断言使用
// （ClickHouse 不保证 groupArray 的数组顺序）。
func sortedHexUUIDStrings(ids []serializer.HexUUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	sort.Strings(out)
	return out
}
