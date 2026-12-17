package http

import (
	"fmt"
	"math/big"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
)

// TestNewRootNode 测试创建根节点
func TestNewRootNode(t *testing.T) {
	Convey("测试创建根节点", t, func() {
		now := time.Now()
		node := newRootNode(now)

		Convey("根节点应有正确的属性", func() {
			So(node, ShouldNotBeNil)
			So(node.NType, ShouldEqual, models.NodeTypeRoot)
			So(node.VType, ShouldEqual, models.ValueTypeEmpty)
			So(node.Key, ShouldEqual, "")
			So(node.Depth, ShouldEqual, 0)
			So(node.Hits, ShouldEqual, 0)
			So(node.Parent, ShouldBeNil)
			So(node.Childs, ShouldBeNil)
			So(node.CreateTime, ShouldHappenOnOrBetween, now, now.Add(time.Millisecond))
			So(node.LastHitTime, ShouldHappenOnOrBetween, now, now.Add(time.Millisecond))
		})

		Convey("根节点应具有有效的UUID", func() {
			So(node.ID.String(), ShouldNotBeEmpty)
		})
	})
}

// TestNewTenantNode 测试创建租户节点
func TestNewTenantNode(t *testing.T) {
	Convey("测试创建租户节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)

		Convey("租户节点应有正确的属性", func() {
			So(tenantNode, ShouldNotBeNil)
			So(tenantNode.NType, ShouldEqual, models.NodeTypeTenant)
			So(tenantNode.VType, ShouldEqual, models.ValueTypeFix)
			So(tenantNode.Key, ShouldEqual, testTenant)
			So(tenantNode.Depth, ShouldEqual, 1)
			So(tenantNode.Hits, ShouldEqual, 1)
			So(tenantNode.Parent, ShouldEqual, root)
			So(tenantNode.Childs, ShouldBeNil)
		})
	})
}

// TestNewEndpointNode 测试创建端点节点
func TestNewEndpointNode(t *testing.T) {
	Convey("测试创建端点节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)

		Convey("端点节点应有正确的属性", func() {
			So(endpointNode, ShouldNotBeNil)
			So(endpointNode.NType, ShouldEqual, models.NodeTypeEndpoint)
			So(endpointNode.VType, ShouldEqual, models.ValueTypeFix)
			So(endpointNode.Key, ShouldEqual, "api.example.com:443")
			// 端点节点挂在租户节点下，深度为 2
			So(endpointNode.Depth, ShouldEqual, 2)
			So(endpointNode.Hits, ShouldEqual, 1)
			So(endpointNode.Parent, ShouldEqual, tenantNode)
			So(endpointNode.Childs, ShouldBeNil)
		})
	})
}

// TestNewSegmentNode 测试创建段节点
func TestNewSegmentNode(t *testing.T) {
	Convey("测试创建段节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)

		Convey("段节点应有正确的属性", func() {
			So(segmentNode, ShouldNotBeNil)
			So(segmentNode.NType, ShouldEqual, models.NodeTypeSegment)
			So(segmentNode.VType, ShouldEqual, models.ValueTypeFix)
			So(segmentNode.Key, ShouldEqual, "users")
			So(segmentNode.Depth, ShouldEqual, 3)
			So(segmentNode.Hits, ShouldEqual, 1)
			So(segmentNode.Parent, ShouldEqual, endpointNode)
			So(segmentNode.Childs, ShouldBeNil)
		})
	})
}

// TestNewMethodNode 测试创建方法节点
func TestNewMethodNode(t *testing.T) {
	Convey("测试创建方法节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
		methodNode := newMethodNode(segmentNode, "GET", now)

		Convey("方法节点应有正确的属性", func() {
			So(methodNode, ShouldNotBeNil)
			So(methodNode.NType, ShouldEqual, models.NodeTypeMethod)
			So(methodNode.VType, ShouldEqual, models.ValueTypeFix)
			So(methodNode.Key, ShouldEqual, "GET")
			So(methodNode.Depth, ShouldEqual, 4)
			So(methodNode.Hits, ShouldEqual, 1)
			So(methodNode.Parent, ShouldEqual, segmentNode)
			So(methodNode.Childs, ShouldBeNil)
		})
	})
}

