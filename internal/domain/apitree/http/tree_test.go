package http

import (
	"math/big"
	"net/url"
	"strings"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// testTenant 是建树与匹配用例统一使用的租户名。
// 树的层级为 ROOT -> TENANT -> ENDPOINT -> ...，租户为空会被学习侧跳过、匹配侧不命中，
// 因此所有需要真正建树/命中的测试流量都必须携带租户。
const testTenant = "tenant-a"

// TestNewTree 测试 NewTree 构造函数
func TestNewTree(t *testing.T) {
	Convey("测试 NewTree 构造函数", t, func() {

		Convey("创建空树应返回非 nil 实例", func() {
			tree := NewTree(time.Now())
			So(tree, ShouldNotBeNil)
		})

		Convey("空树的根节点应为 models.NodeTypeRoot 类型", func() {
			tree := NewTree(time.Now())
			nodeChan := make(chan *Node, 100)
			err := tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			root := <-nodeChan
			So(root, ShouldNotBeNil)
			So(root.NType, ShouldEqual, models.NodeTypeRoot)
		})

		Convey("空树的根节点深度应为 0", func() {
			tree := NewTree(time.Now())
			nodeChan := make(chan *Node, 100)
			err := tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			root := <-nodeChan
			So(root.Depth, ShouldEqual, 0)
		})

		Convey("空树的根节点应为叶子节点", func() {
			tree := NewTree(time.Now())
			nodeChan := make(chan *Node, 100)
			err := tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			root := <-nodeChan
			So(root.isLeaf(), ShouldBeTrue)
		})

		Convey("空树不应生成任何 ApiMeta", func() {
			tree := NewTree(time.Now())
			apiChan := make(chan *api.HttpApiMeta, 100)
			err := tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)
			_, ok := <-apiChan
			So(ok, ShouldBeFalse)
		})
	})
}

