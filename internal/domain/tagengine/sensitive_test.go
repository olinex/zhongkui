package tagengine_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/open-policy-agent/opa/rego"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// revealTestModel 敏感字段解密测试用的目标模型。
// ID 字段满足注册表的 UUID 锚点约束；Auth 为列内加密字段，Body 为 S3 对象字段。
type revealTestModel struct {
	ID     serializer.HexUUID  `json:"id"`
	Tenant string              `json:"tenant"`
	Method string              `json:"method"`
	Auth   *serializer.Crypto  `json:"auth" crypto:"mode=\"aes-gcm\",offset=12000,length=32"`
	Body   serializer.S3Crypto `json:"body" s3crypto:"offset=12001,length=32"`
}

// revealTestModelKey 目标模型的可打标模型键。
var revealTestModelKey = func() models.TaggableModelKey {
	t, err := utils.TypeKey(&revealTestModel{})
	if err != nil {
		panic("failed to compute reveal test model: " + err.Error())
	}
	return models.TaggableModelKey(t)
}()

// init 注册测试目标模型（注册表为包级全局状态，仅注册一次）。
func init() {
	tagengine.Register(tagengine.Target{Type: &revealTestModel{}})
}

// fakeObjectLoader 可计数的 S3 对象读取器，按对象键返回预置明文。
type fakeObjectLoader struct {
	mu       sync.Mutex
	calls    int
	contents map[string]string
}

// load 实现 tagengine.S3ObjectLoader。
func (l *fakeObjectLoader) load(_ context.Context, objectKey string, _ []byte) (io.ReadCloser, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	content, ok := l.contents[objectKey]
	if !ok {
		return nil, nil
	}
	return io.NopCloser(strings.NewReader(content)), nil
}

// count 返回累计调用次数。
func (l *fakeObjectLoader) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

// reset 清零调用次数。
func (l *fakeObjectLoader) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = 0
}

// newRevealEngine 创建绑定敏感字段运行时的测试引擎。
func newRevealEngine(t *testing.T, loader tagengine.S3ObjectLoader, maxBytes int64) (*tagengine.Engine, *database.DB) {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatal(err)
	}
	db := testdb.Core(t)
	engine := tagengine.NewEngine(db, logger, tagengine.WithSensitiveRuntime(loader, maxBytes))
	return engine, db
}

// insertRevealRule 插入一条针对测试目标模型的启用规则。
// 同时按源码提取 crypto.reveal 声明字段——与经写路径授权落库的形态一致；
// 未声明的字段在识别期不可解密（fail-closed），见 TestRevealFieldScope。
func insertRevealRule(t *testing.T, db *database.DB, name, rego string) {
	t.Helper()
	fields, errs := tagengine.RevealFields(rego)
	if len(errs) > 0 {
		t.Fatalf("extract reveal fields of rule %q: %+v", name, errs)
	}
	insertRevealRuleWithFields(t, db, name, rego, fields)
}

// insertRevealRuleWithFields 插入规则并显式指定已授权的 crypto.reveal 字段声明，
// 用于模拟「规则未声明字段」等 fail-closed 场景。
func insertRevealRuleWithFields(t *testing.T, db *database.DB, name, rego string, fields []string) {
	t.Helper()
	rule := &tag.TagRule{
		TenantName:   "default",
		Name:         name,
		Model:        revealTestModelKey,
		Rego:         rego,
		RevealFields: fields,
		Enabled:      true,
	}
	if err := db.Create(rule).Error; err != nil {
		t.Fatal(err)
	}
}

// TestBuildInputSensitive 验证敏感字段的输入文档形态与 crypto.reveal 端到端解密。
func TestBuildInputSensitive(t *testing.T) {
	Convey("Test BuildInput sensitive fields", t, func() {
		Convey("敏感字段不出现在输入文档、普通字段保留", func() {
			model := &revealTestModel{
				Tenant: "default",
				Method: "GET",
				Auth:   serializer.NewCrypto([]byte("Bearer secret")),
				Body:   serializer.NewS3Crypto("default.body-key"),
			}
			input, err := tagengine.BuildInput(model)
			So(err, ShouldBeNil)
			So(input["method"], ShouldEqual, "GET")
			So(input, ShouldNotContainKey, "auth")
			So(input, ShouldNotContainKey, "body")
			// WithoutSensitiveFields 返回副本，不修改调用方传入的输入文档
			So(model.Auth.Value(), ShouldResemble, []byte("Bearer secret"))
			So(model.Body.Key(), ShouldEqual, "default.body-key")
		})

		Convey("规则经 crypto.reveal 读取 Crypto 明文", func() {
			loader := &fakeObjectLoader{contents: map[string]string{}}
			engine, db := newRevealEngine(t, loader.load, 1024)
			insertRevealRule(t, db, "bearer", `package zki

tags contains "bearer-auth" if {
	startswith(crypto.reveal("auth"), "Bearer ")
}`)
			tags, err := engine.Recognize(context.Background(), &revealTestModel{
				Tenant: "default",
				Auth:   serializer.NewCrypto([]byte("Bearer demo-token")),
			})
			So(err, ShouldBeNil)
			So(tags, ShouldResemble, []string{"bearer-auth"})
			// Crypto 解密不触发 S3 读取
			So(loader.count(), ShouldEqual, 0)
		})
	})
}