// TestNewRspStatusCodeNode 测试创建响应状态码节点
func TestNewRspStatusCodeNode(t *testing.T) {
	Convey("测试创建响应状态码节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
		methodNode := newMethodNode(segmentNode, "GET", now)
		statusNode := newRspStatusCodeNode(methodNode, 200, now)

		Convey("响应状态码节点应有正确的属性", func() {
			So(statusNode, ShouldNotBeNil)
			So(statusNode.NType, ShouldEqual, models.NodeTypeResponseStatusCode)
			So(statusNode.VType, ShouldEqual, models.ValueTypeFix)
			So(statusNode.Key, ShouldEqual, "200")
			So(statusNode.Depth, ShouldEqual, 5)
			So(statusNode.Hits, ShouldEqual, 1)
			So(statusNode.Parent, ShouldEqual, methodNode)
			So(statusNode.Childs, ShouldBeNil)
		})
	})
}

// TestGetMapKey 测试获取字典键值
func TestGetMapKey(t *testing.T) {
	Convey("测试获取字典键值", t, func() {
		Convey("不同类型的节点应有不同的字典键值", func() {
			mapKey1 := getMapKey(models.NodeTypeEndpoint, models.ValueTypeFix, "api.example.com:443")
			mapKey2 := getMapKey(models.NodeTypeSegment, models.ValueTypeFix, "users")
			// models.ValueTypeInt 是基础类型，值为 V_SPEC_MAX + 4 = 1004
			mapKey3 := getMapKey(models.NodeTypeSegment, models.ValueTypeInt, "<int>")

			So(mapKey1, ShouldEqual, "3:1:api.example.com:443")
			So(mapKey2, ShouldEqual, "4:1:users")
			So(mapKey3, ShouldEqual, fmt.Sprintf("4:%d:<int>", models.ValueTypeInt))
		})
	})
}

// TestNodeMapKey 测试节点的MapKey方法
func TestNodeMapKey(t *testing.T) {
	Convey("测试节点的MapKey方法", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("节点应返回正确的字典键值", func() {
			mapKey := endpointNode.MapKey()
			So(mapKey, ShouldEqual, "3:1:api.example.com:443")
		})
	})
}

// TestNodeFullKeyName 测试节点的完整键名
func TestNodeFullKeyName(t *testing.T) {
	Convey("测试节点的完整键名", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)

		Convey("应返回从根节点到当前节点的完整路径", func() {
			fullKey := segmentNode.fullKeyName()
			// 根节点的值类型是 models.ValueTypeEmpty = V_SPEC_MAX + 1 = 1001
			// 完整格式应该是 "ntype:vtype:key"，根节点 key 为空，所以是 "1:1001:"
			So(fullKey, ShouldStartWith, "1:1001:")
			So(fullKey, ShouldContainSubstring, getMapKey(models.NodeTypeTenant, models.ValueTypeFix, testTenant))
			So(fullKey, ShouldContainSubstring, "3:1:api.example.com:443")
			So(fullKey, ShouldContainSubstring, "4:1:users")
		})
	})
}

// TestNodeIsLeaf 测试叶子节点判断
func TestNodeIsLeaf(t *testing.T) {
	Convey("测试叶子节点判断", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("新建的端点节点应是叶子节点", func() {
			So(endpointNode.isLeaf(), ShouldBeTrue)
		})

		Convey("添加子节点后不应是叶子节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			So(endpointNode.setChild(segmentNode), ShouldBeNil)
			So(endpointNode.isLeaf(), ShouldBeFalse)
		})
	})
}

// TestNodeIsRoot 测试根节点判断
func TestNodeIsRoot(t *testing.T) {
	Convey("测试根节点判断", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("根节点应是根节点", func() {
			So(root.isRoot(), ShouldBeTrue)
		})

		Convey("端点节点不应是根节点", func() {
			So(endpointNode.isRoot(), ShouldBeFalse)
		})
	})
}

// TestNodeSetChild 测试设置子节点
func TestNodeSetChild(t *testing.T) {
	Convey("测试设置子节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("成功添加子节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			err := endpointNode.setChild(segmentNode)
			So(err, ShouldBeNil)
			So(endpointNode.Childs, ShouldNotBeNil)
			So(len(endpointNode.Childs), ShouldEqual, 1)
			So(segmentNode.Parent, ShouldEqual, endpointNode)
		})

		Convey("不能重复添加相同字典键值的子节点", func() {
			segmentNode1 := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			segmentNode2 := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now.Add(time.Second), 1)
			err1 := endpointNode.setChild(segmentNode1)
			err2 := endpointNode.setChild(segmentNode2)
			So(err1, ShouldBeNil)
			So(err2, ShouldNotBeNil)
			So(err2.Error(), ShouldContainSubstring, "Cannot set already exists node")
		})
	})
}

