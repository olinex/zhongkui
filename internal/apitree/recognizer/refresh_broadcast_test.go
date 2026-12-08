package recognizer

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/spf13/viper"
	"gorm.io/datatypes"

	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
)

// runtimeTestConfig 构造带默认值的配置，并按用例需要覆写快照同步相关参数。
func runtimeTestConfig(t *testing.T) *Config {
	t.Helper()
	v := viper.New()
	v.Set(Prefix, map[string]any{})
	cfg, err := ExtractConfig(v, validator.New())
	if err != nil {
		t.Fatalf("extract apitree config failed: %v", err)
	}
	return cfg
}

// dumpTestTree 构造一棵含单条 API 的树并原子写入 head 快照，返回写入的批次号。
// 用真实的 DumpHead 落库，使快照刷新走与生产一致的 head 加载路径。
func dumpTestTree(t *testing.T, db *database.DB, cfg *Config, at time.Time, path string) uint32 {
	t.Helper()
	parsed, err := url.Parse("https://api.example.com" + path)
	if err != nil {
		t.Fatalf("parse url failed: %v", err)
	}
	tree := apithttp.NewTree(at)
	tree.SetBatch(at)
	transports := make(chan *apithttp.Transport, 1)
	transports <- &apithttp.Transport{
		Tenant: testTenant,
		Method: "GET",
		// 头名须与 recognizer.ToTransport 的派生规则一致（Go 字段名去掉 ReqHdr 前缀），
		// 否则合成树与匹配侧的头名位图不同，识别会随机失败。
		ReqHeaderNames: []string{"UserAgent"},
		UrlParsed:      parsed,
		StatusCode:     200,
		ReqTime:        at,
	}
	close(transports)
	if err := tree.AppendTransports(transports, cfg.Similarity()); err != nil {
		t.Fatalf("append transports failed: %v", err)
	}
	if err := tree.Merge(cfg.Similarity()); err != nil {
		t.Fatalf("merge tree failed: %v", err)
	}
	ctx := context.Background()
	if _, _, err := tree.DumpHead(ctx, db, 100); err != nil {
		t.Fatalf("dump head snapshot failed: %v", err)
	}
	return tree.Batch()
}

// newMatchedTransport 构造一条应命中 dumpTestTree 写入的流量的 HTTP 记录。
func newMatchedTransport(path string) *network.HttpTransport {
	return &network.HttpTransport{
		BaseMeta:           network.BaseMeta{Tenant: testTenant},
		TimestampMeta:      network.TimestampMeta{Timestamp: time.Now().UTC()},
		HttpURI:            network.HttpURI{Scheme: "https", Host: "api.example.com", Path: path, Queries: datatypes.JSON("{}")},
		HttpRequestBody:    network.HttpRequestBody{Method: "GET"},
		HttpRequestHeaders: network.HttpRequestHeaders{ReqHdrUserAgent: "curl/8.0"},
		HttpResponseLine:   network.HttpResponseLine{RspStatusCode: 200},
	}
}

// waitUntil 轮询等待条件成立，超时即判定失败。
func waitUntil(t *testing.T, timeout time.Duration, condition func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return condition()
}

// TestSnapshotRefresherBroadcastRefresh 运行期验证「学习完成广播 → worker 收到事件 →
// 抢锁加载新批次 → 原子替换快照 → 新流量按新树识别」的完整链路。
// 兜底轮询间隔刻意调大，保证新批次的加载只能由广播事件驱动。
func TestSnapshotRefresherBroadcastRefresh(t *testing.T) {
	Convey("广播后 worker 刷新快照", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		core := testdb.Core(t)

		cfg := runtimeTestConfig(t)
		cfg.RefreshInterval = time.Hour // 仅保留启动时的一次对齐，后续只能由广播触发
		cfg.LockJitter = 0
		cfg.LockTTL = 5 * time.Second
		cfg.BarrierTimeout = 5 * time.Second

		logger, err := logging.NewDebugLogger()
		So(err, ShouldBeNil)
		engine := New(cfg)
		refresher := NewSnapshotRefresher(core, logger, cfg, engine, client)

		// 初始批次：在启动前落库，启动时由兜底轮询的首轮对齐加载，作为广播前的基线
		firstAt := apithttp.BatchTime(apithttp.BatchOf(time.Now().UTC().Add(-2 * time.Hour)))
		firstBatch := dumpTestTree(t, core, cfg, firstAt, "/users/123")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan error, 1)
		go func() { started <- refresher.Start(ctx) }()

		So(waitUntil(t, 10*time.Second, func() bool {
			current := engine.Current()
			return current != nil && current.Batch == firstBatch
		}), ShouldBeTrue)
		result, err := engine.Match(HTTP1Input(newMatchedTransport("/users/123")))
		So(err, ShouldBeNil)
		So(result.Api, ShouldContainSubstring, "/users/123")
		So(result.Batch, ShouldEqual, firstBatch)

		// 新批次：写入后广播，worker 应经 watch 事件刷新并识别新 API
		secondAt := apithttp.BatchTime(apithttp.BatchOf(time.Now().UTC().Add(-time.Hour)))
		secondBatch := dumpTestTree(t, core, cfg, secondAt, "/orders/456")
		So(secondBatch, ShouldNotEqual, firstBatch)
		So(broadcastSnapshot(ctx, client, secondBatch), ShouldBeNil)
		So(waitUntil(t, 10*time.Second, func() bool {
			current := engine.Current()
			return current != nil && current.Batch == secondBatch
		}), ShouldBeTrue)

		orders, err := engine.Match(HTTP1Input(newMatchedTransport("/orders/456")))
		So(err, ShouldBeNil)
		So(orders.Api, ShouldContainSubstring, "/orders/456")
		So(orders.Batch, ShouldEqual, secondBatch)

		// 取消后服务应干净退出
		cancel()
		select {
		case err := <-started:
			So(err, ShouldBeNil)
		case <-time.After(10 * time.Second):
			t.Error("snapshot refresher did not stop after context canceled")
		}
	})
}
