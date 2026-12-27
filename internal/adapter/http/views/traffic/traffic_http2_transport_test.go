package traffic

import (
	// 标准库
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// http2TestReqHeaderPlaintext 测试用请求头明文片段，用于断言响应中不出现明文。
const http2TestReqHeaderPlaintext = "Bearer secret-token"

// setupTrafficHttp2TestRouter 创建明文 HTTP/2 路由测试引擎：
// 注入 i18n、raw 库与真实租户中间件，与生产装配保持一致。
func setupTrafficHttp2TestRouter(rawDB, coreDB *database.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTrafficTestLocalizer())
		c.Set(response.TranslatorCtxName, newTrafficTestTranslator())
		c.Next()
	})
	r.Use(middlewares.TenantResolveMiddleware(&config.TenantConfig{
		HeaderName: "X-Tenant",
		QueryName:  "tenant",
		CookieName: "tenant",
	}))
	r.Use(middlewares.TenantMiddleware())
	// raw 库与核心库经注册期依赖注入：详情接口需读核心库解析标签规则归属
	deps := views.Deps{Raw: views.NewDBDeps(rawDB), Core: views.NewDBDeps(coreDB)}

	r.POST("/traffic/http2-transport/list", views.Bind(deps, Http2TransportListGet))
	r.POST("/traffic/http2-transport/detail", views.Bind(deps, Http2TransportDetailGet))
	return r
}

// insertHttp2TransportRow 在 raw 库落一条明文 HTTP/2 流明细行。
// 头/尾写入有序 JSON 明文后由 crypto serializer 加密落库，正文写入 S3 对象键，
// 使列表/详情断言可区分「密文」「对象键」「明文 JSON」三类字段。
func insertHttp2TransportRow(rawDB *database.DB, id serializer.HexUUID, tenant string, at time.Time) {
	clientIP, err := serializer.NewIPAddr("192.168.1.100")
	if err != nil {
		panic("failed to parse test IP address: " + err.Error())
	}
	serverIP, err := serializer.NewIPAddr("10.0.0.8")
	if err != nil {
		panic("failed to parse test IP address: " + err.Error())
	}
	row := &network.Http2Transport{
		RowMeta:       network.RowMeta{ID: id},
		BaseMeta:      network.BaseMeta{Tenant: tenant, Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		// 标识列带非空 CHECK：未识别的流量按匿名标识落库
		IdentityMeta: network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
		Http2Connection: network.Http2Connection{
			ClientIP:    *clientIP,
			ClientPort:  51234,
			ServerIP:    *serverIP,
			ServerPort:  8443,
			TCPStreamID: "0123456789abcdef",
		},
		Http2Stream: network.Http2Stream{StreamID: 1, ReqEndStream: true, RspEndStream: true},
		Http2Request: network.Http2Request{
			Method:    "GET",
			Scheme:    "https",
			Authority: "api.example.com",
			Path:      "/admin/users",
			URL:       "https://api.example.com/admin/users",
			Queries:   datatypes.JSON("{}"),
			ReqHeaders: network.NewHttp2Headers(map[string][]string{
				":method":       {"GET"},
				"authorization": {http2TestReqHeaderPlaintext},
			}),
			Http2RequestBody: network.Http2RequestBody{
				ReqBody:       serializer.NewS3Crypto("body/request/" + tenant + ".req.bin"),
				ReqBodyHash:   serializer.NewHashDigest("reqdigest"),
				ReqBodyLength: 12,
			},
		},
		Http2Response: network.Http2Response{
			RspStatusCode: 200,
			RspHeaders: network.NewHttp2Headers(map[string][]string{
				":status":      {"200"},
				"content-type": {"application/json"},
			}),
			Http2ResponseBody: network.Http2ResponseBody{
				RspBody:       serializer.NewS3Crypto("body/response/" + tenant + ".rsp.bin"),
				RspBodyHash:   serializer.NewHashDigest("rspdigest"),
				RspBodyLength: 34,
			},
		},
		Http2Timing:     network.NewHttp2Timing(at, at, at, at, true),
		Http2FrameStats: network.Http2FrameStats{ClientSettings: `{"MAX_FRAME_SIZE":["16384"]}`, ServerSettings: `{"MAX_CONCURRENT_STREAMS":["100"]}`},
	}
	if err := rawDB.Create(row).Error; err != nil {
		panic("failed to insert http2 transport row: " + err.Error())
	}
}

// TestHttp2TransportListGetSearchInBinding 验证明文 HTTP/2 列表请求体与后端契约的一致性：
// createdAt 范围必填（分区裁剪）、timestamp 选填、租户不作为搜索过滤字段。
func TestHttp2TransportListGetSearchInBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("明文 HTTP/2 列表请求体绑定契约", t, func() {
		Convey("仅提供 createdAt 范围应绑定成功（timestamp 选填）", func() {
			body := `{
				"page": 1,
				"pageSize": 10,
				"filterBy": {
					"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
					"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"}
				}
			}`

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
			c.Request.Header.Set("Content-Type", "application/json")

			var in views.Http2TransportListGetSearchIn
			So(defaults.Set(&in), ShouldBeNil)
			So(c.ShouldBindBodyWithJSON(&in), ShouldBeNil)
			So(in.FilterBy.TimestampFrom, ShouldBeNil)
			So(in.FilterBy.CreatedAtFrom.Value, ShouldEqual, time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC))
		})

		Convey("缺失 createdAt 必填项应返回验证错误", func() {
			body := `{
				"page": 1,
				"pageSize": 10,
				"filterBy": {
					"timestampFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"}
				}
			}`

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
			c.Request.Header.Set("Content-Type", "application/json")

			var in views.Http2TransportListGetSearchIn
			So(defaults.Set(&in), ShouldBeNil)
			So(c.ShouldBindBodyWithJSON(&in), ShouldNotBeNil)
		})

		Convey("请求体中的 tenant 不作为过滤字段", func() {
			body := `{
				"page": 1,
				"pageSize": 10,
				"filterBy": {
					"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
					"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"},
					"tenant": {"action": "eq", "value": "tenant-b"}
				}
			}`

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
			c.Request.Header.Set("Content-Type", "application/json")

			var in views.Http2TransportListGetSearchIn
			So(defaults.Set(&in), ShouldBeNil)
			So(c.ShouldBindBodyWithJSON(&in), ShouldBeNil)
			_, ok := in.GetFilterBy()["tenant"]
			So(ok, ShouldBeFalse)
		})
	})
}

