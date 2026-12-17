package http

import (
	"net/url"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
)

// newTenantTransport 构造一条指定租户的测试流量，路径与状态码可配。
func newTenantTransport(tenant, method, rawURL string, status uint64, at time.Time) *Transport {
	parsed, _ := url.Parse(rawURL)
	return &Transport{
		Tenant:     tenant,
		Method:     models.HTTPMethod(method),
		UrlParsed:  parsed,
		StatusCode: status,
		ReqTime:    at,
	}
}

// appendTenantTransports 把若干流量一次性追加进树，失败即终止用例。
func appendTenantTransports(t *testing.T, tree *Tree, transports ...*Transport) {
	t.Helper()
	cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
	cfg.AppendMergeInterval = 100
	cfg.ClearHitsThreshold = 1
	cfg.ClearTimeout = time.Hour
	c := make(chan *Transport, len(transports))
	for _, tran := range transports {
		c <- tran
	}
	close(c)
	if err := tree.AppendTransports(c, cfg); err != nil {
		t.Fatalf("append transports failed: %v", err)
	}
}

// TestAppendTransportTenantIsolation 验证根节点下按租户分区，
// 两个租户上报相同端点/路径/方法/状态码时各自生长独立子树，命中次数互不共享。
func TestAppendTransportTenantIsolation(t *testing.T) {
	Convey("测试追加流量时的租户隔离", t, func() {
		now := time.Now()
		const rawURL = "https://api.example.com/users/1"

		Convey("双租户相同路径应在根下产生两个租户节点", func() {
			tree := NewTree(now)
			appendTenantTransports(t,
				tree,
				newTenantTransport("tenant-a", "GET", rawURL, 200, now),
				newTenantTransport("tenant-b", "GET", rawURL, 200, now),
			)

			So(len(tree.root.Childs), ShouldEqual, 2)
			tenantA := tree.root.getChild(getMapKey(models.NodeTypeTenant, models.ValueTypeFix, "tenant-a"))
			tenantB := tree.root.getChild(getMapKey(models.NodeTypeTenant, models.ValueTypeFix, "tenant-b"))
			So(tenantA, ShouldNotBeNil)
			So(tenantB, ShouldNotBeNil)
			So(tenantA.NType, ShouldEqual, models.NodeTypeTenant)
			So(tenantA.Depth, ShouldEqual, 1)

			endpointKey := getMapKey(models.NodeTypeEndpoint, models.ValueTypeFix, "https://api.example.com:443")
			endpointA := tenantA.getChild(endpointKey)
			endpointB := tenantB.getChild(endpointKey)
			So(endpointA, ShouldNotBeNil)
			So(endpointB, ShouldNotBeNil)
			// 同一端点在不同租户下是不同节点，不共用也不归并
			So(endpointA, ShouldNotEqual, endpointB)
			So(endpointA.Depth, ShouldEqual, 2)
			So(endpointA.Parent, ShouldEqual, tenantA)
			So(endpointB.Parent, ShouldEqual, tenantB)
		})

		Convey("不同租户的命中次数应相互独立", func() {
			tree := NewTree(now)
			appendTenantTransports(t,
				tree,
				newTenantTransport("tenant-a", "GET", rawURL, 200, now),
				newTenantTransport("tenant-a", "GET", rawURL, 200, now),
				newTenantTransport("tenant-b", "GET", rawURL, 200, now),
			)

			tenantA := tree.root.getChild(getMapKey(models.NodeTypeTenant, models.ValueTypeFix, "tenant-a"))
			tenantB := tree.root.getChild(getMapKey(models.NodeTypeTenant, models.ValueTypeFix, "tenant-b"))
			So(tenantA, ShouldNotBeNil)
			So(tenantB, ShouldNotBeNil)
			So(tenantA.Hits, ShouldEqual, 2)
			So(tenantB.Hits, ShouldEqual, 1)

			endpointKey := getMapKey(models.NodeTypeEndpoint, models.ValueTypeFix, "https://api.example.com:443")
			So(tenantA.getChild(endpointKey).Hits, ShouldEqual, 2)
			So(tenantB.getChild(endpointKey).Hits, ShouldEqual, 1)
		})
	})
}

// TestMatchTransportTenantIsolation 验证匹配只在流量所属租户的子树内进行，不跨租户回退。
func TestMatchTransportTenantIsolation(t *testing.T) {
	Convey("测试匹配流量时的租户隔离", t, func() {
		now := time.Now()
		cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
		const rawURL = "https://api.example.com/users/1"

		Convey("仅学习租户 A 时租户 B 应返回未识别", func() {
			tree := NewTree(now)
			appendTenantTransports(t, tree, newTenantTransport("tenant-a", "GET", rawURL, 200, now))

			meta, similarity, same, err := tree.MatchTransport(
				newTenantTransport("tenant-b", "GET", rawURL, 200, now),
				cfg,
			)
			So(err, ShouldBeNil)
			So(meta, ShouldBeNil)
			So(similarity, ShouldBeNil)
			So(same, ShouldBeFalse)

			// 同租户仍能正常命中，确认失败来自租户层而非其它层级
			meta, similarity, same, err = tree.MatchTransport(
				newTenantTransport("tenant-a", "GET", rawURL, 200, now),
				cfg,
			)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(meta.Tenant, ShouldEqual, "tenant-a")
			So(similarity, ShouldNotBeNil)
			So(same, ShouldBeTrue)
		})
	})
}

// TestGenerateApiMetaTenant 验证生成的 API 元信息携带租户，且路径模板不含租户段。
func TestGenerateApiMetaTenant(t *testing.T) {
	Convey("测试 API 元信息的租户字段", t, func() {
		now := time.Now()
		tree := NewTree(now)
		appendTenantTransports(t,
			tree,
			newTenantTransport("tenant-a", "GET", "https://api.example.com/users/1", 200, now),
		)

		apiChan := make(chan *api.HttpApiMeta, 10)
		So(tree.GenerateApiMeta(apiChan), ShouldBeNil)
		metas := drainApiMetas(apiChan)
		So(len(metas), ShouldEqual, 1)
		So(metas[0].Tenant, ShouldEqual, "tenant-a")
		// 路径模板以端点节点为起点，租户节点只写入 Tenant 字段、不进入模板
		So(metas[0].Api, ShouldStartWith, "https://api.example.com:443/")
		So(metas[0].Api, ShouldContainSubstring, "/users/")
		So(metas[0].Api, ShouldNotContainSubstring, "tenant-a")
	})
}
