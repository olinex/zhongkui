package traffic

import (
	// 标准库
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"
	en2 "github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	. "github.com/smartystreets/goconvey/convey"
	"golang.org/x/text/language"
	"gorm.io/datatypes"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/config"
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
)

// newTrafficTestLocalizer 创建流量测试所需的 i18n 本地化器。
func newTrafficTestLocalizer() *i18n.Localizer {
	bundle := i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	bundle.MustParseMessageFileBytes([]byte(`
code.200 = "ok"
code.400 = "bad request"
code.404 = "not found"
code.500 = "internal server error"
code.1002 = "bad body"
code.1009 = "namespace not exist"
error.pageSize = "page size must be less than %d"
`), "en.toml")
	return i18n.NewLocalizer(bundle, "en")
}

// newTrafficTestTranslator 创建流量测试所需的参数校验翻译器。
func newTrafficTestTranslator() ut.Translator {
	uni := ut.New(en2.New())
	trans, _ := uni.GetTranslator("en")
	return trans
}

// withTrafficNamespaceCache 用指定命名空间替换全局命名空间缓存，测试结束后恢复。
func withTrafficNamespaceCache(namespaces ...string) func() {
	original := core.Cache
	cache := core.NewNamespaceCache()
	for _, ns := range namespaces {
		cache.Add(ns)
	}
	core.Cache = cache
	return func() { core.Cache = original }
}

// setupTrafficNamespaceTestRouter 创建流量路由测试引擎：
// 注入 i18n、raw 库与真实 NamespaceMiddleware，验证命名空间按请求头 → query → Cookie 解析。
func setupTrafficNamespaceTestRouter(rawDB *database.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTrafficTestLocalizer())
		c.Set(response.TranslatorCtxName, newTrafficTestTranslator())
		c.Next()
	})
	r.Use(middlewares.NamespaceMiddleware(&config.NamespaceConfig{
		HeaderName: "X-Namespace",
		QueryName:  "namespace",
		CookieName: "namespace",
	}))
	// 命名空间提取只负责解析；租户校验（存在性 / 暂停）由 TenantMiddleware 承担
	r.Use(middlewares.TenantMiddleware())
	// raw 库经注册期依赖注入（请求作用域绑定由 deps.Raw.Database(c) 保证），与生产装配一致
	deps := views.Deps{Raw: views.NewDBDeps(rawDB)}

	r.POST("/traffic/ipv4-tcp/list", views.Bind(deps, Ipv4TcpListGet))
	r.POST("/traffic/ipv4-tcp/detail", views.Bind(deps, Ipv4TcpDetailGet))
	r.POST("/traffic/http-transport/list", views.Bind(deps, HttpTransportListGet))
	r.POST("/traffic/http-transport/detail", views.Bind(deps, HttpTransportDetailGet))
	r.POST("/traffic/http-transport/stack/list", views.Bind(deps, HttpTransportStackListGet))
	return r
}

