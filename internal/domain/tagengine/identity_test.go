package tagengine

import (
	// 标准库
	"context"
	"testing"

	// 第三方
	"github.com/glebarez/sqlite"
	"github.com/open-policy-agent/opa/v1/rego"
	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// identityModel 身份识别测试用的本地目标结构体，其类型键经 TypeKey 计算作为规则 Model。
type identityModel struct {
	Tenant    string `json:"tenant"`
	Cookie    string `json:"cookie"`
	UserAgent string `json:"user_agent"`
}

// newIdentityTestDB 构造身份识别测试用的 sqlite 内存库，只建引擎读取的 tag_rules 列。
// 使用 sqlite 而非真实 PostgreSQL，使双 kind 缓存与取值语义可在默认 go test 下验证。
func newIdentityTestDB(t *testing.T) *database.DB {
	t.Helper()
	gdb, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open(sqlite) error = %v", err)
	}
	if err := gdb.Exec(`CREATE TABLE tag_rules (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tenant_name TEXT NOT NULL,
		model TEXT NOT NULL,
		kind TEXT NOT NULL DEFAULT 'tag',
		name TEXT NOT NULL,
		rego TEXT NOT NULL,
		enabled NUMERIC NOT NULL DEFAULT 1
	)`).Error; err != nil {
		t.Fatalf("create tag_rules table: %v", err)
	}
	return gdb
}

// newIdentityEngine 创建绑定测试库的识别引擎。
func newIdentityEngine(t *testing.T, db *database.DB) *Engine {
	t.Helper()
	lg, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}
	return NewEngine(db, lg)
}

// insertIdentityRule 为目标模型插入一条指定类别的启用规则。
// body 为 Rego 规则体，自动补 package zki 前缀。
func insertIdentityRule(t *testing.T, db *database.DB, kind models.TagRuleKind, name, body string) {
	t.Helper()
	model, err := utils.TypeKey(&identityModel{})
	if err != nil {
		t.Fatalf("type key: %v", err)
	}
	if err := db.Exec(
		`INSERT INTO tag_rules (tenant_name, model, kind, name, rego, enabled) VALUES (?, ?, ?, ?, ?, ?)`,
		"default", model, kind, name, "package zki\n\n"+body, true,
	).Error; err != nil {
		t.Fatalf("insert rule %q: %v", name, err)
	}
}

// updateIdentityRule 覆盖指定规则的 Rego 规则体（body 自动补 package zki 前缀）。
func updateIdentityRule(t *testing.T, db *database.DB, name, body string) {
	t.Helper()
	if err := db.Exec(`UPDATE tag_rules SET rego = ? WHERE name = ?`, "package zki\n\n"+body, name).Error; err != nil {
		t.Fatalf("update rule %q: %v", name, err)
	}
}

// identityTargetType 返回 identityModel 的类型键字符串，供缓存键断言使用。
func identityTargetType(t *testing.T) string {
	t.Helper()
	targetType, err := utils.TypeKey(&identityModel{})
	if err != nil {
		t.Fatalf("type key: %v", err)
	}
	return targetType
}

