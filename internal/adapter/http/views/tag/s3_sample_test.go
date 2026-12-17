package tag

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/utils"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	pkgutils "zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// TestSampleObjectKey 样例 S3 body 副本对象键格式。
func TestSampleObjectKey(t *testing.T) {
	Convey("测试样例 body 副本对象键格式", t, func() {
		Convey("按 sample/{model}/{uid}/{tenant}.{field}.{ext} 拼接", func() {
			// 模型段为可打标模型键的原值（完整类型键），与样例接口落库的 model 列同源
			key := sampleObjectKey("acme", models.TaggableModelKeyHttpTransport, "abc-123", "reqBody")
			So(key, ShouldEqual, "sample/"+string(models.TaggableModelKeyHttpTransport)+"/abc-123/acme.reqBody."+combine.FileExt)

			// 键内租户与字段可被解析回原值（对象级授权依赖这一约定）
			tenant, ok := s3.ObjectKeyTenant(key)
			So(ok, ShouldBeTrue)
			So(tenant, ShouldEqual, "acme")
			field, ok := s3.ObjectKeyField(key)
			So(ok, ShouldBeTrue)
			So(field, ShouldEqual, "reqBody")
		})
	})
}

// TestSampleBodyObjectKeys 样例 body 对象键提取逻辑。
func TestSampleBodyObjectKeys(t *testing.T) {
	// httpTransportKey 为 HttpTransport 模型的可打标模型键（样例接口 model 入参）
	httpTransportKey := models.TaggableModelKey(pkgutils.MustTypeKey(&network.HttpTransport{}))
	Convey("测试样例 body 对象键提取", t, func() {
		Convey("http-transport 提取 reqBody/rspBody 两个对象键", func() {
			keys, err := SampleBodyObjectKeys(httpTransportKey, map[string]any{
				"reqBody": "body/request/acme.aaa.zkcn",
				"rspBody": "body/response/acme.bbb.zkcn",
			})
			So(err, ShouldBeNil)
			So(keys, ShouldResemble, map[string]string{
				"reqBody": "body/request/acme.aaa.zkcn",
				"rspBody": "body/response/acme.bbb.zkcn",
			})
		})

		Convey("http2-transport 同样提取 reqBody/rspBody 两个对象键", func() {
			keys, err := SampleBodyObjectKeys(models.TaggableModelKeyHttp2Transport, map[string]any{
				"reqBody": "body/request/acme.h2req.zkcn",
				"rspBody": "body/response/acme.h2rsp.zkcn",
			})
			So(err, ShouldBeNil)
			So(keys, ShouldResemble, map[string]string{
				"reqBody": "body/request/acme.h2req.zkcn",
				"rspBody": "body/response/acme.h2rsp.zkcn",
			})
		})

		Convey("字段缺失时跳过，返回空集合", func() {
			keys, err := SampleBodyObjectKeys(httpTransportKey, map[string]any{
				"method": "POST",
			})
			So(err, ShouldBeNil)
			So(keys, ShouldBeEmpty)
		})

		Convey("空字符串对象键（空 body）跳过", func() {
			keys, err := SampleBodyObjectKeys(httpTransportKey, map[string]any{
				"reqBody": "",
				"rspBody": "body/response/bbb.zkcn",
			})
			So(err, ShouldBeNil)
			So(keys, ShouldResemble, map[string]string{
				"rspBody": "body/response/bbb.zkcn",
			})
		})

		Convey("字段值非字符串返回错误", func() {
			_, err := SampleBodyObjectKeys(httpTransportKey, map[string]any{
				"reqBody": 123,
			})
			So(err, ShouldNotBeNil)
		})

		Convey("未注册 S3 字段的模型返回空集合", func() {
			keys, err := SampleBodyObjectKeys(models.TaggableModelKey("some-other-model"), map[string]any{
				"reqBody": "body/request/aaa.zkcn",
			})
			So(err, ShouldBeNil)
			So(keys, ShouldBeEmpty)
		})
	})
}

// trafficBodyAuthzContext 构造仅含租户的 gin 上下文，供仍以 *gin.Context 取租户的
// 对象键授权测试使用（如 dry-run 的 sensitiveObjectAuthorizer）：
// 对象级授权只做「键内租户 vs 请求租户」的内存比对，不依赖数据库。
// Request 必须赋值：gin.Context 的 context.Context 方法委托给 c.Request。
func trafficBodyAuthzContext(tenant string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	c.Set(middlewares.TenantCtxName, tenant)
	return c
}