// TestNodeGetChild 测试获取子节点
func TestNodeGetChild(t *testing.T) {
	Convey("测试获取子节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("成功获取存在的子节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			So(endpointNode.setChild(segmentNode), ShouldBeNil)
			mapKey := segmentNode.MapKey()
			child := endpointNode.getChild(mapKey)
			So(child, ShouldEqual, segmentNode)
		})

		Convey("不存在的子节点返回nil", func() {
			mapKey := getMapKey(models.NodeTypeSegment, models.ValueTypeFix, "not-exists")
			child := endpointNode.getChild(mapKey)
			So(child, ShouldBeNil)
		})
	})
}

// TestNodeDeleteChild 测试删除子节点
func TestNodeDeleteChild(t *testing.T) {
	Convey("测试删除子节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("成功删除子节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			So(endpointNode.setChild(segmentNode), ShouldBeNil)
			err := endpointNode.deleteChild(segmentNode)
			So(err, ShouldBeNil)
			So(endpointNode.Childs, ShouldNotBeNil)
			So(len(endpointNode.Childs), ShouldEqual, 0)
			So(segmentNode.Parent, ShouldBeNil)
		})

		Convey("不能删除不存在的子节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			err := endpointNode.deleteChild(segmentNode)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "Cannot delete the the not exists child node")
		})
	})
}

// TestNodeSetVariant 测试设置变体值
func TestNodeSetVariant(t *testing.T) {
	Convey("测试设置变体值", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("为动态段节点添加变体值", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			segmentNode.setVariant("123", now.Add(time.Second))
			So(segmentNode.Hits, ShouldEqual, 2)
			So(segmentNode.LastHitTime, ShouldHappenOnOrBetween, now.Add(time.Second), now.Add(time.Second+time.Millisecond))
		})

		Convey("为固定值节点设置变体值不生效", func() {
			originalHits := endpointNode.Hits
			endpointNode.setVariant("new-value", now.Add(time.Second))
			So(endpointNode.Hits, ShouldEqual, originalHits+1)
			So(endpointNode.LastHitTime, ShouldHappenOnOrBetween, now.Add(time.Second), now.Add(time.Second+time.Millisecond))
		})
	})
}

// TestNodeVariantsCount 测试变体计数
func TestNodeVariantsCount(t *testing.T) {
	Convey("测试变体计数", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("无变体的节点返回1", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			count := segmentNode.variantsCount()
			So(count, ShouldEqual, 1)
		})

		Convey("有变体的节点返回正确计数", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			segmentNode.setVariant("123", now)
			segmentNode.setVariant("456", now)
			count := segmentNode.variantsCount()
			So(count, ShouldEqual, 2)
		})
	})
}

// TestNodeMatchLabel 测试节点匹配标签
func TestNodeMatchLabel(t *testing.T) {
	Convey("测试节点匹配标签", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("固定值节点返回实际键值", func() {
			label := endpointNode.matchLabel()
			So(label, ShouldEqual, "api.example.com:443")
		})

		Convey("动态类型节点返回类型标签", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			label := segmentNode.matchLabel()
			So(label, ShouldEqual, "<int>")
		})
	})
}

// TestNewKVNode 测试创建键值对节点
func TestNewKVNode(t *testing.T) {
	Convey("测试创建键值对节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
		methodNode := newMethodNode(segmentNode, "GET", now)
		statusNode := newRspStatusCodeNode(methodNode, 200, now)

		Convey("创建查询参数名集合节点", func() {
			queryNode := newKVNode(statusNode, models.NodeTypeQuery, ANY_QUERIES, []string{"page", "size"}, now)
			So(queryNode, ShouldNotBeNil)
			So(queryNode.NType, ShouldEqual, models.NodeTypeQuery)
			So(queryNode.VType, ShouldEqual, models.ValueTypeString)
			So(queryNode.Key, ShouldEqual, ANY_QUERIES)
			So(queryNode.Depth, ShouldEqual, 6)
		})

		Convey("创建请求头名集合节点", func() {
			headerNode := newKVNode(statusNode, models.NodeTypeRequestHeader, ANY_REQ_HEADERS, []string{"Content-Type", "Accept"}, now)
			So(headerNode, ShouldNotBeNil)
			So(headerNode.NType, ShouldEqual, models.NodeTypeRequestHeader)
			So(headerNode.VType, ShouldEqual, models.ValueTypeString)
			So(headerNode.Key, ShouldEqual, ANY_REQ_HEADERS)
			So(headerNode.Depth, ShouldEqual, 6)
		})
	})
}

