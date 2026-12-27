package recognizer

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newStoredHttp2Transport 构造一条可落库的明文 HTTP/2 流记录：
// 除建树与匹配所需的伪头字段外，还填充连接、时序与流级字段，使其满足表结构约束；
// 标识列带非空 CHECK，未识别的流量统一写入匿名标识。
func newStoredHttp2Transport(at time.Time, path string) *network.Http2Transport {
	clientIP, _ := serializer.NewIPAddr("192.168.1.100")
	serverIP, _ := serializer.NewIPAddr("10.0.0.8")
	return &network.Http2Transport{
		RowMeta:       network.RowMeta{ID: serializer.NewHexUUIDv4()},
		BaseMeta:      network.BaseMeta{Tenant: "default", Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		IdentityMeta:  network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
		Http2Connection: network.Http2Connection{
			ClientIP:    *clientIP,
			ClientPort:  51234,
			ServerIP:    *serverIP,
			ServerPort:  443,
			TCPStreamID: "0123456789abcdef",
		},
		Http2Stream: network.Http2Stream{StreamID: 1, ReqEndStream: true, RspEndStream: true},
		Http2Request: network.Http2Request{
			Method:    "GET",
			Scheme:    "https",
			Authority: "api.example.com",
			Path:      path,
			URL:       "https://api.example.com" + path,
			Queries:   datatypes.JSON("{}"),
		},
		Http2Response: network.Http2Response{RspStatusCode: 200},
		Http2Timing:   network.NewHttp2Timing(at, at, at, at, true),
	}
}

// buildRecognizerTree 用给定的树输入批量建树并归并一次，返回建好的树。
func buildRecognizerTree(t *testing.T, cfg *Config, at time.Time, transports ...*apithttp.Transport) *apithttp.Tree {
	t.Helper()
	tree := apithttp.NewTree(at)
	tree.SetBatch(at)
	c := make(chan *apithttp.Transport, len(transports))
	for _, tran := range transports {
		c <- tran
	}
	close(c)
	if err := tree.AppendTransports(c, cfg.Similarity()); err != nil {
		t.Fatalf("append transports failed: %v", err)
	}
	if err := tree.Merge(cfg.Similarity()); err != nil {
		t.Fatalf("merge tree failed: %v", err)
	}
	return tree
}

// mustTreeTransport 把引擎输入转换为树输入，失败直接终止用例。
func mustTreeTransport(t *testing.T, input Input) *apithttp.Transport {
	t.Helper()
	tran, err := ToTransport(input)
	if err != nil {
		t.Fatalf("to transport failed: %v", err)
	}
	return tran
}

// TestHTTP2Input 验证 h2 落库模型到引擎输入的适配：
// :authority → Host、:scheme 缺失按端口回退、查询参数按模型存储形态解析、协议固定为 http2。
func TestHTTP2Input(t *testing.T) {
	Convey("Test recognizer HTTP2Input", t, func() {
		now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

		Convey("应还原协议、主机、路径、查询参数与状态码", func() {
			row := newStoredHttp2Transport(now, "/users/42")
			row.Queries = datatypes.JSON(`{"page":["2"]}`)
			row.RspStatusCode = 201
			input := HTTP2Input(row)
			So(input.Tenant, ShouldEqual, "default")
			So(input.Protocol, ShouldEqual, models.ProtocolHTTP2)
			So(string(input.Method), ShouldEqual, "GET")
			So(input.Scheme, ShouldEqual, "https")
			So(input.Host, ShouldEqual, "api.example.com")
			So(input.Path, ShouldEqual, "/users/42")
			So(input.Queries.Get("page"), ShouldEqual, "2")
			So(input.StatusCode, ShouldEqual, uint64(201))
			So(input.ReqTime.Equal(now), ShouldBeTrue)
		})

		Convey("缺少 :scheme 时按端口回退推断", func() {
			row := newStoredHttp2Transport(now, "/")
			row.Scheme = ""
			row.ServerPort = 443
			So(HTTP2Input(row).Scheme, ShouldEqual, "https")

			row.ServerPort = 8080
			So(HTTP2Input(row).Scheme, ShouldEqual, "http")
		})

		Convey("nil 模型返回零值输入", func() {
			So(HTTP2Input(nil), ShouldResemble, Input{})
		})
	})
}

// TestMatchProtocolIsolation 验证协议不匹配即视为未识别：
// h1 学习得到的树不能匹配 h2 输入，反之亦然；同协议输入可正常命中。
func TestMatchProtocolIsolation(t *testing.T) {
	Convey("Test recognizer 协议隔离匹配", t, func() {
		cfg := runtimeTestConfig(t)
		engine := New(cfg)
		now := time.Now().UTC()

		h1Transport := newStoredTransport(now, "/users/42")
		h2Transport := newStoredHttp2Transport(now, "/users/42")

		Convey("仅 h1 学习时 h2 输入未识别", func() {
			tree := buildRecognizerTree(t, cfg, now, mustTreeTransport(t, HTTP1Input(h1Transport)))
			engine.Replace(&Snapshot{Tree: tree, Batch: tree.Batch()})

			h2Result, err := engine.Match(HTTP2Input(h2Transport))
			So(err, ShouldBeNil)
			So(h2Result.Api, ShouldBeEmpty)
			So(h2Result.Batch, ShouldEqual, tree.Batch())

			h1Result, err := engine.Match(HTTP1Input(h1Transport))
			So(err, ShouldBeNil)
			So(h1Result.Api, ShouldContainSubstring, "/users/42")
		})

		Convey("仅 h2 学习时 h2 输入命中且 h1 输入未识别", func() {
			tree := buildRecognizerTree(t, cfg, now, mustTreeTransport(t, HTTP2Input(h2Transport)))
			engine.Replace(&Snapshot{Tree: tree, Batch: tree.Batch()})

			result, err := engine.Match(HTTP2Input(h2Transport))
			So(err, ShouldBeNil)
			So(result.Api, ShouldContainSubstring, "/users/42")
			So(result.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP2))
			So(result.Confidence, ShouldBeGreaterThan, 0)
			So(result.Batch, ShouldEqual, tree.Batch())

			h1Result, err := engine.Match(HTTP1Input(h1Transport))
			So(err, ShouldBeNil)
			So(h1Result.Api, ShouldBeEmpty)
		})
	})
}