// doTrafficNamespaceRequest 发送一次流量请求，可选设置 X-Namespace 请求头；
// 额外传入 cookieNamespace 时同时写入 namespace Cookie，用于验证 Cookie 不是命名空间来源。
func doTrafficNamespaceRequest(r *gin.Engine, path string, body any, namespace string, cookieNamespace ...string) *httptest.ResponseRecorder {
	data, err := json.Marshal(body)
	if err != nil {
		panic("failed to marshal traffic test body: " + err.Error())
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	if namespace != "" {
		req.Header.Set("X-Namespace", namespace)
	}
	if len(cookieNamespace) > 0 && cookieNamespace[0] != "" {
		req.AddCookie(&http.Cookie{Name: "namespace", Value: cookieNamespace[0]})
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// trafficListBody 构造时间范围必填的流量列表请求体。
func trafficListBody(from, to time.Time) map[string]any {
	return map[string]any{
		"page":     1,
		"pageSize": 10,
		"filterBy": map[string]any{
			"createdAtFrom": map[string]any{"action": "gte", "value": from.Format(time.RFC3339)},
			"createdAtTo":   map[string]any{"action": "lte", "value": to.Format(time.RFC3339)},
		},
	}
}

// decodeTrafficListResponse 解析列表响应，返回总数与条目。
func decodeTrafficListResponse(t *testing.T, w *httptest.ResponseRecorder) (uint, []map[string]any) {
	t.Helper()
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Total uint             `json:"total"`
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode traffic list response: %v", err)
	}
	return resp.Data.Total, resp.Data.Items
}

// insertIpv4TCPRow 在 raw 库落一条 IPv4 TCP 明细行。
// 只写入隔离断言依赖的基础列，其余列交由 ClickHouse 默认值填充，
// 避免测试因无关的模型列演进（如链路类型）而失败。
func insertIpv4TCPRow(rawDB *database.DB, id serializer.HexUUID, namespace string, at time.Time) {
	if err := rawDB.Exec(
		`INSERT INTO packet_ipv4_tcps (id, namespace, capture, version, session_id, timestamp, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, namespace, "capture-a", "1.0", serializer.NewHexUUIDv4(), at, at,
	).Error; err != nil {
		panic("failed to insert ipv4 tcp row: " + err.Error())
	}
}

// insertHttpTransportRow 在 raw 库落一条 HTTP 传输明细行（仅填充隔离断言所需字段）。
func insertHttpTransportRow(rawDB *database.DB, id serializer.HexUUID, namespace string, at time.Time) {
	clientIP, err := serializer.NewIPAddr("192.168.1.100")
	if err != nil {
		panic("failed to parse test IP address: " + err.Error())
	}
	serverIP, err := serializer.NewIPAddr("10.0.0.8")
	if err != nil {
		panic("failed to parse test IP address: " + err.Error())
	}
	row := &network.HttpTransport{
		RowMeta:       network.RowMeta{ID: id},
		BaseMeta:      network.BaseMeta{Namespace: namespace, Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		HttpBase: network.HttpBase{
			ClientIP:    *clientIP,
			ServerIP:    *serverIP,
			HttpVersion: "HTTP/1.1",
		},
		HttpURI: network.HttpURI{
			Host:    "api.example.com",
			Path:    "/admin/users",
			Queries: datatypes.JSON("{}"),
		},
		HttpRequestBody: network.HttpRequestBody{Method: "GET"},
		AppTailer: network.AppTailer{
			ClientStartTimestamp: at,
			ClientEndTimestamp:   at,
			ServerStartTimestamp: at,
			ServerEndTimestamp:   at,
		},
	}
	if err := rawDB.Create(row).Error; err != nil {
		panic("failed to insert http transport row: " + err.Error())
	}
}

// insertNetworkStackRow 在 raw 库落一条网络堆栈明细行（同一 traceID 在不同命名空间各一条）。
func insertNetworkStackRow(rawDB *database.DB, id serializer.HexUUID, namespace string, traceID serializer.HexUUID, at time.Time) {
	row := &network.NetworkStack{
		RowMeta:       network.RowMeta{ID: id},
		BaseMeta:      network.BaseMeta{Namespace: namespace, Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TraceMeta:     network.TraceMeta{TraceID: traceID},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		DirectionMeta: network.DirectionMeta{Cli2Srv: true},
	}
	if err := rawDB.Create(row).Error; err != nil {
		panic("failed to insert network stack row: " + err.Error())
	}
}

// TestIpv4TcpNamespaceIsolation 验证 IPv4 TCP 列表与详情的命名空间来源与优先级：
// 请求头 → query → Cookie 决定数据范围；请求体中的 namespace 既不作为筛选字段也不参与详情定位。
func TestIpv4TcpNamespaceIsolation(t *testing.T) {
	Convey("测试 IPv4 TCP 命名空间隔离", t, func() {
		rawDB := testdb.Raw(t)
		restore := withTrafficNamespaceCache("tenant-a", "tenant-b", middlewares.DefaultNamespace)
		defer restore()

		r := setupTrafficNamespaceTestRouter(rawDB)
		now := time.Now().UTC()
		from, to := now.Add(-time.Hour), now.Add(time.Hour)

		idA := serializer.NewHexUUIDv4()
		idB := serializer.NewHexUUIDv4()
		insertIpv4TCPRow(rawDB, idA, "tenant-a", now)
		insertIpv4TCPRow(rawDB, idB, "tenant-b", now)

		Convey("X-Namespace: tenant-a 只返回 tenant-a 数据", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list", trafficListBody(from, to), "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")
		})

		Convey("切换 X-Namespace 即切换数据范围", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list", trafficListBody(from, to), "tenant-b")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-b")
		})

		Convey("请求头优先于 query 参数（列表范围仍为 tenant-a）", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list?namespace=tenant-b", trafficListBody(from, to), "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")
		})

		Convey("请求头缺失时 query 参数决定列表范围", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list?namespace=tenant-b", trafficListBody(from, to), "")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-b")
		})

		Convey("请求头优先于 Cookie（列表范围仍为 tenant-a）", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list", trafficListBody(from, to), "tenant-a", "tenant-b")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")
		})

		Convey("请求头与 query 均缺失时 Cookie 决定列表范围", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list", trafficListBody(from, to), "", "tenant-b")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-b")
		})

		Convey("请求体伪造 namespace 不改变列表范围", func() {
			body := trafficListBody(from, to)
			body["filterBy"].(map[string]any)["namespace"] = map[string]any{"action": "eq", "value": "tenant-b"}
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/list", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")
		})

		Convey("详情按中间件命名空间定位，伪造 namespace 命中不到他租户数据", func() {
			body := map[string]any{"namespace": "tenant-b", "id": idB.String()}
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/detail", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("详情按中间件命名空间命中本租户数据", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/ipv4-tcp/detail", map[string]any{"id": idA.String()}, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data map[string]any `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data["namespace"], ShouldEqual, "tenant-a")
		})
	})
}