// TestBindSensitiveInputFiltered 验证 dry-run 的敏感字段按权限过滤：
// 被过滤字段不出现在秘密表中，crypto.reveal 取值为空串（不 panic）；
// 保留字段行为与 BindSensitiveInput 一致，正常解密。
func TestBindSensitiveInputFiltered(t *testing.T) {
	Convey("Test BindSensitiveInputFiltered", t, func() {
		input := map[string]any{"method": "GET", "body": "default.body-key"}
		loader := &fakeObjectLoader{contents: map[string]string{"default.body-key": "content"}}
		ctx := tagengine.WithSensitiveRuntimeContext(context.Background(), loader.load, 1024)

		Convey("被过滤字段 reveal 为空串且不触发对象读取", func() {
			evalCtx, sanitized := tagengine.BindSensitiveInputFiltered(ctx, revealTestModelKey, input, func(string) bool { return false })
			So(sanitized, ShouldNotContainKey, "body")
			So(sanitized["method"], ShouldEqual, "GET")
			So(revealValue(t, evalCtx, "body"), ShouldEqual, "")
			So(loader.count(), ShouldEqual, 0)
		})

		Convey("保留字段正常 reveal", func() {
			evalCtx, _ := tagengine.BindSensitiveInputFiltered(ctx, revealTestModelKey, input, func(field string) bool { return field == "body" })
			So(revealValue(t, evalCtx, "body"), ShouldEqual, "content")
			So(loader.count(), ShouldEqual, 1)
		})

		Convey("allow 为 nil 时不过滤（与 BindSensitiveInput 一致）", func() {
			evalCtx, _ := tagengine.BindSensitiveInputFiltered(ctx, revealTestModelKey, input, nil)
			So(revealValue(t, evalCtx, "body"), ShouldEqual, "content")
		})
	})
}

// TestRevealS3ObjectAuthorizer 验证 dry-run 读对象前的对象键授权：
// 授权器拒绝时不得发起 S3 读取，且错误上抛；放行时行为与未绑定时一致。
func TestRevealS3ObjectAuthorizer(t *testing.T) {
	Convey("crypto.reveal 的对象键授权", t, func() {
		input := map[string]any{"method": "GET", "body": "acme.body-key"}
		loader := &fakeObjectLoader{contents: map[string]string{"acme.body-key": "content"}}
		baseCtx := tagengine.WithSensitiveRuntimeContext(context.Background(), loader.load, 1024)

		Convey("授权器放行时正常读取", func() {
			ctx := tagengine.WithS3ObjectAuthorizer(baseCtx, func(objectKey string) error {
				So(objectKey, ShouldEqual, "acme.body-key")
				return nil
			})
			evalCtx, _ := tagengine.BindSensitiveInputFiltered(ctx, revealTestModelKey, input, nil)
			So(revealValue(t, evalCtx, "body"), ShouldEqual, "content")
			So(loader.count(), ShouldEqual, 1)
		})

		Convey("授权器拒绝时不发起 S3 读取并上抛错误", func() {
			ctx := tagengine.WithS3ObjectAuthorizer(baseCtx, func(string) error {
				return fmt.Errorf("object key is not accessible")
			})
			evalCtx, _ := tagengine.BindSensitiveInputFiltered(ctx, revealTestModelKey, input, nil)
			_, err := rego.New(
				rego.Query(`crypto.reveal("body")`),
				rego.StrictBuiltinErrors(true),
			).Eval(evalCtx)
			So(err, ShouldNotBeNil)
			So(loader.count(), ShouldEqual, 0)
		})
	})
}

