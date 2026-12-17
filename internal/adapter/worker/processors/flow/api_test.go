// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"
	"net/url"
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
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// setupApiStage 构造已加载快照的 API 回填阶段：
// 快照树由同一路径的 h1 与 h2 流量各学习一次，两种协议各自成为独立 API。
func setupApiStage(t *testing.T) *apiStage {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatal(err)
	}
	v := viper.New()
	v.Set(recognizer.Prefix, map[string]any{})
	cfg, err := recognizer.ExtractConfig(v, validator.New())
	if err != nil {
		t.Fatalf("extract apitree config failed: %v", err)
	}

	now := time.Now().UTC()
	tree := apithttp.NewTree(now)
	tree.SetBatch(now)
	transports := make(chan *apithttp.Transport, 2)
	transports <- &apithttp.Transport{
		Tenant:     "default",
		Protocol:   models.ProtocolHTTP1,
		Method:     "GET",
		UrlParsed:  mustParseURL(t, "https://api.example.com/users/42"),
		StatusCode: 200,
		ReqTime:    now,
	}
	transports <- &apithttp.Transport{
		Tenant:     "default",
		Protocol:   models.ProtocolHTTP2,
		Method:     "GET",
		UrlParsed:  mustParseURL(t, "https://api.example.com/users/42"),
		StatusCode: 200,
		ReqTime:    now,
	}
	close(transports)
	if err := tree.AppendTransports(transports, cfg.Similarity()); err != nil {
		t.Fatalf("append transports failed: %v", err)
	}
	if err := tree.Merge(cfg.Similarity()); err != nil {
		t.Fatalf("merge tree failed: %v", err)
	}

	engine := recognizer.New(cfg)
	engine.Replace(&recognizer.Snapshot{Tree: tree, Batch: tree.Batch()})
	return &apiStage{recognizer: engine, logger: logger}
}

// mustParseURL 解析测试用 URL，失败直接终止用例。
func mustParseURL(t *testing.T, rawURL string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url failed: %v", err)
	}
	return parsed
}

// runApiStage 把 items 逐项送入 apiStage 并收集全部输出。
func runApiStage(ctx context.Context, s *apiStage, items ...any) ([]any, error) {
	in := make(chan any, len(items))
	out := make(chan any, len(items))
	for _, item := range items {
		in <- item
	}
	close(in)
	if err := s.Process(ctx, in, out); err != nil {
		return nil, err
	}
	got := make([]any, 0, len(items))
	for item := range out {
		got = append(got, item)
	}
	return got, nil
}

// newApiStageHttp1Transport 构造一条用于回填的 h1 流量。
func newApiStageHttp1Transport(method, host, path string) *network.HttpTransport {
	transport := &network.HttpTransport{}
	transport.Tenant = "default"
	transport.Method = models.HTTPMethod(method)
	transport.Scheme = "https"
	transport.Host = host
	transport.Path = path
	transport.RspStatusCode = 200
	transport.Timestamp = time.Now().UTC()
	return transport
}

// newApiStageHttp2Transport 构造一条用于回填的 h2 流。
func newApiStageHttp2Transport(method, authority, path string) *network.Http2Transport {
	transport := &network.Http2Transport{}
	transport.Tenant = "default"
	transport.Method = models.HTTPMethod(method)
	transport.Scheme = "https"
	transport.Authority = authority
	transport.Path = path
	transport.Queries = datatypes.JSON("{}")
	transport.RspStatusCode = 200
	transport.Timestamp = time.Now().UTC()
	return transport
}

// TestApiStageRecognize 覆盖 API 回填阶段的两条协议路径：
// h1 与 h2 各自回填 api_id / api / api_confidence / api_batch，且按协议命中各自的 API；
// 未学习的路径只回填批次；其余产物原样透传。
func TestApiStageRecognize(t *testing.T) {
	Convey("Test ApiStage Recognize", t, func() {
		stage := setupApiStage(t)

		Convey("h1 流量回填 API 归属", func() {
			transport := newApiStageHttp1Transport("GET", "api.example.com", "/users/42")
			got, err := runApiStage(context.Background(), stage, transport)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(transport.Api, ShouldContainSubstring, "/users/42")
			So(transport.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP1))
			So(transport.ApiID.String(), ShouldNotBeEmpty)
			So(transport.ApiConfidence, ShouldBeGreaterThan, 0)
			So(transport.ApiBatch, ShouldBeGreaterThan, uint32(0))
		})

		Convey("h2 流量回填 API 归属且与 h1 属于不同 API", func() {
			h1 := newApiStageHttp1Transport("GET", "api.example.com", "/users/42")
			h2 := newApiStageHttp2Transport("GET", "api.example.com", "/users/42")
			got, err := runApiStage(context.Background(), stage, h1, h2)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 2)
			So(h2.Api, ShouldContainSubstring, "/users/42")
			So(h2.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP2))
			So(h2.ApiConfidence, ShouldBeGreaterThan, 0)
			So(h2.ApiBatch, ShouldEqual, h1.ApiBatch)
			// 协议是 API 身份的一部分：同一路径模板在两种协议下是两条独立元信息
			So(h2.ApiID, ShouldNotEqual, h1.ApiID)
		})

		Convey("未学习的路径只回填批次，不报错", func() {
			transport := newApiStageHttp2Transport("POST", "unknown.example.com", "/missing")
			_, err := runApiStage(context.Background(), stage, transport)
			So(err, ShouldBeNil)
			So(transport.Api, ShouldBeEmpty)
			So(transport.ApiConfidence, ShouldEqual, 0)
			So(transport.ApiBatch, ShouldBeGreaterThan, uint32(0))
		})

		Convey("其余产物原样透传", func() {
			stack := &network.NetworkStack{}
			got, err := runApiStage(context.Background(), stage, stack)
			So(err, ShouldBeNil)
			So(got, ShouldHaveLength, 1)
			So(got[0], ShouldEqual, stack)
		})
	})
}

// TestApiStageWithoutRecognizer 验证识别器缺失时阶段只透传、不写任何 API 字段。
func TestApiStageWithoutRecognizer(t *testing.T) {
	Convey("Test ApiStage Without Recognizer", t, func() {
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		stage := &apiStage{logger: logger}

		transport := newApiStageHttp2Transport("GET", "api.example.com", "/users/42")
		_, err = runApiStage(context.Background(), stage, transport)
		So(err, ShouldBeNil)
		So(transport.Api, ShouldBeEmpty)
		So(transport.ApiBatch, ShouldEqual, uint32(0))
	})
}