// TestHttpTransportNamespaceIsolation 验证 HTTP 传输列表、详情与网络堆栈列表的命名空间隔离。
func TestHttpTransportNamespaceIsolation(t *testing.T) {
	Convey("测试 HTTP 传输命名空间隔离", t, func() {
		rawDB := testdb.Raw(t)
		restore := withTrafficNamespaceCache("tenant-a", "tenant-b", middlewares.DefaultNamespace)
		defer restore()

		r := setupTrafficNamespaceTestRouter(rawDB)
		now := time.Now().UTC()
		from, to := now.Add(-time.Hour), now.Add(time.Hour)

		idA := serializer.NewHexUUIDv4()
		idB := serializer.NewHexUUIDv4()
		insertHttpTransportRow(rawDB, idA, "tenant-a", now)
		insertHttpTransportRow(rawDB, idB, "tenant-b", now)

		Convey("HTTP 列表只返回中间件命名空间数据", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/http-transport/list", trafficListBody(from, to), "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")
		})

		Convey("HTTP 详情伪造 namespace 命中不到他租户数据", func() {
			body := map[string]any{"namespace": "tenant-b", "id": idB.String()}
			w := doTrafficNamespaceRequest(r, "/traffic/http-transport/detail", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("HTTP 详情按中间件命名空间命中本租户数据", func() {
			w := doTrafficNamespaceRequest(r, "/traffic/http-transport/detail", map[string]any{"id": idA.String()}, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data map[string]any `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data["namespace"], ShouldEqual, "tenant-a")
		})

		Convey("网络堆栈列表同样按中间件命名空间隔离", func() {
			traceID := serializer.NewHexUUIDv4()
			stackA := serializer.NewHexUUIDv4()
			stackB := serializer.NewHexUUIDv4()
			insertNetworkStackRow(rawDB, stackA, "tenant-a", traceID, now)
			insertNetworkStackRow(rawDB, stackB, "tenant-b", traceID, now)

			body := trafficListBody(from, to)
			body["filterBy"].(map[string]any)["traceID"] = map[string]any{"action": "eq", "value": traceID.String()}
			w := doTrafficNamespaceRequest(r, "/traffic/http-transport/stack/list", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")

			// 请求体伪造 namespace 不改变网络堆栈列表范围
			body["filterBy"].(map[string]any)["namespace"] = map[string]any{"action": "eq", "value": "tenant-b"}
			w = doTrafficNamespaceRequest(r, "/traffic/http-transport/stack/list", body, "tenant-a")
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items = decodeTrafficListResponse(t, w)
			So(total, ShouldEqual, 1)
			So(items[0]["namespace"], ShouldEqual, "tenant-a")
		})
	})
}

// TestTrafficListSearchInRejectsNamespaceFilter 静态断言：流量列表搜索类型不再暴露 namespace 过滤项。
func TestTrafficListSearchInRejectsNamespaceFilter(t *testing.T) {
	Convey("流量列表搜索类型不包含 namespace 过滤项", t, func() {
		var ipv4 views.Ipv4TcpListGetSearchIn
		_, ok := ipv4.GetFilterBy()["namespace"]
		So(ok, ShouldBeFalse)

		var ipv6 views.Ipv6TcpListGetSearchIn
		_, ok = ipv6.GetFilterBy()["namespace"]
		So(ok, ShouldBeFalse)

		var httpTransport views.HttpTransportListGetSearchIn
		_, ok = httpTransport.GetFilterBy()["namespace"]
		So(ok, ShouldBeFalse)

		var stack views.NetworkStackListGetSearchIn
		_, ok = stack.GetFilterBy()["namespace"]
		So(ok, ShouldBeFalse)
	})
}
