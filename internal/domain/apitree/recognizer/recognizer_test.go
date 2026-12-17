package recognizer_test

import (
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/spf13/viper"
	"gorm.io/datatypes"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
)

// defaultConfig 返回带默认值的 API 识别运行时配置。
func defaultConfig(t *testing.T) *recognizer.Config {
	t.Helper()
	v := viper.New()
	v.Set(recognizer.Prefix, map[string]any{})
	cfg, err := recognizer.ExtractConfig(v, validator.New())
	if err != nil {
		t.Fatalf("extract apitree config failed: %v", err)
	}
	return cfg
}

// testTenant 是识别器用例统一使用的租户名，树的租户分区以它为键。
const testTenant = "tenant-a"

// newTransport 构造一条用于测试的持久化 HTTP 流量。
func newTransport(at time.Time) *network.HttpTransport {
	return &network.HttpTransport{
		BaseMeta:      network.BaseMeta{Tenant: testTenant},
		TimestampMeta: network.TimestampMeta{Timestamp: at},
		HttpURI: network.HttpURI{
			Scheme:  "https",
			Host:    "api.example.com",
			Path:    "/users/1",
			Queries: datatypes.JSON(`{"page":["1"]}`),
		},
		HttpRequestBody:    network.HttpRequestBody{Method: "GET"},
		HttpRequestHeaders: network.HttpRequestHeaders{ReqHdrUserAgent: "curl/8.0"},
		HttpResponseLine:   network.HttpResponseLine{RspStatusCode: 200},
	}
}

// TestToTransport 验证持久化流量经适配函数到引擎输入的转换。
func TestToTransport(t *testing.T) {
	Convey("Test recognizer ToTransport", t, func() {
		now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

		Convey("应还原 URL、查询参数、状态码、请求头与协议", func() {
			tran, err := recognizer.ToTransport(recognizer.HTTP1Input(newTransport(now)))
			So(err, ShouldBeNil)
			So(tran.Tenant, ShouldEqual, testTenant)
			So(tran.Protocol, ShouldEqual, models.ProtocolHTTP1)
			So(string(tran.Method), ShouldEqual, "GET")
			So(tran.UrlParsed.Scheme, ShouldEqual, "https")
			So(tran.UrlParsed.Host, ShouldEqual, "api.example.com")
			So(tran.UrlParsed.Path, ShouldEqual, "/users/1")
			So(tran.UrlParsed.Query().Get("page"), ShouldEqual, "1")
			So(tran.StatusCode, ShouldEqual, uint64(200))
			So(tran.ReqHeaderNames, ShouldResemble, []string{"UserAgent"})
			So(tran.ReqTime.Equal(now), ShouldBeTrue)
		})

		Convey("缺少 Host 时应返回错误", func() {
			row := newTransport(now)
			row.Host = ""
			_, err := recognizer.ToTransport(recognizer.HTTP1Input(row))
			So(err, ShouldNotBeNil)
		})

		Convey("缺少 Scheme 时应按端口回退推断", func() {
			row := newTransport(now)
			row.Scheme = ""
			row.ServerPort = 443
			tran, err := recognizer.ToTransport(recognizer.HTTP1Input(row))
			So(err, ShouldBeNil)
			So(tran.UrlParsed.Scheme, ShouldEqual, "https")
		})

		Convey("宽表中非空的头列应全部还原为头名", func() {
			row := newTransport(now)
			row.ReqHdrAccept = "application/json"
			row.RspHdrContentType = "application/json"
			row.RspHdrContentEncoding = "gzip"
			tran, err := recognizer.ToTransport(recognizer.HTTP1Input(row))
			So(err, ShouldBeNil)
			So(tran.ReqHeaderNames, ShouldContain, "UserAgent")
			So(tran.ReqHeaderNames, ShouldContain, "Accept")
			So(tran.RspHeaderNames, ShouldContain, "ContentType")
			So(tran.RspHeaderNames, ShouldContain, "ContentEncoding")
		})
	})
}