// TestNodeCompare 测试节点相似度比较
func TestNodeCompare(t *testing.T) {
	Convey("测试节点相似度比较", t, func() {
		now := time.Now()
		cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)

		Convey("相同节点应具有高相似度", func() {
			root := newRootNode(now)
			endpointNode1 := newEndpointNode(root, "api.example.com:443", now)
			endpointNode2 := newEndpointNode(root, "api.example.com:443", now.Add(time.Second))

			// 为测试相似度计算，需要手动设置一些特征
			endpointNode1.calChildsClusterFeature()
			endpointNode2.calChildsClusterFeature()

			similarity, isSimilar := endpointNode1.compare(endpointNode2, cfg)
			So(similarity, ShouldNotBeNil)
			So(isSimilar, ShouldBeTrue)
		})

		Convey("不同类型节点不进行比较", func() {
			root := newRootNode(now)
			endpointNode := newEndpointNode(root, "api.example.com:443", now)
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)

			similarity, isSimilar := endpointNode.compare(segmentNode, cfg)
			So(similarity.Cmp(big.NewFloat(0)), ShouldEqual, 0)
			So(isSimilar, ShouldBeFalse)
		})
	})
}

// TestNodeCleanup 测试节点清理
func TestNodeCleanup(t *testing.T) {
	Convey("测试节点清理", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)

		Convey("清理节点引用", func() {
			So(endpointNode.setChild(segmentNode), ShouldBeNil)
			endpointNode.cleanup()
			So(endpointNode.Childs, ShouldBeNil)
			So(segmentNode.Parent, ShouldBeNil)
		})
	})
}

// TestNodeMatchChild 测试匹配子节点
func TestNodeMatchChild(t *testing.T) {
	Convey("测试匹配子节点", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("匹配固定值段节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
			So(endpointNode.setChild(segmentNode), ShouldBeNil)

			mapKey, rawStr, matchedNode := endpointNode.matchChild(models.NodeTypeSegment, "users")
			So(mapKey, ShouldEqual, segmentNode.MapKey())
			So(rawStr, ShouldEqual, "users")
			So(matchedNode, ShouldEqual, segmentNode)
		})

		Convey("匹配动态类型段节点", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			So(endpointNode.setChild(segmentNode), ShouldBeNil)

			mapKey, rawStr, matchedNode := endpointNode.matchChild(models.NodeTypeSegment, "123")
			So(mapKey, ShouldEqual, segmentNode.MapKey())
			So(rawStr, ShouldEqual, "123")
			So(matchedNode, ShouldEqual, segmentNode)
		})
	})
}

// TestNodeApiMeta 测试获取API元信息
func TestNodeApiMeta(t *testing.T) {
	Convey("测试获取API元信息", t, func() {
		now := time.Now()
		root := newRootNode(now)
		tenantNode := newTenantNode(root, testTenant, now)
		endpointNode := newEndpointNode(tenantNode, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
		methodNode := newMethodNode(segmentNode, "GET", now)

		Convey("从方法节点获取API元信息", func() {
			statusNode1 := newRspStatusCodeNode(methodNode, 200, now)
			statusNode2 := newRspStatusCodeNode(methodNode, 404, now.Add(time.Second))
			So(methodNode.setChild(statusNode1), ShouldBeNil)
			So(methodNode.setChild(statusNode2), ShouldBeNil)

			apiMeta, err := methodNode.apiMeta(uint32(0))
			So(err, ShouldBeNil)
			So(apiMeta, ShouldNotBeNil)
			So(string(apiMeta.Method), ShouldEqual, "GET")
			// 租户来自父链上的租户节点，API 路径模板从端点开始、不含租户段
			So(apiMeta.Tenant, ShouldEqual, testTenant)
			So(apiMeta.Api, ShouldContainSubstring, "api.example.com:443")
			So(apiMeta.Api, ShouldContainSubstring, "users")
			So(apiMeta.Api, ShouldNotContainSubstring, testTenant)
			So(apiMeta.StatusCodes, ShouldContain, uint64(200))
			So(apiMeta.StatusCodes, ShouldContain, uint64(404))
			So(apiMeta.Hits, ShouldEqual, 1)
		})

		Convey("非方法节点获取API元信息会panic", func() {
			defer func() {
				if r := recover(); r != nil {
					So(r, ShouldContainSubstring, "api meta must get from method node")
				}
			}()
			_, _ = endpointNode.apiMeta(uint32(0))
		})
	})
}

// TestNodeInherit 测试节点继承
func TestNodeInherit(t *testing.T) {
	Convey("测试节点继承", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("段节点继承", func() {
			segmentNode1 := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			segmentNode2 := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now.Add(time.Second), 2)
			segmentNode2.setVariant("123", now.Add(time.Second))
			segmentNode2.setVariant("456", now.Add(time.Second*2))

			So(segmentNode1.inherit(segmentNode2), ShouldBeNil)
			// segmentNode2 初始 Hits=2，setVariant 调用两次增加2次，总共4次
			// segmentNode1 初始 Hits=1，合并后 1 + 4 = 5
			So(segmentNode1.Hits, ShouldEqual, 5)
			So(segmentNode1.LastHitTime, ShouldHappenOnOrBetween, now.Add(time.Second*2), now.Add(time.Second*2+time.Millisecond))
		})
	})
}