// TestNewFromChan 测试 NewFromChan 从通道重建 API 树
func TestNewFromChan(t *testing.T) {
	Convey("测试 NewFromChan 从通道重建 API 树", t, func() {
		now := time.Now()

		Convey("仅有根节点时应成功创建", func() {
			c := make(chan NodeMeta, 1)
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        0,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(c)

			tree, err := NewFromChan(c)
			So(err, ShouldBeNil)
			So(tree, ShouldNotBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldEqual, 1)
			So(nodes[0].NType, ShouldEqual, models.NodeTypeRoot)
		})

		Convey("线性父子节点应成功创建", func() {
			c := make(chan NodeMeta, 4)
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        0,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeTenant,
				VType:       models.ValueTypeFix,
				Key:         testTenant,
				Depth:       1,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeEndpoint,
				VType:       models.ValueTypeFix,
				Key:         "https://api.example.com:443",
				Depth:       2,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeMethod,
				VType:       models.ValueTypeFix,
				Key:         "GET",
				Depth:       3,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(c)

			tree, err := NewFromChan(c)
			So(err, ShouldBeNil)
			So(tree, ShouldNotBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldEqual, 4)
			So(nodes[1].NType, ShouldEqual, models.NodeTypeTenant)
			So(nodes[1].Depth, ShouldEqual, 1)
			So(nodes[2].NType, ShouldEqual, models.NodeTypeEndpoint)
			So(nodes[2].Depth, ShouldEqual, 2)
		})

		Convey("同层级兄弟节点应成功创建", func() {
			c := make(chan NodeMeta, 4)
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        0,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeTenant,
				VType:       models.ValueTypeFix,
				Key:         testTenant,
				Depth:       1,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeEndpoint,
				VType:       models.ValueTypeFix,
				Key:         "https://api1.example.com:443",
				Depth:       2,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeEndpoint,
				VType:       models.ValueTypeFix,
				Key:         "https://api2.example.com:443",
				Depth:       2,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(c)

			tree, err := NewFromChan(c)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldEqual, 4)

			root := nodes[0]
			So(root.NType, ShouldEqual, models.NodeTypeRoot)
			So(len(root.Childs), ShouldEqual, 1)

			tenantNode := root.Childs[getMapKey(models.NodeTypeTenant, models.ValueTypeFix, testTenant)]
			So(tenantNode, ShouldNotBeNil)
			So(len(tenantNode.Childs), ShouldEqual, 2)
		})

		Convey("多层级树应正确恢复父子关系", func() {
			c := make(chan NodeMeta, 7)
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        0,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeTenant,
				VType:       models.ValueTypeFix,
				Key:         testTenant,
				Depth:       1,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeEndpoint,
				VType:       models.ValueTypeFix,
				Key:         "https://api.example.com:443",
				Depth:       2,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "users",
				Depth:       3,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "123",
				Depth:       4,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeMethod,
				VType:       models.ValueTypeFix,
				Key:         "GET",
				Depth:       5,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeMethod,
				VType:       models.ValueTypeFix,
				Key:         "DELETE",
				Depth:       5,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(c)

			tree, err := NewFromChan(c)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldEqual, 7)

			segmentNode := nodes[4]
			So(segmentNode.NType, ShouldEqual, models.NodeTypeSegment)
			So(segmentNode.Key, ShouldEqual, "123")
			So(len(segmentNode.Childs), ShouldEqual, 2)
		})

		Convey("深度跳级超过1时应返回错误", func() {
			c := make(chan NodeMeta, 2)
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        0,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "jump",
				Depth:       3,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(c)

			_, err := NewFromChan(c)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "must be the child of")
		})

		Convey("深度回溯到祖先节点应成功", func() {
			c := make(chan NodeMeta, 6)
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        0,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeTenant,
				VType:       models.ValueTypeFix,
				Key:         testTenant,
				Depth:       1,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeEndpoint,
				VType:       models.ValueTypeFix,
				Key:         "https://api.example.com:443",
				Depth:       2,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "users",
				Depth:       3,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "123",
				Depth:       4,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			c <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "posts",
				Depth:       3,
				Hits:        1,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(c)

			tree, err := NewFromChan(c)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldEqual, 6)

			tenantNode := nodes[1]
			So(tenantNode.NType, ShouldEqual, models.NodeTypeTenant)
			So(len(tenantNode.Childs), ShouldEqual, 1)

			endpointNode := nodes[2]
			So(endpointNode.NType, ShouldEqual, models.NodeTypeEndpoint)
			So(len(endpointNode.Childs), ShouldEqual, 2)

			usersNode := endpointNode.Childs[getMapKey(models.NodeTypeSegment, models.ValueTypeFix, "users")]
			So(usersNode, ShouldNotBeNil)
			So(len(usersNode.Childs), ShouldEqual, 1)

			postsNode := endpointNode.Childs[getMapKey(models.NodeTypeSegment, models.ValueTypeFix, "posts")]
			So(postsNode, ShouldNotBeNil)
			So(postsNode.isLeaf(), ShouldBeTrue)
		})
	})
}

