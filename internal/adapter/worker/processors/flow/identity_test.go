// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// newIdentityRuleDB 构造身份阶段用例使用的 sqlite 内存规则库，只建引擎读取的 tag_rules 列。
// 身份阶段用例不依赖外部 PostgreSQL，故可随默认 go test 执行。
func newIdentityRuleDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("open sqlite rule db: %v", err)
	}
	if err := db.Exec(`CREATE TABLE tag_rules (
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
	return db
}

// setupIdentityStage 构造绑定内存规则库的身份识别阶段与标签识别阶段（共用同一引擎）。
func setupIdentityStage(t *testing.T) (*identityStage, *tagStage, *database.DB) {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatal(err)
	}
	db := newIdentityRuleDB(t)
	engine := tagengine.NewEngine(db, logger)
	return &identityStage{engine: engine, logger: logger}, &tagStage{engine: engine, logger: logger}, db
}

// insertRule 为目标模型插入一条指定类别的启用规则，body 自动补 package zki 前缀。
func insertRule(t *testing.T, db *database.DB, model models.TaggableModelKey, kind models.TagRuleKind, name, body string) {
	t.Helper()
	if err := db.Exec(
		`INSERT INTO tag_rules (tenant_name, model, kind, name, rego, enabled) VALUES (?, ?, ?, ?, ?, ?)`,
		"default", model, kind, name, "package zki\n\n"+body, true,
	).Error; err != nil {
		t.Fatalf("insert rule %q: %v", name, err)
	}
}

// runFlowStages 把 items 逐项送入给定阶段并按顺序串联，收集末级阶段的全部输出。
// 各级通道容量按输入条数预分配，故串联可串行执行而不阻塞。
func runFlowStages(ctx context.Context, items []any, stages ...etl.Stage[any, any]) ([]any, error) {
	in := make(chan any, len(items)+1)
	for _, item := range items {
		in <- item
	}
	close(in)
	for _, stage := range stages {
		out := make(chan any, len(items)+1)
		if err := stage.Process(ctx, in, out); err != nil {
			return nil, err
		}
		in = out
	}
	got := make([]any, 0, len(items))
	for item := range in {
		got = append(got, item)
	}
	return got, nil
}

// newIdentityHttp1Transport 构造一条身份识别用例使用的 h1 流量。
func newIdentityHttp1Transport() *network.HttpTransport {
	transport := &network.HttpTransport{}
	transport.Tenant = "default"
	transport.Method = "GET"
	transport.Host = "api.example.com"
	transport.Path = "/admin/users"
	transport.ReqHdrUserAgent = "curl/8.4.0"
	return transport
}

// TestIdentityStage_Recognize 覆盖规则命中与字段写入：
// 两类身份规则分别写入 ClientID / UserID，且阶段不改动标签等其他字段。
func TestIdentityStage_Recognize(t *testing.T) {
	Convey("Test IdentityStage Recognize", t, func() {
		stage, _, db := setupIdentityStage(t)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindClientIdentity, "client-ua",
			`identity := input.reqHdrUserAgent if { input.reqHdrUserAgent != "" }`)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindUserIdentity, "user-path",
			`identity := input.path if { input.path != "" }`)

		Convey("命中两类规则时分别写入 ClientID 与 UserID", func() {
			transport := newIdentityHttp1Transport()
			got, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(got[0], ShouldEqual, transport)
			So(transport.ClientID, ShouldEqual, "curl/8.4.0")
			So(transport.UserID, ShouldEqual, "/admin/users")
		})

		Convey("只命中一类规则时另一类归一为匿名", func() {
			transport := newIdentityHttp1Transport()
			transport.Path = ""
			_, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(transport.ClientID, ShouldEqual, "curl/8.4.0")
			So(transport.UserID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("不改动 Tags / TagRules 等既有字段", func() {
			transport := newIdentityHttp1Transport()
			transport.Tags = []string{"pre-existing"}
			_, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(transport.Tags, ShouldResemble, []string{"pre-existing"})
			So(transport.ClientID, ShouldEqual, "curl/8.4.0")
		})
	})
}

// TestIdentityStage_Anonymous 覆盖无规则、规则未命中与非传输产物：
// 无取值时两侧均落匿名标识，其余产物原样透传且不写标识。
func TestIdentityStage_Anonymous(t *testing.T) {
	Convey("Test IdentityStage Anonymous", t, func() {
		Convey("无身份规则时两侧均写入匿名标识", func() {
			stage, _, _ := setupIdentityStage(t)
			transport := newIdentityHttp1Transport()
			got, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(transport.ClientID, ShouldEqual, network.IdentityAnonymous)
			So(transport.UserID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("规则未命中时写入匿名标识", func() {
			stage, _, db := setupIdentityStage(t)
			insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindClientIdentity, "client-post",
				`identity := input.reqHdrUserAgent if { input.method == "POST" }`)
			transport := newIdentityHttp1Transport()
			_, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(transport.ClientID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("h2 流量按 h2 模型加载规则，h1 规则不串扰", func() {
			stage, _, db := setupIdentityStage(t)
			insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindClientIdentity, "client-h1",
				`identity := input.reqHdrUserAgent if { input.reqHdrUserAgent != "" }`)
			transport := &network.Http2Transport{}
			transport.Tenant = "default"
			transport.Method = "GET"
			transport.Path = "/admin/users"
			_, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(transport.ClientID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("非传输产物原样透传", func() {
			stage, _, _ := setupIdentityStage(t)
			stack := &network.NetworkStack{}
			got, err := runFlowStages(context.Background(), []any{stack}, stage)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(got[0], ShouldEqual, stack)
		})
	})
}

// TestIdentityStage_OversizeValue 覆盖取值超长：归一为匿名标识，且阶段不 panic、不返回错误。
func TestIdentityStage_OversizeValue(t *testing.T) {
	Convey("Test IdentityStage OversizeValue", t, func() {
		stage, _, db := setupIdentityStage(t)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindClientIdentity, "client-ua",
			`identity := input.reqHdrUserAgent if { input.reqHdrUserAgent != "" }`)

		Convey("超过最大长度的取值归一为匿名标识", func() {
			transport := newIdentityHttp1Transport()
			transport.ReqHdrUserAgent = strings.Repeat("a", network.IdentityMaxLength+1)
			got, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(transport.ClientID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("恰好等于最大长度的取值原样保留", func() {
			transport := newIdentityHttp1Transport()
			transport.ReqHdrUserAgent = strings.Repeat("a", network.IdentityMaxLength)
			_, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(transport.ClientID, ShouldEqual, transport.ReqHdrUserAgent)
		})
	})
}

// TestIdentityStage_RecognizeError 覆盖求值 / 编译报错：
// 阶段不向上返回错误、记录继续下发，失败一侧落匿名标识且成功一侧保留取值。
func TestIdentityStage_RecognizeError(t *testing.T) {
	Convey("Test IdentityStage RecognizeError", t, func() {
		stage, _, db := setupIdentityStage(t)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindClientIdentity, "client-ok",
			`identity := "client-ok" if { true }`)
		// 同名完整赋值重复定义，组级编译必然失败
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindUserIdentity, "user-broken",
			"identity := \"a\"\nidentity := \"b\"")

		Convey("用户标识规则失败时客户端标识保留、记录继续下发", func() {
			transport := newIdentityHttp1Transport()
			got, err := runFlowStages(context.Background(), []any{transport}, stage)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(got[0], ShouldEqual, transport)
			So(transport.ClientID, ShouldEqual, "client-ok")
			So(transport.UserID, ShouldEqual, network.IdentityAnonymous)
		})
	})
}

// TestIdentityStage_BeforeTagStage 覆盖阶段顺序：串联 identityStage → tagStage 时，
// 标签规则的输入文档能读到 clientId / userId；缺少身份识别阶段时读不到。
func TestIdentityStage_BeforeTagStage(t *testing.T) {
	Convey("Test IdentityStage before TagStage", t, func() {
		identity, tag, db := setupIdentityStage(t)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindClientIdentity, "client-ua",
			`identity := input.reqHdrUserAgent if { input.reqHdrUserAgent != "" }`)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindUserIdentity, "user-path",
			`identity := input.path if { input.path != "" }`)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindTag, "tag-client",
			`tags contains "known_client" if { input.clientId == "curl/8.4.0" }`)
		insertRule(t, db, models.TaggableModelKeyHttpTransport, models.TagRuleKindTag, "tag-user",
			`tags contains "known_user" if { input.userId == "/admin/users" }`)

		Convey("先识别标识再打标签时标签规则读到 clientId / userId", func() {
			transport := newIdentityHttp1Transport()
			got, err := runFlowStages(context.Background(), []any{transport}, identity, tag)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(transport.ClientID, ShouldEqual, "curl/8.4.0")
			So(transport.UserID, ShouldEqual, "/admin/users")
			So(transport.Tags, ShouldResemble, []string{"known_client", "known_user"})
		})

		Convey("缺少身份识别阶段时标签规则读不到标识", func() {
			transport := newIdentityHttp1Transport()
			_, err := runFlowStages(context.Background(), []any{transport}, tag)
			So(err, ShouldBeNil)
			So(transport.Tags, ShouldBeEmpty)
		})
	})
}