// TestEngine_RecognizeIdentities 验证两类身份规则分别由对应 kind 的规则产出，
// 且与标签规则的分组互不串扰。
func TestEngine_RecognizeIdentities(t *testing.T) {
	Convey("Test Engine RecognizeIdentities", t, func() {
		db := newIdentityTestDB(t)
		engine := newIdentityEngine(t, db)
		insertIdentityRule(t, db, models.TagRuleKindTag, "tag-ua",
			`tags contains "automation" if { contains(input.user_agent, "curl") }`)
		insertIdentityRule(t, db, models.TagRuleKindClientIdentity, "client-cookie",
			`identity := input.cookie if { input.cookie != "" }`)
		insertIdentityRule(t, db, models.TagRuleKindUserIdentity, "user-agent",
			`identity := input.user_agent if { input.user_agent != "" }`)
		target := &identityModel{Tenant: "default", Cookie: "client-abc", UserAgent: "curl/8.0"}

		Convey("返回两类标识值，标签规则不参与身份提取", func() {
			values, err := engine.RecognizeIdentities(context.Background(), target)
			So(err, ShouldBeNil)
			So(values.ClientID, ShouldEqual, "client-abc")
			So(values.UserID, ShouldEqual, "curl/8.0")
		})

		Convey("标签识别只评估 tag 组，三类分组各自缓存", func() {
			tags, err := engine.Recognize(context.Background(), target)
			So(err, ShouldBeNil)
			So(tags, ShouldResemble, []string{"automation"})

			_, err = engine.RecognizeIdentities(context.Background(), target)
			So(err, ShouldBeNil)

			targetType := identityTargetType(t)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeTrue)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindClientIdentity), ShouldBeTrue)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindUserIdentity), ShouldBeTrue)
		})
	})
}

// TestEngine_RecognizeIdentities_NoRules 验证无身份规则时返回空值与 nil 错误（匿名兜底由调用方处理）。
func TestEngine_RecognizeIdentities_NoRules(t *testing.T) {
	Convey("Test Engine RecognizeIdentities without rules", t, func() {
		db := newIdentityTestDB(t)
		engine := newIdentityEngine(t, db)
		insertIdentityRule(t, db, models.TagRuleKindTag, "tag-only",
			`tags contains "x" if { true }`)

		Convey("无身份规则时两类标识为空且不报错", func() {
			values, err := engine.RecognizeIdentities(context.Background(), &identityModel{Tenant: "default", Cookie: "c"})
			So(err, ShouldBeNil)
			So(values.ClientID, ShouldBeEmpty)
			So(values.UserID, ShouldBeEmpty)
			// 只加载身份类别，标签组不会被顺手加载
			So(cacheHas(engine, "default", identityTargetType(t), models.TagRuleKindTag), ShouldBeFalse)
		})
	})
}

// TestEngine_RecognizeIdentities_InvalidValues 验证 identity 取值非法（对象 / 数组 / 数字 /
// 布尔 / 空串 / 未定义）时记为未命中并返回空串，不报错。
func TestEngine_RecognizeIdentities_InvalidValues(t *testing.T) {
	Convey("Test Engine RecognizeIdentities invalid values", t, func() {
		cases := []struct {
			name string
			body string
		}{
			{name: "object", body: `identity := {"k": "v"} if { true }`},
			{name: "array", body: `identity := ["a", "b"] if { true }`},
			{name: "number", body: `identity := 42 if { true }`},
			{name: "boolean", body: `identity := true if { true }`},
			{name: "empty string", body: `identity := "" if { true }`},
			{name: "undefined", body: "identity := x if {\n\tx := \"a\"\n\tfalse\n}"},
		}
		for _, c := range cases {
			item := c
			Convey("identity 为"+item.name+"时返回空值", func() {
				db := newIdentityTestDB(t)
				engine := newIdentityEngine(t, db)
				insertIdentityRule(t, db, models.TagRuleKindUserIdentity, "user-rule", item.body)

				values, err := engine.RecognizeIdentities(context.Background(), &identityModel{Tenant: "default"})
				So(err, ShouldBeNil)
				So(values.ClientID, ShouldBeEmpty)
				So(values.UserID, ShouldBeEmpty)
			})
		}
	})
}