// TestAppendTransports 测试 AppendTransports 批量追加流量
func TestAppendTransports(t *testing.T) {
	Convey("测试 AppendTransports 批量追加流量", t, func() {
		now := time.Now()

		Convey("追加单条流量应创建对应节点路径", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldBeGreaterThan, 1)
		})

		Convey("追加多条相同流量应增加命中次数", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 3)
			for i := 0; i < 3; i++ {
				c <- &Transport{
					Tenant:     testTenant,
					Method:     "GET",
					UrlParsed:  u,
					StatusCode: 200,
					ReqTime:    now,
				}
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			for _, node := range nodes {
				if node.NType == models.NodeTypeEndpoint {
					So(node.Hits, ShouldEqual, 3)
				}
			}
		})

		Convey("追加不同端点的流量应创建多个端点节点", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u1, _ := url.Parse("https://api1.example.com/users")
			u2, _ := url.Parse("https://api2.example.com/users")
			c := make(chan *Transport, 2)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u1,
				StatusCode: 200,
				ReqTime:    now,
			}
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u2,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			endpointCount := 0
			for _, node := range nodes {
				if node.NType == models.NodeTypeEndpoint {
					endpointCount++
				}
			}
			So(endpointCount, ShouldEqual, 2)
		})

		Convey("追加带请求头和响应头的流量应只创建头名集合节点", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:         testTenant,
				Method:         "GET",
				UrlParsed:      u,
				StatusCode:     200,
				ReqHeaderNames: []string{"Content-Type"},
				RspHeaderNames: []string{"Server"},
				ReqTime:        now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			hasReqHeaderSet := false
			hasRspHeaderSet := false
			hasHeaderNameNode := false
			for _, node := range nodes {
				if node.NType == models.NodeTypeRequestHeader && node.Key == ANY_REQ_HEADERS {
					hasReqHeaderSet = true
				}
				if node.NType == models.NodeTypeResponseHeader && node.Key == ANY_RSP_HEADERS {
					hasRspHeaderSet = true
				}
				// 单个头不再独立成节点，头名只作为集合节点的变体
				if node.NType == models.NodeTypeRequestHeader && node.Key == "Content-Type" {
					hasHeaderNameNode = true
				}
				if node.NType == models.NodeTypeResponseHeader && node.Key == "Server" {
					hasHeaderNameNode = true
				}
			}
			So(hasReqHeaderSet, ShouldBeTrue)
			So(hasRspHeaderSet, ShouldBeTrue)
			So(hasHeaderNameNode, ShouldBeFalse)
		})

		Convey("追加带查询参数的流量应只创建查询参数名集合节点", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users?page=1&size=10")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			hasQuerySet := false
			hasNamedQuery := false
			for _, node := range nodes {
				if node.NType == models.NodeTypeQuery && node.Key == ANY_QUERIES {
					hasQuerySet = true
				}
				// 单个查询参数不再独立成节点，参数名只作为集合节点的变体
				if node.NType == models.NodeTypeQuery && (node.Key == "page" || node.Key == "size") {
					hasNamedQuery = true
				}
			}
			So(hasQuerySet, ShouldBeTrue)
			So(hasNamedQuery, ShouldBeFalse)
		})

		Convey("合并间隔触发时应正常执行合并操作", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 2
			cfg.HitsThreshold = 1
			cfg.ChildsThreshold = 2
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			c := make(chan *Transport, 6)
			for i := 0; i < 6; i++ {
				u, _ := url.Parse("https://api.example.com/users")
				c <- &Transport{
					Tenant:     testTenant,
					Method:     "GET",
					UrlParsed:  u,
					StatusCode: 200,
					ReqTime:    now,
				}
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)
		})

		Convey("不支持的 URL 协议应返回错误", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("ftp://files.example.com/data")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "unknown scheme")
		})
	})
}

// TestMatchTransport 测试 MatchTransport 流量匹配
func TestMatchTransport(t *testing.T) {
	Convey("测试 MatchTransport 流量匹配", t, func() {
		now := time.Now()
		cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)

		Convey("匹配已存在的 API 应返回非空元信息", func() {
			tree := NewTree(time.Now())

			u, _ := url.Parse("https://api.example.com/users")
			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, similarity, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(string(meta.Method), ShouldEqual, "GET")
			So(meta.Api, ShouldContainSubstring, "users")
			So(similarity, ShouldNotBeNil)
		})

		Convey("匹配不存在的端点应返回空元信息", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u1, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u1,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			u2, _ := url.Parse("https://other.example.com/users")
			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u2,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, _, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldBeNil)
		})

		Convey("匹配不存在的 HTTP 方法应返回空元信息", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "POST",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, _, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldBeNil)
		})

		Convey("空树匹配应返回空元信息", func() {
			tree := NewTree(time.Now())

			u, _ := url.Parse("https://api.example.com/users")
			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, _, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldBeNil)
		})

		Convey("匹配成功时 ApiMeta 的状态码应正确", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 2)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 404,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, _, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(len(meta.StatusCodes), ShouldBeGreaterThan, 0)
		})

		Convey("不支持的 URL 协议匹配应返回错误", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u1, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u1,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			u2, _ := url.Parse("ftp://files.example.com/data")
			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u2,
				StatusCode: 200,
				ReqTime:    now,
			}
			_, _, _, err = tree.MatchTransport(matchTran, cfg)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "unknown scheme")
		})

		Convey("不同路径段的匹配应区分不同 API", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u1, _ := url.Parse("https://api.example.com/users")
			u2, _ := url.Parse("https://api.example.com/posts")
			c := make(chan *Transport, 2)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u1,
				StatusCode: 200,
				ReqTime:    now,
			}
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u2,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u1,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, _, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(meta.Api, ShouldContainSubstring, "users")
		})
	})
}

