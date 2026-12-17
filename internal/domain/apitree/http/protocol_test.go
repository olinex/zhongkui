package http

import (
	"net/url"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
)

// protocolTestConfig 返回协议层用例统一使用的相似度配置：
// 关闭自动归并（AppendMergeInterval 大于用例流量数），避免归并掩盖层级问题。
func protocolTestConfig() *CompareSimilarityConfig {
	cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
	cfg.AppendMergeInterval = 100
	cfg.ClearHitsThreshold = 1
	cfg.ClearTimeout = time.Hour
	return cfg
}

// buildProtocolTestTree 用给定流量批量建树，返回建好的树与追加过程中的错误。
func buildProtocolTestTree(transports ...*Transport) (*Tree, error) {
	tree := NewTree(time.Now())
	c := make(chan *Transport, len(transports))
	for _, tran := range transports {
		c <- tran
	}
	close(c)
	return tree, tree.AppendTransports(c, protocolTestConfig())
}

// newProtocolTestTransport 构造一条指定协议、方法、URL 与状态码的测试流量。
func newProtocolTestTransport(protocol models.Protocol, method, rawURL string, statusCode uint64, now time.Time) *Transport {
	parsed, _ := url.Parse(rawURL)
	return &Transport{
		Tenant:     testTenant,
		Protocol:   protocol,
		Method:     models.HTTPMethod(method),
		UrlParsed:  parsed,
		StatusCode: statusCode,
		ReqTime:    now,
	}
}

// drainTreeNodes 遍历整棵树并返回全部节点。
func drainTreeNodes(tree *Tree) []*Node {
	nodeChan := make(chan *Node, 100)
	if err := tree.GenerateNode(nodeChan); err != nil {
		panic(err)
	}
	close(nodeChan)
	return drainNodes(nodeChan)
}

// TestAppendTransportProtocolLayer 测试协议节点在树中的位置与属性。
func TestAppendTransportProtocolLayer(t *testing.T) {
	Convey("测试协议节点的层级位置", t, func() {
		now := time.Now()

		Convey("models.NodeTypeProtocol 常量位于 models.NodeTypeSegment 与 models.NodeTypeMethod 之间", func() {
			So(models.NodeTypeProtocol, ShouldEqual, models.NodeTypeSegment+1)
			So(models.NodeTypeMethod, ShouldEqual, models.NodeTypeProtocol+1)
		})

		Convey("追加流量后层级为 段 -> 协议 -> 方法 -> 状态码", func() {
			tree, err := buildProtocolTestTree(
				newProtocolTestTransport(models.ProtocolHTTP2, "GET", "https://api.example.com/users/42", 200, now),
			)
			So(err, ShouldBeNil)

			var method *Node
			protocolCount := 0
			for _, node := range drainTreeNodes(tree) {
				switch node.NType {
				case models.NodeTypeProtocol:
					protocolCount++
					So(node.VType, ShouldEqual, models.ValueTypeFix)
					So(node.Key, ShouldEqual, string(models.ProtocolHTTP2))
					So(node.Parent.NType, ShouldEqual, models.NodeTypeSegment)
				case models.NodeTypeMethod:
					method = node
				}
			}
			So(protocolCount, ShouldEqual, 1)
			So(method, ShouldNotBeNil)
			So(method.Parent.NType, ShouldEqual, models.NodeTypeProtocol)
			So(method.Parent.Key, ShouldEqual, string(models.ProtocolHTTP2))
			So(method.Parent.Parent.NType, ShouldEqual, models.NodeTypeSegment)
			So(method.Parent.Parent.Key, ShouldEqual, "42")
			So(len(method.Childs), ShouldEqual, 1)
		})

		Convey("路径为根时协议节点直接挂在端点节点下", func() {
			tree, err := buildProtocolTestTree(
				newProtocolTestTransport(models.ProtocolHTTP1, "GET", "https://api.example.com/", 200, now),
			)
			So(err, ShouldBeNil)

			protocolCount := 0
			for _, node := range drainTreeNodes(tree) {
				if node.NType != models.NodeTypeProtocol {
					continue
				}
				protocolCount++
				So(node.Parent.NType, ShouldEqual, models.NodeTypeEndpoint)
			}
			So(protocolCount, ShouldEqual, 1)
		})
	})
}

// TestMatchTransportProtocolIsolation 测试协议作为 API 身份的一部分：
// 同一路径模板的两种协议各自成树，匹配按协议隔离，协议不匹配即视为未识别。
func TestMatchTransportProtocolIsolation(t *testing.T) {
	Convey("测试协议隔离的建树与匹配", t, func() {
		now := time.Now()
		cfg := protocolTestConfig()
		tree, err := buildProtocolTestTree(
			newProtocolTestTransport(models.ProtocolHTTP1, "GET", "https://api.example.com/users", 200, now),
			newProtocolTestTransport(models.ProtocolHTTP1, "GET", "https://api.example.com/users", 200, now),
			newProtocolTestTransport(models.ProtocolHTTP2, "GET", "https://api.example.com/users", 200, now),
		)
		So(err, ShouldBeNil)

		apiChan := make(chan *api.HttpApiMeta, 10)
		So(tree.GenerateApiMeta(apiChan), ShouldBeNil)
		metas := drainApiMetas(apiChan)
		So(len(metas), ShouldEqual, 2)

		byProtocol := make(map[string]*api.HttpApiMeta, len(metas))
		for _, meta := range metas {
			byProtocol[string(meta.Protocol)] = meta
			// api 串恒为「主机 + 路径模板」，不出现协议字样
			So(meta.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP1))
			So(meta.Api, ShouldNotContainSubstring, string(models.ProtocolHTTP2))
			So(meta.Api, ShouldContainSubstring, "api.example.com")
			So(meta.Api, ShouldContainSubstring, "users")
		}
		So(byProtocol[string(models.ProtocolHTTP1)], ShouldNotBeNil)
		So(byProtocol[string(models.ProtocolHTTP2)], ShouldNotBeNil)
		// 命中次数按协议各自累计：h1 两条、h2 一条互不混合
		So(byProtocol[string(models.ProtocolHTTP1)].Hits, ShouldEqual, 2)
		So(byProtocol[string(models.ProtocolHTTP2)].Hits, ShouldEqual, 1)
		So(byProtocol[string(models.ProtocolHTTP1)].ID, ShouldNotEqual, byProtocol[string(models.ProtocolHTTP2)].ID)

		Convey("同一流量按协议匹配到各自的协议子树", func() {
			for _, protocol := range []models.Protocol{models.ProtocolHTTP1, models.ProtocolHTTP2} {
				meta, similarity, same, err := tree.MatchTransport(
					newProtocolTestTransport(protocol, "GET", "https://api.example.com/users", 200, now),
					cfg,
				)
				So(err, ShouldBeNil)
				So(meta, ShouldNotBeNil)
				So(same, ShouldBeTrue)
				So(similarity.Sign(), ShouldEqual, 1)
				So(meta.Protocol, ShouldEqual, protocol)
				So(meta.ID, ShouldEqual, byProtocol[string(protocol)].ID)
			}
		})

		Convey("树中无对应协议子树时视为未识别，不跨协议回退", func() {
			meta, _, same, err := tree.MatchTransport(
				newProtocolTestTransport("http3", "GET", "https://api.example.com/users", 200, now),
				cfg,
			)
			So(err, ShouldBeNil)
			So(meta, ShouldBeNil)
			So(same, ShouldBeFalse)
		})
	})
}