// TestEngine_IdentityKindCacheIsolation 验证同一租户同一模型下标签组与两类身份组
// 分别加载缓存、互不复用，且 Invalidate 同时失效全部 kind。
func TestEngine_IdentityKindCacheIsolation(t *testing.T) {
	Convey("Test Engine identity kind cache isolation", t, func() {
		db := newIdentityTestDB(t)
		engine := newIdentityEngine(t, db)
		insertIdentityRule(t, db, models.TagRuleKindTag, "tag-rule",
			`tags contains "old_tag" if { input.user_agent != "" }`)
		insertIdentityRule(t, db, models.TagRuleKindClientIdentity, "client-rule",
			`identity := "old-client" if { true }`)
		target := &identityModel{Tenant: "default", UserAgent: "curl/8.0"}

		Convey("双 kind 缓存独立加载且 Invalidate 同时失效", func() {
			ctx := context.Background()
			targetType := identityTargetType(t)

			tags, err := engine.Recognize(ctx, target)
			So(err, ShouldBeNil)
			So(tags, ShouldResemble, []string{"old_tag"})
			values, err := engine.RecognizeIdentities(ctx, target)
			So(err, ShouldBeNil)
			So(values.ClientID, ShouldEqual, "old-client")
			So(values.UserID, ShouldBeEmpty)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeTrue)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindClientIdentity), ShouldBeTrue)

			updateIdentityRule(t, db, "tag-rule", `tags contains "new_tag" if { input.user_agent != "" }`)
			updateIdentityRule(t, db, "client-rule", `identity := "new-client" if { true }`)

			// 未失效缓存时两类结果都保持旧值，证明标签组与身份组各自缓存、互不复用
			cachedTags, err := engine.Recognize(ctx, target)
			So(err, ShouldBeNil)
			So(cachedTags, ShouldResemble, []string{"old_tag"})
			cachedValues, err := engine.RecognizeIdentities(ctx, target)
			So(err, ShouldBeNil)
			So(cachedValues.ClientID, ShouldEqual, "old-client")

			engine.Invalidate("default", models.ModelKey(targetType))
			So(cacheHas(engine, "default", targetType, models.TagRuleKindTag), ShouldBeFalse)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindClientIdentity), ShouldBeFalse)
			So(cacheHas(engine, "default", targetType, models.TagRuleKindUserIdentity), ShouldBeFalse)

			freshTags, err := engine.Recognize(ctx, target)
			So(err, ShouldBeNil)
			So(freshTags, ShouldResemble, []string{"new_tag"})
			freshValues, err := engine.RecognizeIdentities(ctx, target)
			So(err, ShouldBeNil)
			So(freshValues.ClientID, ShouldEqual, "new-client")
		})
	})
}

// TestEngine_RecognizeIdentities_ErrorKeepsOtherResult 验证某一类规则编译失败时
// 保留另一类的成功结果，并以合并错误返回供调用方告警。
func TestEngine_RecognizeIdentities_ErrorKeepsOtherResult(t *testing.T) {
	Convey("Test Engine RecognizeIdentities error keeps other result", t, func() {
		db := newIdentityTestDB(t)
		engine := newIdentityEngine(t, db)
		insertIdentityRule(t, db, models.TagRuleKindClientIdentity, "client-ok",
			`identity := "client-ok" if { true }`)
		// 同名完整赋值重复定义，组级编译必然失败
		insertIdentityRule(t, db, models.TagRuleKindUserIdentity, "user-broken",
			"identity := \"a\"\nidentity := \"b\"")

		Convey("用户标识规则失败时客户端标识仍返回", func() {
			values, err := engine.RecognizeIdentities(context.Background(), &identityModel{Tenant: "default"})
			So(err, ShouldNotBeNil)
			So(values.ClientID, ShouldEqual, "client-ok")
			So(values.UserID, ShouldBeEmpty)
		})
	})
}

// newIdentitySampleDB 在身份测试库上补充 tag_rule_samples 表，供运行期样例校验用例使用。
func newIdentitySampleDB(t *testing.T) *database.DB {
	t.Helper()
	db := newIdentityTestDB(t)
	if err := db.Exec(`CREATE TABLE tag_rule_samples (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tenant_name TEXT NOT NULL,
		model TEXT NOT NULL,
		name TEXT NOT NULL,
		input TEXT NOT NULL,
		description TEXT
	)`).Error; err != nil {
		t.Fatalf("create tag_rule_samples table: %v", err)
	}
	return db
}