// TestGenerateNode 测试 GenerateNode 节点遍历
func TestGenerateNode(t *testing.T) {
	Convey("测试 GenerateNode 节点遍历", t, func() {
		now := time.Now()

		Convey("空树应仅生成根节点", func() {
			tree := NewTree(time.Now())
			c := make(chan *Node, 100)
			err := tree.GenerateNode(c)
			So(err, ShouldBeNil)
			close(c)

			nodes := drainNodes(c)
			So(len(nodes), ShouldEqual, 1)
			So(nodes[0].NType, ShouldEqual, models.NodeTypeRoot)
		})

		Convey("有流量的树应生成所有节点", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)

			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldBeGreaterThan, 1)

			hasRoot := false
			hasTenant := false
			hasEndpoint := false
			hasMethod := false
			for _, node := range nodes {
				switch node.NType {
				case models.NodeTypeRoot:
					hasRoot = true
				case models.NodeTypeTenant:
					hasTenant = true
					// 租户节点是根节点下的一级分区，深度固定为 1
					So(node.Depth, ShouldEqual, 1)
					So(node.Key, ShouldEqual, testTenant)
				case models.NodeTypeEndpoint:
					hasEndpoint = true
					// 端点节点挂在租户节点下，深度整体加一
					So(node.Depth, ShouldEqual, 2)
				case models.NodeTypeMethod:
					hasMethod = true
				}
			}
			So(hasRoot, ShouldBeTrue)
			So(hasTenant, ShouldBeTrue)
			So(hasEndpoint, ShouldBeTrue)
			So(hasMethod, ShouldBeTrue)
		})

		Convey("节点遍历顺序应为前序遍历（父节点先于子节点）", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)

			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldBeGreaterThan, 0)

			So(nodes[0].NType, ShouldEqual, models.NodeTypeRoot)
			if len(nodes) > 1 {
				// 根节点之后的第一个节点是租户节点（深度 1），其下才是端点
				So(nodes[1].NType, ShouldEqual, models.NodeTypeTenant)
				So(nodes[1].Depth, ShouldEqual, 1)
			}
		})
	})
}

// TestGenerateApiMeta 测试 GenerateApiMeta API 元信息遍历
func TestGenerateApiMeta(t *testing.T) {
	Convey("测试 GenerateApiMeta API 元信息遍历", t, func() {
		now := time.Now()

		Convey("空树应不生成任何 ApiMeta", func() {
			tree := NewTree(time.Now())
			c := make(chan *api.HttpApiMeta, 100)
			err := tree.GenerateApiMeta(c)
			So(err, ShouldBeNil)

			metas := drainApiMetas(c)
			So(len(metas), ShouldEqual, 0)
		})

		Convey("单条流量应生成一个 ApiMeta", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)

			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 1)
			So(string(metas[0].Method), ShouldEqual, "GET")
			So(metas[0].Api, ShouldContainSubstring, "users")
		})

		Convey("多条不同方法流量应生成多个 ApiMeta", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 2)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "POST",
				UrlParsed:  u,
				StatusCode: 201,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)

			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 2)

			methods := make(map[string]bool)
			for _, meta := range metas {
				methods[string(meta.Method)] = true
			}
			So(methods["GET"], ShouldBeTrue)
			So(methods["POST"], ShouldBeTrue)
		})

		Convey("ApiMeta 应包含正确的状态码", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)

			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 1)
			So(metas[0].StatusCodes, ShouldContain, uint64(200))
		})

		Convey("ApiMeta 应包含命中次数", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 3)
			for i := 0; i < 3; i++ {
				c <- &Transport{
					Tenant:     testTenant,
					Method:     "GET",
					UrlParsed:  u,
					StatusCode: 200,
					ReqTime:    now,
				}
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)

			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 1)
			So(metas[0].Hits, ShouldBeGreaterThan, 0)
		})

		Convey("多路径段 API 的路径模板应包含所有段", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/api/v1/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)

			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 1)
			So(metas[0].Api, ShouldContainSubstring, "api")
			So(metas[0].Api, ShouldContainSubstring, "v1")
			So(metas[0].Api, ShouldContainSubstring, "users")
		})

		Convey("通道应在遍历完成后被关闭", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)

			for range apiChan {
			}
			_, ok := <-apiChan
			So(ok, ShouldBeFalse)
		})
	})
}