// TestRevealFieldScope 验证识别期只允许解密规则已声明的字段：
// 未声明字段的规则即使调用 crypto.reveal 也取不到明文，且不发起 S3 读取。
func TestRevealFieldScope(t *testing.T) {
	Convey("crypto.reveal 的规则声明范围", t, func() {
		Convey("未声明字段不可解密", func() {
			loader := &fakeObjectLoader{contents: map[string]string{"default.body-key": "content"}}
			engine, db := newRevealEngine(t, loader.load, 1024)
			// 模拟存量规则：源码含 crypto.reveal，但声明集合为空（未经写入期授权）
			insertRevealRuleWithFields(t, db, "legacy", `package zki

tags contains "legacy" if {
	contains(crypto.reveal("body"), "content")
}`, nil)
			tags, err := engine.Recognize(context.Background(), &revealTestModel{
				Tenant: "default",
				Body:   serializer.NewS3Crypto("default.body-key"),
			})
			So(err, ShouldBeNil)
			So(tags, ShouldBeEmpty)
			So(loader.count(), ShouldEqual, 0)
		})

		Convey("已声明字段正常解密", func() {
			loader := &fakeObjectLoader{contents: map[string]string{"default.body-key": "content"}}
			engine, db := newRevealEngine(t, loader.load, 1024)
			insertRevealRule(t, db, "declared", `package zki

tags contains "declared" if {
	contains(crypto.reveal("body"), "content")
}`)
			tags, err := engine.Recognize(context.Background(), &revealTestModel{
				Tenant: "default",
				Body:   serializer.NewS3Crypto("default.body-key"),
			})
			So(err, ShouldBeNil)
			So(tags, ShouldResemble, []string{"declared"})
			So(loader.count(), ShouldEqual, 1)
		})
	})
}

// TestRevealTenantBoundObject 验证识别期对象键的租户鉴别：
// 对象键内租户与记录租户不一致时拒绝读取，不发起 S3 读取。
func TestRevealTenantBoundObject(t *testing.T) {
	Convey("crypto.reveal 的对象键租户鉴别", t, func() {
		loader := &fakeObjectLoader{contents: map[string]string{"acme.body-key": "content"}}
		engine, db := newRevealEngine(t, loader.load, 1024)
		insertRevealRule(t, db, "cross-ns", `package zki

tags contains "cross-ns" if {
	contains(crypto.reveal("body"), "content")
}`)
		tags, err := engine.Recognize(context.Background(), &revealTestModel{
			Tenant: "default",
			Body:   serializer.NewS3Crypto("acme.body-key"),
		})
		So(err, ShouldBeNil)
		So(tags, ShouldBeEmpty)
		So(loader.count(), ShouldEqual, 0)
	})
}

// TestRevealFieldsExtraction 验证 crypto.reveal 字段的静态提取与动态参数拒绝。
func TestRevealFieldsExtraction(t *testing.T) {
	Convey("RevealFields", t, func() {
		Convey("提取去重升序字段名", func() {
			fields, errs := tagengine.RevealFields(`package zki

tags contains "x" if {
	startswith(crypto.reveal("auth"), "Bearer ")
	contains(crypto.reveal("body"), crypto.reveal("auth"))
}`)
			So(errs, ShouldBeEmpty)
			So(fields, ShouldResemble, []string{"auth", "body"})
		})

		Convey("无 crypto.reveal 返回空集合", func() {
			fields, errs := tagengine.RevealFields("package zki\n\ntags contains \"x\" if { input.method == \"GET\" }")
			So(errs, ShouldBeEmpty)
			So(fields, ShouldBeEmpty)
		})

		Convey("规则头中的 crypto.reveal 同样被提取", func() {
			fields, errs := tagengine.RevealFields(`package zki

identity := crypto.reveal("cookie") if {
	true
}`)
			So(errs, ShouldBeEmpty)
			So(fields, ShouldResemble, []string{"cookie"})
		})

		Convey("动态字段名被拒绝", func() {
			fields, errs := tagengine.RevealFields(`package zki

tags contains "x" if {
	crypto.reveal(input.field) == "v"
}`)
			So(fields, ShouldBeNil)
			So(errs, ShouldHaveLength, 1)
			So(errs[0].Message, ShouldEqual, "tagrule.reveal-field-not-literal")
		})
	})
}

// revealValue 在给定求值上下文上执行 crypto.reveal(field) 并返回内置函数结果。
func revealValue(t *testing.T, ctx context.Context, field string) string {
	t.Helper()
	rs, err := rego.New(
		rego.Query(fmt.Sprintf("crypto.reveal(%q)", field)),
		rego.StrictBuiltinErrors(true),
	).Eval(ctx)
	if err != nil {
		t.Fatalf("eval crypto.reveal(%q) failed: %v", field, err)
	}
	if len(rs) == 0 || len(rs[0].Expressions) == 0 {
		t.Fatalf("eval crypto.reveal(%q) returned no result", field)
	}
	value, ok := rs[0].Expressions[0].Value.(string)
	if !ok {
		t.Fatalf("crypto.reveal(%q) result is %T, want string", field, rs[0].Expressions[0].Value)
	}
	return value
}