// TestAuthorizeTrafficBodyObject 验证流量正文对象键的对象级授权：
// 对象键内租户与请求租户一致才放行，跨租户 / 跨字段 / 非白名单前缀一律拒绝。
func TestAuthorizeTrafficBodyObject(t *testing.T) {
	const (
		ownerTenant = "acme"
		otherTenant = "globex"
	)
	httpTransportKey := models.ModelKey(pkgutils.MustTypeKey(&network.HttpTransport{}))
	// 键末段以「{tenant}.」开头：body 键为 {ns}.{hash}.{ext}，样例键为 {ns}.{field}.{ext}
	reqKey := "body/request/" + ownerTenant + ".1111." + combine.FileExt
	rspKey := "body/response/" + ownerTenant + ".2222." + combine.FileExt
	sampleReqKey := "sample/http-transport/3333/" + ownerTenant + ".reqBody." + combine.FileExt
	sampleRspKey := "sample/http-transport/3333/" + ownerTenant + ".rspBody." + combine.FileExt
	// 旧式无租户段的对象键：本项目不考虑历史兼容，应被拒绝
	legacyKey := "body/request/legacyhash." + combine.FileExt

	Convey("测试流量正文对象键对象级授权", t, func() {
		cases := []struct {
			desc      string
			tenant    string
			model     models.ModelKey
			field     string
			objectKey string
			allowed   bool
		}{
			{"本租户的请求正文对象键放行", ownerTenant, httpTransportKey, "reqBody", reqKey, true},
			{"h2 传输模型同样放行", ownerTenant, models.ModelKeyHttp2Transport, "reqBody", reqKey, true},
			{"跨租户请求正文对象键被拒", otherTenant, httpTransportKey, "reqBody", reqKey, false},
			{"跨租户响应正文对象键被拒", otherTenant, httpTransportKey, "rspBody", rspKey, false},
			{"字段与前缀不符被拒（请求键当响应体读）", ownerTenant, httpTransportKey, "rspBody", reqKey, false},
			{"字段与前缀不符被拒（响应键当请求体读）", ownerTenant, httpTransportKey, "reqBody", rspKey, false},
			{"本租户的样例副本放行", ownerTenant, httpTransportKey, "reqBody", sampleReqKey, true},
			{"跨租户样例副本被拒", otherTenant, httpTransportKey, "reqBody", sampleReqKey, false},
			{"样例键内字段与请求字段不符被拒", ownerTenant, httpTransportKey, "reqBody", sampleRspKey, false},
			{"非白名单前缀被拒（pcap）", ownerTenant, httpTransportKey, "reqBody", "pcap/4444.pcap", false},
			{"含路径回溯片段的对象键被拒", ownerTenant, httpTransportKey, "reqBody", "body/request/../../x." + combine.FileExt, false},
			{"以 / 开头的对象键被拒", ownerTenant, httpTransportKey, "reqBody", "/" + reqKey, false},
			{"缺租户段的旧式对象键被拒", ownerTenant, httpTransportKey, "reqBody", legacyKey, false},
			{"未登记模型被拒", ownerTenant, "zhongkuisec.com/zhongkui/internal/models/unknown.Foo", "reqBody", reqKey, false},
			{"非正文类字段被拒", ownerTenant, httpTransportKey, "reqHdrCookie", reqKey, false},
		}
		for _, tc := range cases {
			So(
				utils.AuthorizeTrafficBodyObject(tc.tenant, tc.model, tc.field, tc.objectKey),
				shouldBeAuthzResult, tc.allowed,
			)
		}
	})
}

// shouldBeAuthzResult 自定义断言：expected 为「是否应放行」。
// 放行要求返回 nil，拒绝要求返回与 404 单例相同的 CodeError（不泄露对象键存在性）；
// 返回其它错误视为失败。
func shouldBeAuthzResult(actual interface{}, expected ...interface{}) string {
	allowed, ok := expected[0].(bool)
	if !ok {
		return "shouldBeAuthzResult requires a bool expectation"
	}
	codeErr, _ := actual.(*response.CodeError)
	if allowed {
		if codeErr != nil {
			return fmt.Sprintf("expected authorization to pass, got %v", codeErr)
		}
		return ""
	}
	if codeErr != response.ErrDefaultPageNotFound {
		return fmt.Sprintf("expected 404 page-not-found, got %v", actual)
	}
	return ""
}