// TestHttp2TransportOutProjectionContract 静态校验 h2 列表 Out 的投影与字段元信息契约：
// 白名单与 Out JSON 键集合双向一致；头/尾为 crypto、正文为 s3、settings 为 json；
// ResolveSelectColumns 仅在 fields 命中白名单时投影列。
func TestHttp2TransportOutProjectionContract(t *testing.T) {
	Convey("明文 HTTP/2 列表 Out 投影契约", t, func() {
		var in views.Http2TransportListGetSearchIn

		Convey("白名单与 Out JSON 键集合双向一致", func() {
			options := in.GetOptions()
			So(options, ShouldNotBeNil)
			outKeys := http2OutJSONKeys(reflect.TypeOf(Http2TransportListGetListItemOut{}))
			for _, field := range options.Fields {
				_, ok := outKeys[field]
				So(ok, ShouldBeTrue)
			}
			whitelist := make(map[string]struct{}, len(options.Fields))
			for _, field := range options.Fields {
				whitelist[field] = struct{}{}
			}
			for key := range outKeys {
				_, ok := whitelist[key]
				So(ok, ShouldBeTrue)
			}
		})

		Convey("头/尾为密文、正文为 S3 对象键、settings 为明文 JSON", func() {
			kinds := make(map[string]views.Kind)
			for _, meta := range views.GetStructFields(reflect.TypeOf(Http2TransportListGetListItemOut{})) {
				kinds[meta.Name] = meta.Kind
			}
			So(kinds["reqHeaders"], ShouldEqual, views.KindCrypto)
			So(kinds["reqTrailers"], ShouldEqual, views.KindCrypto)
			So(kinds["rspHeaders"], ShouldEqual, views.KindCrypto)
			So(kinds["rspTrailers"], ShouldEqual, views.KindCrypto)
			So(kinds["reqBody"], ShouldEqual, views.KindS3)
			So(kinds["rspBody"], ShouldEqual, views.KindS3)
			So(kinds["clientSettings"], ShouldEqual, views.KindJSON)
			So(kinds["serverSettings"], ShouldEqual, views.KindJSON)
		})

		Convey("ResolveSelectColumns 仅解析白名单内字段且不强制含 id", func() {
			So(in.ResolveSelectColumns(), ShouldBeNil)
			in.Fields = []string{"method", "path", "unknown"}
			columns := in.ResolveSelectColumns()
			So(columns, ShouldResemble, []string{"method", "path"})
		})
	})
}