// TestRevealS3CryptoCache 验证 S3Crypto 解密成功，且同一数据内多条规则只下载一次。
func TestRevealS3CryptoCache(t *testing.T) {
	Convey("Test crypto.reveal S3Crypto cache", t, func() {
		loader := &fakeObjectLoader{contents: map[string]string{"default.body-key": "xx-top-secret-yy"}}
		engine, db := newRevealEngine(t, loader.load, 1024)
		insertRevealRule(t, db, "body-a", `package zki

tags contains "body-a" if {
	contains(crypto.reveal("body"), "top-secret")
}`)
		insertRevealRule(t, db, "body-b", `package zki

tags contains "body-b" if {
	crypto.reveal("body") == "xx-top-secret-yy"
}`)
		model := &revealTestModel{Tenant: "default", Body: serializer.NewS3Crypto("default.body-key")}

		Convey("组级识别：两条规则共享一次下载", func() {
			tags, err := engine.Recognize(context.Background(), model)
			So(err, ShouldBeNil)
			So(tags, ShouldResemble, []string{"body-a", "body-b"})
			So(loader.count(), ShouldEqual, 1)
		})

		Convey("逐规则明细评估：组级查询与各规则共享一次下载", func() {
			result, err := engine.RecognizeWithDetail(context.Background(), model)
			So(err, ShouldBeNil)
			So(result.Tags, ShouldResemble, []string{"body-a", "body-b"})
			So(loader.count(), ShouldEqual, 1)
		})
	})
}

// TestRevealS3CryptoLimit 验证超过正文上限时内置函数报错，规则不命中。
func TestRevealS3CryptoLimit(t *testing.T) {
	Convey("Test crypto.reveal S3Crypto limit", t, func() {
		loader := &fakeObjectLoader{contents: map[string]string{"default.body-key": "0123456789"}}
		engine, db := newRevealEngine(t, loader.load, 4)
		insertRevealRule(t, db, "body-large", `package zki

tags contains "body-large" if {
	contains(crypto.reveal("body"), "0123")
}`)
		tags, err := engine.Recognize(context.Background(), &revealTestModel{
			Tenant: "default",
			Body:   serializer.NewS3Crypto("default.body-key"),
		})
		So(err, ShouldBeNil)
		So(tags, ShouldBeEmpty)
	})
}

// TestRevealNonDecryptableField 验证不可解密字段与对象缺失均令规则不命中：
// 不可解密字段在字段计划解析阶段即报错，对象缺失时 reveal 得到空串。
// 未注入 S3 运行时的场景见 TestRevealRuntimeMissing。
func TestRevealNonDecryptableField(t *testing.T) {
	Convey("Test crypto.reveal non-decryptable field", t, func() {
		loader := &fakeObjectLoader{contents: map[string]string{"default.other-key": "content"}}
		engine, db := newRevealEngine(t, loader.load, 1024)
		insertRevealRule(t, db, "plain-field", `package zki

tags contains "plain-field" if {
	crypto.reveal("method") == "GET"
}`)
		insertRevealRule(t, db, "missing-object", `package zki

tags contains "missing-object" if {
	contains(crypto.reveal("body"), "content")
}`)
		tags, err := engine.Recognize(context.Background(), &revealTestModel{
			Tenant: "default",
			Method: "GET",
			Body:   serializer.NewS3Crypto("default.body-key"),
		})
		So(err, ShouldBeNil)
		So(tags, ShouldBeEmpty)
		// 对象确实被读取了一次（键存在性由读取器返回空内容表达），但规则不命中
		So(loader.count(), ShouldEqual, 1)
	})
}

// TestRevealRuntimeMissing 验证未注入 S3 运行时（引擎无 loader）时 S3Crypto 规则不命中。
func TestRevealRuntimeMissing(t *testing.T) {
	Convey("Test crypto.reveal runtime missing", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		db := testdb.Core(t)
		engine := tagengine.NewEngine(db, logger)
		insertRevealRule(t, db, "no-runtime", `package zki

tags contains "no-runtime" if {
	contains(crypto.reveal("body"), "content")
}`)
		tags, err := engine.Recognize(context.Background(), &revealTestModel{
			Tenant: "default",
			Body:   serializer.NewS3Crypto("default.body-key"),
		})
		So(err, ShouldBeNil)
		So(tags, ShouldBeEmpty)
	})
}
