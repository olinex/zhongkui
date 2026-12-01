package tag

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views/utils"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/tagengine"
)

// TestSampleObjectKey 样例 S3 body 副本对象键格式。
func TestSampleObjectKey(t *testing.T) {
	Convey("测试样例 body 副本对象键格式", t, func() {
		Convey("按 sample/{model}/{uid}/{namespace}.{field}.{ext} 拼接", func() {
			key := sampleObjectKey("acme", "http-transport", "abc-123", "reqBody")
			So(key, ShouldEqual, "sample/http-transport/abc-123/acme.reqBody."+combine.FileExt)

			// 键内命名空间与字段可被解析回原值（对象级授权依赖这一约定）
			namespace, ok := s3.ObjectKeyNamespace(key)
			So(ok, ShouldBeTrue)
			So(namespace, ShouldEqual, "acme")
			field, ok := s3.ObjectKeyField(key)
			So(ok, ShouldBeTrue)
			So(field, ShouldEqual, "reqBody")
		})
	})
}

// TestSampleBodyObjectKeys 样例 body 对象键提取逻辑。
func TestSampleBodyObjectKeys(t *testing.T) {
	// httpTransportKey 为 HttpTransport 模型的 tagengine 类型键（样例接口 model 入参）
	httpTransportKey := tagengine.MustTypeKey(&network.HttpTransport{})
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
			keys, err := SampleBodyObjectKeys("some-other-model", map[string]any{
				"reqBody": "body/request/aaa.zkcn",
			})
			So(err, ShouldBeNil)
			So(keys, ShouldBeEmpty)
		})
	})
}

// trafficBodyAuthzContext 构造仅含命名空间的 gin 上下文，供仍以 *gin.Context 取命名空间的
// 对象键授权测试使用（如 dry-run 的 sensitiveObjectAuthorizer）：
// 对象级授权只做「键内命名空间 vs 请求命名空间」的内存比对，不依赖数据库。
// Request 必须赋值：gin.Context 的 context.Context 方法委托给 c.Request。
func trafficBodyAuthzContext(namespace string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	c.Set(middlewares.NamespaceCtxName, namespace)
	return c
}

// TestAuthorizeTrafficBodyObject 验证流量正文对象键的对象级授权：
// 对象键内命名空间与请求命名空间一致才放行，跨命名空间 / 跨字段 / 非白名单前缀一律拒绝。
func TestAuthorizeTrafficBodyObject(t *testing.T) {
	const (
		ownerNamespace = "acme"
		otherNamespace = "globex"
	)
	httpTransportKey := tagengine.MustTypeKey(&network.HttpTransport{})
	// 键末段以「{namespace}.」开头：body 键为 {ns}.{hash}.{ext}，样例键为 {ns}.{field}.{ext}
	reqKey := "body/request/" + ownerNamespace + ".1111." + combine.FileExt
	rspKey := "body/response/" + ownerNamespace + ".2222." + combine.FileExt
	sampleReqKey := "sample/http-transport/3333/" + ownerNamespace + ".reqBody." + combine.FileExt
	sampleRspKey := "sample/http-transport/3333/" + ownerNamespace + ".rspBody." + combine.FileExt
	// 旧式无命名空间段的对象键：本项目不考虑历史兼容，应被拒绝
	legacyKey := "body/request/legacyhash." + combine.FileExt

	Convey("测试流量正文对象键对象级授权", t, func() {
		cases := []struct {
			desc      string
			namespace string
			model     string
			field     string
			objectKey string
			allowed   bool
		}{
			{"本命名空间的请求正文对象键放行", ownerNamespace, httpTransportKey, "reqBody", reqKey, true},
			{"注册名形式同样放行", ownerNamespace, "http-transport", "rspBody", rspKey, true},
			{"跨命名空间请求正文对象键被拒", otherNamespace, httpTransportKey, "reqBody", reqKey, false},
			{"跨命名空间响应正文对象键被拒", otherNamespace, httpTransportKey, "rspBody", rspKey, false},
			{"字段与前缀不符被拒（请求键当响应体读）", ownerNamespace, httpTransportKey, "rspBody", reqKey, false},
			{"字段与前缀不符被拒（响应键当请求体读）", ownerNamespace, httpTransportKey, "reqBody", rspKey, false},
			{"本命名空间的样例副本放行", ownerNamespace, httpTransportKey, "reqBody", sampleReqKey, true},
			{"跨命名空间样例副本被拒", otherNamespace, httpTransportKey, "reqBody", sampleReqKey, false},
			{"样例键内字段与请求字段不符被拒", ownerNamespace, httpTransportKey, "reqBody", sampleRspKey, false},
			{"非白名单前缀被拒（pcap）", ownerNamespace, httpTransportKey, "reqBody", "pcap/4444.pcap", false},
			{"含路径回溯片段的对象键被拒", ownerNamespace, httpTransportKey, "reqBody", "body/request/../../x." + combine.FileExt, false},
			{"以 / 开头的对象键被拒", ownerNamespace, httpTransportKey, "reqBody", "/" + reqKey, false},
			{"缺命名空间段的旧式对象键被拒", ownerNamespace, httpTransportKey, "reqBody", legacyKey, false},
			{"未登记模型被拒", ownerNamespace, "zhongkuisec.com/zhongkui/internal/models/unknown.Foo", "reqBody", reqKey, false},
			{"非正文类字段被拒", ownerNamespace, httpTransportKey, "reqHdrCookie", reqKey, false},
		}
		for _, tc := range cases {
			So(
				utils.AuthorizeTrafficBodyObject(tc.namespace, tc.model, tc.field, tc.objectKey),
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