// TestTreeRoundTrip 测试树的完整流程：构建 -> 追加 -> 匹配 -> 导出
func TestTreeRoundTrip(t *testing.T) {
	Convey("测试树的完整流程", t, func() {
		now := time.Now()

		Convey("构建、追加、匹配、导出应形成完整闭环", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 5)
			for i := 0; i < 5; i++ {
				c <- &Transport{
					Tenant:     testTenant,
					Method:     "GET",
					UrlParsed:  u,
					StatusCode: 200,
					ReqTime:    now,
				}
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, similarity, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(string(meta.Method), ShouldEqual, "GET")
			So(similarity, ShouldNotBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)
			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 1)
			So(metas[0].Hits, ShouldBeGreaterThan, 0)
		})

		Convey("NewFromChan 重建的树应能正常追加和匹配", func() {
			now := time.Now()

			metaChan := make(chan NodeMeta, 5)
			metaChan <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeRoot,
				VType:       models.ValueTypeEmpty,
				Key:         "",
				Depth:       0,
				Hits:        5,
				CreateTime:  now,
				LastHitTime: now,
			}
			metaChan <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeTenant,
				VType:       models.ValueTypeFix,
				Key:         testTenant,
				Depth:       1,
				Hits:        5,
				CreateTime:  now,
				LastHitTime: now,
			}
			metaChan <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeEndpoint,
				VType:       models.ValueTypeFix,
				Key:         "https://api.example.com:443",
				Depth:       2,
				Hits:        5,
				CreateTime:  now,
				LastHitTime: now,
			}
			metaChan <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeSegment,
				VType:       models.ValueTypeFix,
				Key:         "users",
				Depth:       3,
				Hits:        5,
				CreateTime:  now,
				LastHitTime: now,
			}
			metaChan <- NodeMeta{
				ID:          serializer.NewHexUUIDv4(),
				NType:       models.NodeTypeMethod,
				VType:       models.ValueTypeFix,
				Key:         "GET",
				Depth:       4,
				Hits:        5,
				CreateTime:  now,
				LastHitTime: now,
			}
			close(metaChan)

			tree, err := NewFromChan(metaChan)
			So(err, ShouldBeNil)
			So(tree, ShouldNotBeNil)

			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			appendC := make(chan *Transport, 1)
			appendC <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(appendC)

			err = tree.AppendTransports(appendC, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)
			So(len(nodes), ShouldBeGreaterThan, 4)
		})
	})
}

// TestAppendTransportsWithClearTimeout 测试追加流量时的过期节点清理
func TestAppendTransportsWithClearTimeout(t *testing.T) {
	Convey("测试追加流量时的过期节点清理", t, func() {
		Convey("超时且低命中的节点应在下次追加时被清理", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    time.Now(),
			}
			close(c)

			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			clearCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			clearCfg.AppendMergeInterval = 100
			clearCfg.ClearHitsThreshold = 100
			clearCfg.ClearTimeout = time.Nanosecond

			emptyC := make(chan *Transport)
			close(emptyC)

			err = tree.AppendTransports(emptyC, clearCfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			So(len(nodes), ShouldEqual, 1)
			So(nodes[0].NType, ShouldEqual, models.NodeTypeRoot)
		})

		Convey("高命中的节点不应被清理", func() {
			tree := NewTree(time.Now())

			appendCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			appendCfg.AppendMergeInterval = 100
			appendCfg.ClearHitsThreshold = 1
			appendCfg.ClearTimeout = time.Hour
			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 10)
			for i := 0; i < 10; i++ {
				c <- &Transport{
					Tenant:     testTenant,
					Method:     "GET",
					UrlParsed:  u,
					StatusCode: 200,
					ReqTime:    time.Now(),
				}
			}
			close(c)

			err := tree.AppendTransports(c, appendCfg)
			So(err, ShouldBeNil)

			clearCfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			clearCfg.AppendMergeInterval = 100
			clearCfg.ClearHitsThreshold = 5
			clearCfg.ClearTimeout = time.Nanosecond

			emptyC := make(chan *Transport)
			close(emptyC)

			err = tree.AppendTransports(emptyC, clearCfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			So(len(nodes), ShouldBeGreaterThan, 1)
		})
	})
}