// TestHttp2TransportTenantIsolationAndProjection 验证明文 HTTP/2 列表与详情的
// 租户隔离、字段投影、加密/S3/JSON 字段下发形态与时间范围必填校验。
func TestHttp2TransportTenantIsolationAndProjection(t *testing.T) {
	Convey("测试明文 HTTP/2 租户隔离与投影", t, func() {
		rawDB := testdb.Raw(t)
		coreDB := testdb.Core(t)
		restore := withTrafficTenantCache("tenant-a", "tenant-b", middlewares.DefaultTenant)
		defer restore()

		r := setupTrafficHttp2TestRouter(rawDB, coreDB)
		now := time.Now().UTC()
		from, to := now.Add(-time.Hour), now.Add(time.Hour)

		idA := serializer.NewHexUUIDv4()
		idB := serializer.NewHexUUIDv4()
		insertHttp2TransportRow(rawDB, idA, "tenant-a", now)
		insertHttp2TransportRow(rawDB, idB, "tenant-b", now)

		Convey("列表只返回中间件租户数据", func() {
			w := doTrafficTenantRequest(r, "/traffic/http2-transport/list", trafficListBody(from, to), "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["tenant"], ShouldEqual, "tenant-a")
			So(items[0]["authority"], ShouldEqual, "api.example.com")
			// 标识列随流量输出：种子数据未命中身份规则，取值为匿名标识
			So(items[0]["clientId"], ShouldEqual, network.IdentityAnonymous)
			So(items[0]["userId"], ShouldEqual, network.IdentityAnonymous)
		})

		Convey("列表缺少 createdAt 范围时拒绝查询", func() {
			body := map[string]any{"page": 1, "pageSize": 10}
			w := doTrafficTenantRequest(r, "/traffic/http2-transport/list", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("fields 投影只返回指定列且 total 契约不变", func() {
			body := trafficListBody(from, to)
			body["fields"] = []string{"id", "method", "path", "rspStatusCode"}
			w := doTrafficTenantRequest(r, "/traffic/http2-transport/list", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0], ShouldHaveLength, 4)
			So(items[0]["id"], ShouldEqual, idA.String())
			So(items[0]["method"], ShouldEqual, "GET")
			So(items[0]["path"], ShouldEqual, "/admin/users")
			So(items[0]["rspStatusCode"], ShouldEqual, 200)

			// 未请求 id 时不输出 id（与 h1 一致：投影不强制补 id 列）
			body["fields"] = []string{"method", "path"}
			w = doTrafficTenantRequest(r, "/traffic/http2-transport/list", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			_, items = decodeTrafficListResponse(t, w)
			So(items, ShouldHaveLength, 1)
			So(items[0], ShouldHaveLength, 2)
			_, hasID := items[0]["id"]
			So(hasID, ShouldBeFalse)
		})

		Convey("加密字段以密文返回、S3 字段返回对象键、settings 为 JSON 文本", func() {
			w := doTrafficTenantRequest(r, "/traffic/http2-transport/list", trafficListBody(from, to), "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			_, items := decodeTrafficListResponse(t, w)
			So(items, ShouldHaveLength, 1)

			reqHeaders, ok := items[0]["reqHeaders"].(string)
			So(ok, ShouldBeTrue)
			So(reqHeaders, ShouldNotBeEmpty)
			decoded, err := base64.StdEncoding.DecodeString(reqHeaders)
			So(err, ShouldBeNil)
			So(string(decoded), ShouldNotContainSubstring, http2TestReqHeaderPlaintext)
			// 整行响应不得出现头/尾明文
			So(w.Body.String(), ShouldNotContainSubstring, http2TestReqHeaderPlaintext)

			So(items[0]["reqBody"], ShouldEqual, "body/request/tenant-a.req.bin")
			So(items[0]["rspBody"], ShouldEqual, "body/response/tenant-a.rsp.bin")
			So(items[0]["clientSettings"], ShouldEqual, `{"MAX_FRAME_SIZE":["16384"]}`)
			So(items[0]["serverSettings"], ShouldEqual, `{"MAX_CONCURRENT_STREAMS":["100"]}`)
		})

		Convey("详情伪造 tenant 命中不到他租户数据", func() {
			body := map[string]any{"tenant": "tenant-b", "id": idB.String()}
			w := doTrafficTenantRequest(r, "/traffic/http2-transport/detail", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("详情按中间件租户命中本租户全字段", func() {
			w := doTrafficTenantRequest(r, "/traffic/http2-transport/detail", map[string]any{"id": idA.String()}, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data map[string]any `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data["tenant"], ShouldEqual, "tenant-a")
			So(resp.Data["streamID"], ShouldEqual, 1)
			So(resp.Data["reqBody"], ShouldEqual, "body/request/tenant-a.req.bin")
			So(resp.Data["rspBody"], ShouldEqual, "body/response/tenant-a.rsp.bin")
			So(resp.Data["clientSettings"], ShouldEqual, `{"MAX_FRAME_SIZE":["16384"]}`)
			// 详情同样输出标识列
			So(resp.Data["clientId"], ShouldEqual, network.IdentityAnonymous)
			So(resp.Data["userId"], ShouldEqual, network.IdentityAnonymous)
			reqHeaders, ok := resp.Data["reqHeaders"].(string)
			So(ok, ShouldBeTrue)
			So(reqHeaders, ShouldNotBeEmpty)
			So(w.Body.String(), ShouldNotContainSubstring, http2TestReqHeaderPlaintext)
		})
	})
}

// http2OutJSONKeys 递归收集结构体的全部 JSON 键（匿名嵌入展开、跳过 json:"-"）。
func http2OutJSONKeys(t reflect.Type) map[string]struct{} {
	keys := make(map[string]struct{})
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return keys
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.Anonymous {
			embedded := field.Type
			for embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				for key := range http2OutJSONKeys(embedded) {
					keys[key] = struct{}{}
				}
				continue
			}
		}
		if field.PkgPath != "" {
			continue
		}
		name := field.Name
		if tag, ok := field.Tag.Lookup("json"); ok {
			if idx := strings.Index(tag, ","); idx != -1 {
				tag = tag[:idx]
			}
			switch tag {
			case "-":
				continue
			case "":
			default:
				name = tag
			}
		}
		keys[name] = struct{}{}
	}
	return keys
}