// insertIdentitySample 为 HttpTransport 插入一条验证样例。
func insertIdentitySample(t *testing.T, db *database.DB, name, input string) {
	t.Helper()
	if err := db.Exec(
		`INSERT INTO tag_rule_samples (tenant_name, model, name, input, description) VALUES (?, ?, ?, ?, ?)`,
		"default", models.TaggableModelKeyHttpTransport, name, input, "identity sample",
	).Error; err != nil {
		t.Fatalf("insert sample %q: %v", name, err)
	}
}

// identitySampleRules 构造 HttpTransport 下的一条身份候选规则。
func identitySampleRules(body string) []*tag.TagRule {
	return []*tag.TagRule{{
		TenantName: "default",
		Model:      models.TaggableModelKeyHttpTransport,
		Name:       "identity-sample",
		Rego:       "package zki\n\n" + body,
		Enabled:    true,
	}}
}

// TestCompileRuleWithQuery 验证按身份查询路径单条编译后可直接取标识值（dry-run 复用路径）。
func TestCompileRuleWithQuery(t *testing.T) {
	Convey("Test CompileRuleWithQuery", t, func() {
		ctx := context.Background()
		_, rule, err := CompileRuleWithQuery(ctx, &tag.TagRule{
			Name: "client",
			Rego: "package zki\n\n" + `identity := input.cookie if { input.cookie != "" }`,
		}, regoIdentityQuery)
		So(err, ShouldBeNil)

		Convey("命中时返回标识值", func() {
			value, err := rule.RecognizeIdentity(ctx, rego.EvalInput(map[string]any{"cookie": "abc"}))
			So(err, ShouldBeNil)
			So(value, ShouldEqual, "abc")
		})

		Convey("未定义时返回空串且不报错", func() {
			value, err := rule.RecognizeIdentity(ctx, rego.EvalInput(map[string]any{"cookie": ""}))
			So(err, ShouldBeNil)
			So(value, ShouldBeEmpty)
		})
	})
}

// TestValidateGroupRuntimeFor 验证运行期样例校验按 kind 选择查询路径：
// 身份规则复用同一批 tag_rule_samples 输入文档评估 data.zki.identity。
func TestValidateGroupRuntimeFor(t *testing.T) {
	Convey("Test ValidateGroupRuntimeFor", t, func() {
		const sampleInput = `{"tenant": "default", "reqHdrUserAgent": "Mozilla/5.0"}`

		Convey("合法身份规则通过样例校验", func() {
			db := newIdentitySampleDB(t)
			insertIdentitySample(t, db, "browser", sampleInput)
			issues, err := ValidateGroupRuntimeFor(context.Background(), db,
				identitySampleRules(`identity := input.reqHdrUserAgent if { input.reqHdrUserAgent != "" }`),
				models.TagRuleKindUserIdentity)
			So(err, ShouldBeNil)
			So(issues, ShouldBeEmpty)
		})

		Convey("运行期报错的身份规则返回样例错误", func() {
			db := newIdentitySampleDB(t)
			insertIdentitySample(t, db, "browser", sampleInput)
			// StrictBuiltinErrors 下 to_number 对非数字字符串报错
			issues, err := ValidateGroupRuntimeFor(context.Background(), db,
				identitySampleRules(`identity := v if { v := to_number(input.reqHdrUserAgent) }`),
				models.TagRuleKindUserIdentity)
			So(err, ShouldBeNil)
			So(issues, ShouldHaveLength, 1)
			So(issues[0].SampleName, ShouldEqual, "browser")
			So(issues[0].Error, ShouldNotBeEmpty)
		})

		Convey("无样例时按既有约定降级放行", func() {
			db := newIdentitySampleDB(t)
			issues, err := ValidateGroupRuntimeFor(context.Background(), db,
				identitySampleRules(`identity := input.reqHdrUserAgent`),
				models.TagRuleKindClientIdentity)
			So(issues, ShouldBeEmpty)
			So(errors.Is(err, ErrSampleNotProvisioned), ShouldBeTrue)
		})
	})
}