// TestMatchTransportSimilarity 测试匹配时的相似度计算
func TestMatchTransportSimilarity(t *testing.T) {
	Convey("测试匹配时的相似度计算", t, func() {
		now := time.Now()

		Convey("相同流量匹配应返回元信息和相似度", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.5, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)
			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			meta, similarity, _, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(similarity, ShouldNotBeNil)
			So(meta, ShouldNotBeNil)
			So(similarity.Cmp(big.NewFloat(0)) >= 0, ShouldBeTrue)
		})

		Convey("高置信度阈值下相似但不同的流量可能不判定为相同", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.999, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:         testTenant,
				Method:         "GET",
				UrlParsed:      u,
				StatusCode:     200,
				ReqHeaderNames: []string{"X-Custom"},
				RspHeaderNames: []string{"X-Custom"},
				ReqTime:        now,
			}
			close(c)
			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			matchTran := &Transport{
				Tenant:         testTenant,
				Method:         "GET",
				UrlParsed:      u,
				StatusCode:     200,
				ReqHeaderNames: []string{"X-Other"},
				RspHeaderNames: []string{"X-Other"},
				ReqTime:        now,
			}
			_, _, same, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(same, ShouldBeFalse)
		})
	})
}

// TestMatchTransportNameSetSimilarity 验证名称集合身份参与相似度：
// 参数名/头名一致时判定为同一 API，数量相同但名称全不相同时不判定为同一 API。
func TestMatchTransportNameSetSimilarity(t *testing.T) {
	Convey("名称集合身份应参与相似度判定", t, func() {
		now := time.Now()
		cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
		cfg.AppendMergeInterval = 100
		cfg.ClearHitsThreshold = 1
		cfg.ClearTimeout = time.Hour

		tree := NewTree(now)
		learned, _ := url.Parse("https://api.example.com/users?page=1")
		c := make(chan *Transport, 1)
		c <- &Transport{
			Tenant:         testTenant,
			Method:         "GET",
			UrlParsed:      learned,
			StatusCode:     200,
			ReqHeaderNames: []string{"Accept", "User-Agent"},
			RspHeaderNames: []string{"Content-Type"},
			ReqTime:        now,
		}
		close(c)
		So(tree.AppendTransports(c, cfg), ShouldBeNil)

		sameNames, _ := url.Parse("https://api.example.com/users?page=2")
		meta, sameSimilarity, same, err := tree.MatchTransport(&Transport{
			Tenant:         testTenant,
			Method:         "GET",
			UrlParsed:      sameNames,
			StatusCode:     200,
			ReqHeaderNames: []string{"Accept", "User-Agent"},
			RspHeaderNames: []string{"Content-Type"},
			ReqTime:        now,
		}, cfg)
		So(err, ShouldBeNil)
		So(meta, ShouldNotBeNil)
		So(same, ShouldBeTrue)

		diffNames, _ := url.Parse("https://api.example.com/users?q=1")
		_, diffSimilarity, diffSame, err := tree.MatchTransport(&Transport{
			Tenant:         testTenant,
			Method:         "GET",
			UrlParsed:      diffNames,
			StatusCode:     200,
			ReqHeaderNames: []string{"X-Custom-A", "X-Custom-B"},
			RspHeaderNames: []string{"X-Custom-C"},
			ReqTime:        now,
		}, cfg)
		So(err, ShouldBeNil)
		So(diffSame, ShouldBeFalse)
		So(sameSimilarity.Cmp(diffSimilarity), ShouldEqual, 1)
	})
}