// TestHeadSnapshotProtocolMetas 验证同一 API 在两种协议下产出两条元信息：
// 协议分别为 http1 / http2，命中次数与状态码互不混合，api 串不含协议字样。
func TestHeadSnapshotProtocolMetas(t *testing.T) {
	Convey("head 快照按协议拆分元信息", t, func() {
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)

		h1Transport := newStoredTransport(now, "/users/42")
		h1Transport.RspStatusCode = 200
		h2Transport := newStoredHttp2Transport(now, "/users/42")
		h2Transport.RspStatusCode = 201

		tree := buildRecognizerTree(t, cfg, now,
			mustTreeTransport(t, HTTP1Input(h1Transport)),
			mustTreeTransport(t, HTTP1Input(h1Transport)),
			mustTreeTransport(t, HTTP2Input(h2Transport)),
		)

		_, metas, err := tree.DumpHead(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)
		So(metas, ShouldEqual, uint32(2))

		loaded, batch, err := apithttp.LoadToTree(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)
		So(loaded, ShouldNotBeNil)
		So(batch, ShouldEqual, tree.Batch())

		var rows []api.HttpApiMetaHead
		So(core.WithContext(ctx).
			Table((&api.HttpApiMetaHead{}).TableName()).
			Order("protocol").
			Find(&rows).Error, ShouldBeNil)
		So(rows, ShouldHaveLength, 2)

		byProtocol := make(map[string]api.HttpApiMetaHead, len(rows))
		for _, row := range rows {
			byProtocol[string(row.Protocol)] = row
			// api 串恒为「主机 + 路径模板」，不出现协议字样
			So(row.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP1))
			So(row.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP2))
			So(row.Api, ShouldContainSubstring, "api.example.com")
		}

		h1Meta, h1OK := byProtocol[string(models.ProtocolHTTP1)]
		h2Meta, h2OK := byProtocol[string(models.ProtocolHTTP2)]
		So(h1OK, ShouldBeTrue)
		So(h2OK, ShouldBeTrue)
		So(h1Meta.Api, ShouldEqual, h2Meta.Api)
		So(h1Meta.ID, ShouldNotEqual, h2Meta.ID)
		// 命中次数与状态码按协议各自累计，互不混合
		So(h1Meta.Hits, ShouldEqual, 2)
		So(h2Meta.Hits, ShouldEqual, 1)
		So(h1Meta.StatusCodes, ShouldResemble, []int64{200})
		So(h2Meta.StatusCodes, ShouldResemble, []int64{201})
	})
}

// TestLearnMergesProtocolSources 验证同一个学习窗口内依次消费 h1 与 h2 两个来源，
// 两种协议归纳进同一棵 API 树（各自独立的协议子树）。
func TestLearnMergesProtocolSources(t *testing.T) {
	Convey("学习窗口同时合并 h1 与 h2", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		raw := testdb.Raw(t)
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		logger, err := logging.NewDebugLogger()
		So(err, ShouldBeNil)
		ctx := context.Background()

		now := time.Now().UTC()
		target := apithttp.BatchOf(now)
		targetTime := apithttp.BatchTime(target)
		So(raw.Create(newStoredTransport(targetTime.Add(-10*time.Minute), "/users/123")).Error, ShouldBeNil)
		So(raw.Create(newStoredHttp2Transport(targetTime.Add(-5*time.Minute), "/orders/456")).Error, ShouldBeNil)

		engine := New(cfg)
		learner := NewLearner(core, raw, logger, cfg, engine, nil)
		So(learner.Learn(ctx, now), ShouldBeNil)

		// 两个来源的路径都进入同一棵树
		var keys []string
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Pluck("key", &keys).Error, ShouldBeNil)
		So(keys, ShouldContain, "users")
		So(keys, ShouldContain, "orders")

		// 协议层节点分别出现，且方法节点各自只挂在自己的协议节点下
		var protocolKeys []string
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("n_type = ?", models.NodeTypeProtocol).
			Order("key").
			Pluck("key", &protocolKeys).Error, ShouldBeNil)
		So(protocolKeys, ShouldResemble, []string{string(models.ProtocolHTTP1), string(models.ProtocolHTTP2)})

		var metas []api.HttpApiMetaHead
		So(core.WithContext(ctx).
			Table((&api.HttpApiMetaHead{}).TableName()).
			Order("protocol").
			Find(&metas).Error, ShouldBeNil)
		So(metas, ShouldHaveLength, 2)
		So(metas[0].Protocol, ShouldEqual, models.ProtocolHTTP1)
		So(metas[0].Api, ShouldContainSubstring, "/users/123")
		So(metas[0].Batch, ShouldEqual, target)
		So(metas[1].Protocol, ShouldEqual, models.ProtocolHTTP2)
		So(metas[1].Api, ShouldContainSubstring, "/orders/456")
		So(metas[1].Batch, ShouldEqual, target)
	})
}