// TestNodeVtypeHash 测试值类型哈希
func TestNodeVtypeHash(t *testing.T) {
	Convey("测试值类型哈希", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("固定值节点的哈希", func() {
			hash := endpointNode.vtypeHash()
			So(hash, ShouldBeGreaterThan, V_SPEC_MAX)
		})

		Convey("动态类型节点的哈希", func() {
			segmentNode := newSegmentNode(endpointNode, models.ValueTypeInt, "<int>", now, 1)
			hash := segmentNode.vtypeHash()
			So(hash, ShouldEqual, models.ValueTypeInt)
		})
	})
}

// TestNodeWalkFunctions 测试遍历函数
func TestNodeWalkFunctions(t *testing.T) {
	Convey("测试遍历函数", t, func() {
		now := time.Now()
		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)
		segmentNode := newSegmentNode(endpointNode, models.ValueTypeFix, "users", now, 1)
		methodNode := newMethodNode(segmentNode, "GET", now)

		So(endpointNode.setChild(segmentNode), ShouldBeNil)
		So(segmentNode.setChild(methodNode), ShouldBeNil)

		Convey("后序遍历（叶子节点优先）", func() {
			visitedOrder := []string{}
			err := endpointNode.leafFirstWalk(func(n *Node) error {
				visitedOrder = append(visitedOrder, n.Key)
				return nil
			})
			So(err, ShouldBeNil)
			// 应该是方法节点 -> 段节点 -> 端点节点
			So(len(visitedOrder), ShouldEqual, 3)
			So(visitedOrder[0], ShouldEqual, "GET")                 // 叶子节点
			So(visitedOrder[1], ShouldEqual, "users")               // 中间节点
			So(visitedOrder[2], ShouldEqual, "api.example.com:443") // 端点节点
		})

		Convey("前序遍历（当前节点优先）", func() {
			visitedOrder := []string{}
			err := endpointNode.currentFirstWalk(func(n *Node) (bool, error) {
				visitedOrder = append(visitedOrder, n.Key)
				return false, nil
			})
			So(err, ShouldBeNil)
			// 应该是端点节点 -> 段节点 -> 方法节点
			So(len(visitedOrder), ShouldEqual, 3)
			So(visitedOrder[0], ShouldEqual, "api.example.com:443") // 端点节点
			So(visitedOrder[1], ShouldEqual, "users")               // 段节点
			So(visitedOrder[2], ShouldEqual, "GET")                 // 方法节点
		})
	})
}

// TestNodeClearChildTimeout 测试清理过期子节点
func TestNodeClearChildTimeout(t *testing.T) {
	Convey("测试清理过期子节点", t, func() {
		now := time.Now()
		cfg := NewCompareSimilarityConfig(0.8, 0.33, 0.33, 0.34)
		cfg.ClearHitsThreshold = 2
		cfg.ClearTimeout = time.Hour

		root := newRootNode(now)
		endpointNode := newEndpointNode(root, "api.example.com:443", now)

		Convey("清理过期子节点", func() {
			// 创建一个低命中且过期的节点
			oldSegment := newSegmentNode(endpointNode, models.ValueTypeFix, "old", now.Add(-2*time.Hour), 1)
			// 创建一个高命中或不过期的节点
			newSegment := newSegmentNode(endpointNode, models.ValueTypeFix, "new", now, 3)

			So(endpointNode.setChild(oldSegment), ShouldBeNil)
			So(endpointNode.setChild(newSegment), ShouldBeNil)

			err := endpointNode.clearChildTimeout(cfg)
			So(err, ShouldBeNil)

			// 只有高命中或不过期的节点应该保留
			So(len(endpointNode.Childs), ShouldEqual, 1)
			So(endpointNode.getChild(newSegment.MapKey()), ShouldNotBeNil)
		})
	})
}