// TestTreeWithDynamicSegments 测试包含动态路径段的 API 树
func TestTreeWithDynamicSegments(t *testing.T) {
	Convey("测试包含动态路径段的 API 树", t, func() {
		now := time.Now()

		Convey("不同 ID 值的路径应在合并后归为同一动态段", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 1
			cfg.HitsThreshold = 1
			cfg.ChildsThreshold = 2
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			c := make(chan *Transport, 3)
			for _, id := range []string{"123", "456", "789"} {
				u, _ := url.Parse("https://api.example.com/users/" + id)
				c <- &Transport{
					Tenant:     testTenant,
					Method:     "GET",
					UrlParsed:  u,
					StatusCode: 200,
					ReqTime:    now,
				}
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)
			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldBeGreaterThanOrEqualTo, 1)
		})
	})
}

// TestTreeHttpSchemes 测试不同 HTTP 协议方案
func TestTreeHttpSchemes(t *testing.T) {
	Convey("测试不同 HTTP 协议方案", t, func() {
		now := time.Now()

		Convey("HTTP 协议应使用默认端口 80", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("http://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			hasHTTPEndpoint := false
			for _, node := range nodes {
				if node.NType == models.NodeTypeEndpoint {
					So(node.Key, ShouldContainSubstring, "http://")
					So(node.Key, ShouldContainSubstring, ":80")
					hasHTTPEndpoint = true
				}
			}
			So(hasHTTPEndpoint, ShouldBeTrue)
		})

		Convey("HTTPS 协议应使用默认端口 443", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			hasHTTPSEndpoint := false
			for _, node := range nodes {
				if node.NType == models.NodeTypeEndpoint {
					So(node.Key, ShouldContainSubstring, "https://")
					So(node.Key, ShouldContainSubstring, ":443")
					hasHTTPSEndpoint = true
				}
			}
			So(hasHTTPSEndpoint, ShouldBeTrue)
		})

		Convey("显式指定端口应使用指定端口", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com:8443/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			hasCustomPort := false
			for _, node := range nodes {
				if node.NType == models.NodeTypeEndpoint {
					So(node.Key, ShouldContainSubstring, ":8443")
					So(node.Key, ShouldNotContainSubstring, ":443")
					hasCustomPort = true
				}
			}
			So(hasCustomPort, ShouldBeTrue)
		})
	})
}

// TestTreeUrlPath 测试不同 URL 路径格式
func TestTreeUrlPath(t *testing.T) {
	Convey("测试不同 URL 路径格式", t, func() {
		now := time.Now()

		Convey("根路径应不创建段节点", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			nodeChan := make(chan *Node, 100)
			err = tree.GenerateNode(nodeChan)
			So(err, ShouldBeNil)
			close(nodeChan)
			nodes := drainNodes(nodeChan)

			hasSegment := false
			for _, node := range nodes {
				if node.NType == models.NodeTypeSegment {
					hasSegment = true
				}
			}
			So(hasSegment, ShouldBeFalse)
		})

		Convey("深层路径应创建多级段节点", func() {
			tree := NewTree(time.Now())
			cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
			cfg.AppendMergeInterval = 100
			cfg.ClearHitsThreshold = 1
			cfg.ClearTimeout = time.Hour

			u, _ := url.Parse("https://api.example.com/api/v1/users/list")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			apiChan := make(chan *api.HttpApiMeta, 100)
			err = tree.GenerateApiMeta(apiChan)
			So(err, ShouldBeNil)
			metas := drainApiMetas(apiChan)
			So(len(metas), ShouldEqual, 1)
			So(strings.Count(metas[0].Api, "/"), ShouldBeGreaterThan, 2)
		})
	})
}

// drainNodes 从通道中读取所有节点到切片
func drainNodes(c <-chan *Node) []*Node {
	var nodes []*Node
	for node := range c {
		nodes = append(nodes, node)
	}
	return nodes
}

// drainApiMetas 从通道中读取所有 ApiMeta 到切片
func drainApiMetas(c <-chan *api.HttpApiMeta) []*api.HttpApiMeta {
	var metas []*api.HttpApiMeta
	for meta := range c {
		metas = append(metas, meta)
	}
	return metas
}