// loadLearnedSnapshot 用 newTransport 的流量建一棵单租户树并替换识别器快照。
func loadLearnedSnapshot(t *testing.T, engine *recognizer.Recognizer, cfg *recognizer.Config, at time.Time) *apithttp.Tree {
	t.Helper()
	tree := apithttp.NewTree(at)
	learned, err := recognizer.ToTransport(recognizer.HTTP1Input(newTransport(at)))
	if err != nil {
		t.Fatalf("to transport failed: %v", err)
	}
	transports := make(chan *apithttp.Transport, 1)
	transports <- learned
	close(transports)
	if err := tree.AppendTransports(transports, cfg.Similarity()); err != nil {
		t.Fatalf("append transports failed: %v", err)
	}
	if err := tree.Merge(cfg.Similarity()); err != nil {
		t.Fatalf("merge tree failed: %v", err)
	}
	engine.Replace(&recognizer.Snapshot{Tree: tree, Batch: tree.Batch()})
	return tree
}

// TestRecognizerMatch 验证快照未加载、命中与未命中的识别结果。
func TestRecognizerMatch(t *testing.T) {
	Convey("Test recognizer Match", t, func() {
		cfg := defaultConfig(t)
		engine := recognizer.New(cfg)
		now := time.Now()

		Convey("未加载快照时应返回空结果", func() {
			result, err := engine.Match(recognizer.HTTP1Input(newTransport(now)))
			So(err, ShouldBeNil)
			So(result.Api, ShouldBeEmpty)
			So(result.Batch, ShouldEqual, 0)
		})

		Convey("加载快照后应命中已学习的 API", func() {
			tree := loadLearnedSnapshot(t, engine, cfg, now)

			result, err := engine.Match(recognizer.HTTP1Input(newTransport(now)))
			So(err, ShouldBeNil)
			So(result.Api, ShouldContainSubstring, "/users/1")
			So(result.Confidence, ShouldBeGreaterThan, 0)
			So(result.Batch, ShouldEqual, tree.Batch())
		})

		Convey("跨租户流量应返回未识别但保留快照批次", func() {
			tree := loadLearnedSnapshot(t, engine, cfg, now)

			row := newTransport(now)
			row.Tenant = "tenant-b"
			result, err := engine.Match(recognizer.HTTP1Input(row))
			So(err, ShouldBeNil)
			So(result.Api, ShouldBeEmpty)
			So(result.Confidence, ShouldEqual, 0)
			So(result.Batch, ShouldEqual, tree.Batch())
		})

		Convey("端点未学习时应返回未识别但保留快照批次", func() {
			tree := apithttp.NewTree(now)
			engine.Replace(&recognizer.Snapshot{Tree: tree, Batch: tree.Batch()})

			row := newTransport(now)
			row.Host = "unknown.example.com"
			result, err := engine.Match(recognizer.HTTP1Input(row))
			So(err, ShouldBeNil)
			So(result.Api, ShouldBeEmpty)
			So(result.Batch, ShouldEqual, tree.Batch())
		})

		Convey("缺少响应状态码时应视为未识别", func() {
			tree := apithttp.NewTree(now)
			engine.Replace(&recognizer.Snapshot{Tree: tree, Batch: tree.Batch()})

			row := newTransport(now)
			row.RspStatusCode = 0
			result, err := engine.Match(recognizer.HTTP1Input(row))
			So(err, ShouldBeNil)
			So(result.Api, ShouldBeEmpty)
			So(result.Batch, ShouldEqual, tree.Batch())
		})
	})
}

// TestConfigDefaults 验证配置默认值与描述输出。
func TestConfigDefaults(t *testing.T) {
	Convey("Test apitree recognizer config", t, func() {
		cfg := defaultConfig(t)
		So(cfg.ConfidenceThreshold, ShouldEqual, 0.8)
		So(cfg.BatchSize, ShouldEqual, 10000)
		So(cfg.RefreshInterval, ShouldEqual, 5*time.Minute)

		found := false
		for _, desc := range recognizer.DescribeConfig() {
			if desc.Path == recognizer.Prefix+".confidenceThreshold" {
				found = true
				break
			}
		}
		So(found, ShouldBeTrue)
	})
}