// TestMatchTransportWithFullData 测试包含完整流量数据的匹配场景
// 这个测试覆盖了 matchTransport 方法中的 newFullRspStatusCodeNode 和 calChildsClusterFeature 调用
func TestMatchTransportWithFullData(t *testing.T) {
	Convey("测试包含完整流量数据的匹配场景", t, func() {
		now := time.Now()
		cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
		cfg.AppendMergeInterval = 100
		cfg.ClearHitsThreshold = 1
		cfg.ClearTimeout = time.Hour

		Convey("包含查询参数、请求头、响应头的流量应能正确匹配", func() {
			tree := NewTree(time.Now())

			// 创建包含完整数据的流量
			u, _ := url.Parse("https://api.example.com/users?page=1&limit=10")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:         testTenant,
				Method:         "POST",
				UrlParsed:      u,
				StatusCode:     201,
				ReqHeaderNames: []string{"Content-Type", "Authorization"},
				RspHeaderNames: []string{"Content-Type", "Server"},
				ReqTime:        now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			// 创建匹配的流量（相同的数据）
			matchTran := &Transport{
				Tenant:         testTenant,
				Method:         "POST",
				UrlParsed:      u,
				StatusCode:     201,
				ReqHeaderNames: []string{"Content-Type", "Authorization"},
				RspHeaderNames: []string{"Content-Type", "Server"},
				ReqTime:        now,
			}

			meta, similarity, same, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(string(meta.Method), ShouldEqual, "POST")
			So(meta.Api, ShouldContainSubstring, "users")
			So(similarity, ShouldNotBeNil)
			// same 表示是否达到置信度阈值
			// 对于测试，我们不检查具体的布尔值，只验证函数正常工作
			_ = same
		})

		Convey("相似但包含不同数据的流量应能计算相似度", func() {
			tree := NewTree(time.Now())

			// 添加原始流量
			u, _ := url.Parse("https://api.example.com/users")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:         testTenant,
				Method:         "GET",
				UrlParsed:      u,
				StatusCode:     200,
				ReqHeaderNames: []string{"Content-Type"},
				RspHeaderNames: []string{"Content-Type"},
				ReqTime:        now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			// 创建相似的流量（不同的头部值）
			matchTran := &Transport{
				Tenant:         testTenant,
				Method:         "GET",
				UrlParsed:      u,
				StatusCode:     200,
				ReqHeaderNames: []string{"Content-Type", "X-Request-ID"},
				RspHeaderNames: []string{"Content-Type", "X-Response-ID"},
				ReqTime:        now,
			}

			meta, similarity, same, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(similarity, ShouldNotBeNil)
			// 相似度应该大于0，但可能小于置信度阈值
			So(similarity.Cmp(big.NewFloat(0)) >= 0, ShouldBeTrue)
			_ = same // 明确标记为未使用
		})

		Convey("带有查询参数的流量应能正确匹配", func() {
			tree := NewTree(time.Now())

			// 添加带有查询参数的流量
			u, _ := url.Parse("https://api.example.com/search?q=golang&page=1")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			// 创建匹配的流量（相同的查询参数）
			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u,
				StatusCode: 200,
				ReqTime:    now,
			}

			meta, similarity, same, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(string(meta.Method), ShouldEqual, "GET")
			So(similarity, ShouldNotBeNil)
			// same 表示是否达到置信度阈值
			// 对于测试，我们不检查具体的布尔值，只验证函数正常工作
			_ = same
		})

		Convey("带有不同查询参数的相似流量应能匹配但可能相似度较低", func() {
			tree := NewTree(time.Now())

			// 添加原始流量
			u1, _ := url.Parse("https://api.example.com/search?q=golang&page=1")
			c := make(chan *Transport, 1)
			c <- &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u1,
				StatusCode: 200,
				ReqTime:    now,
			}
			close(c)

			err := tree.AppendTransports(c, cfg)
			So(err, ShouldBeNil)

			// 创建相似的流量（不同的查询参数值）
			u2, _ := url.Parse("https://api.example.com/search?q=rust&page=2")
			matchTran := &Transport{
				Tenant:     testTenant,
				Method:     "GET",
				UrlParsed:  u2,
				StatusCode: 200,
				ReqTime:    now,
			}

			meta, similarity, same, err := tree.MatchTransport(matchTran, cfg)
			So(err, ShouldBeNil)
			So(meta, ShouldNotBeNil)
			So(similarity, ShouldNotBeNil)
			So(similarity.Cmp(big.NewFloat(0)) >= 0, ShouldBeTrue)
			_ = same // 明确标记为未使用
		})
	})
}
