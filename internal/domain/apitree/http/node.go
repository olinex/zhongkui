// Package apitree 提供了 HTTP API 树结构的构建与分析功能。
// 本文件定义了 API 树的节点系统，用于将 HTTP 流量数据组织成树状结构，
// 并支持节点的匹配、继承、合并与相似度比较等核心操作。
//
// API 树的层级结构为：
//
//	根节点(ROOT) -> 租户节点(TENANT) -> 端点节点(ENDPOINT) -> 段节点(SEGMENT) -> 协议节点(PROTOCOL)
//	-> 方法节点(METHOD) -> 状态码节点(STATUS_CODE)
//
// 状态码节点之下是三类名称集合节点：URL 查询参数名(QUERY)、请求头名(REQ_HEADER)、响应头名(RSP_HEADER)。
package http

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"

	"math/big"
	"sort"

	"strconv"

	"time"

	"github.com/kelindar/bitmap"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/ml"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// API 树节点类型的取值直接引用平台模型层常量（枚举类 apiNodeType）：
// models.NodeTypeRoot、models.NodeTypeTenant、models.NodeTypeEndpoint、models.NodeTypeSegment、
// models.NodeTypeProtocol、models.NodeTypeMethod、models.NodeTypeQuery、models.NodeTypeRequestHeader、
// models.NodeTypeResponseStatusCode、models.NodeTypeResponseHeader，本包不再重复声明别名。

const (
	// ANY_QUERIES 是查询参数名集合节点的固定 Key。
	// 查询参数名会作为该节点的变体累计，从而只保留“出现过哪些参数”的结构信号。
	ANY_QUERIES = "__QUERIES__"
	// ANY_REQ_HEADERS 是请求头名集合节点的固定 Key。
	// 请求头名会作为该节点的变体累计，从而只保留“出现过哪些头”的结构信号。
	ANY_REQ_HEADERS = "__REQ_HEADERS__"
	// ANY_RSP_HEADERS 是响应头名集合节点的固定 Key，语义同 ANY_REQ_HEADERS。
	ANY_RSP_HEADERS = "__RSP_HEADERS__"
)

// NodeMeta 包含节点的元数据信息，是 Node 结构体的嵌入部分。
// 这些字段记录了节点的身份标识、类型信息、统计指标以及聚类特征等。
type NodeMeta struct {
	// ID 是节点的唯一标识符，使用 UUID v4 格式。
	// 主要用于将节点存储至数据库时，记录节点之间的父子关系。
	ID serializer.HexUUID
	// NType 是节点的类型，决定了节点在 API 树中的角色和层级关系。
	NType models.NodeType
	// VType 是节点的值类型，描述节点所承载的数据类型。
	// 对于固定值节点（models.ValueTypeFix），值就是 Key 本身；
	// 对于动态值节点，值类型描述了节点所代表的数据类别（如整数、字符串等）。
	VType models.ValueType
	// Key 是节点的键值，其含义会根据节点的值类型发生变化：
	//   - 当 VType 为 models.ValueTypeFix 时，Key 就是值本身（如端点名 "api.example.com:443"）
	//   - 当 VType 为其他类型时，Key 为值类型的标签名（如 "<int>"、"<str>"）
	Key string
	// Depth 是节点在树上的深度，根节点深度为 0，租户节点深度为 1。
	// 不同深度的节点不存在合并的可能，深度也影响聚类特征计算的权重。
	Depth int64
	// Hits 是该节点被流量命中的次数，反映了该节点的访问热度。
	Hits int64
	// Variants 是变体位图，记录了该节点出现过的不同值。
	// 当节点的值类型为离散类型（如整数、字符串）时，变体位图用于快速判断
	// 某个值是否曾经在该节点位置出现过（基于布隆过滤器原理）。
	Variants bitmap.Bitmap
	// ChildsPopularity 是子节点热度特征，体现子节点被流量命中的情况。
	// 子节点的深度越深，热度的权重越高；越相似的节点热度也应该越相似。
	// 计算公式：depth * hits 的聚合
	ChildsPopularity *ml.BirchClusterFeature
	// ChildsDispersion 是子节点类型分布特征，呈现子节点的类型组成。
	// 子节点类型分布越相似的节点，相似度就越高。
	// 计算公式：depth * (vtype * ntype) * (parent_vtype * parent_ntype) hash 的聚合
	ChildsDispersion *ml.BirchClusterFeature
	// ChildsConcentration 是子节点值分布特征，呈现子节点的值离散程度。
	// 子节点值分布越相似的节点，相似度就越高。
	// 计算公式：depth * variant_count 的聚合
	ChildsConcentration *ml.BirchClusterFeature
	// CreateTime 是节点的创建时间。
	CreateTime time.Time
	// LastHitTime 是节点最后一次被流量命中的时间。
	// 超过设定时间没有流量命中的节点及其子节点会被清理，以避免嗅探流量不断创建新节点。
	LastHitTime time.Time
}

// Node 是 HTTP 流量的 API 树节点。
//
// 树节点有不同的类型，通过 NType 属性区分，且不同类型的节点有强制约束的依赖关系。
// 节点之间通过 Parent 和 Childs 形成树状结构，Childs 使用字典键值（MapKey）作为索引。
type Node struct {
	NodeMeta
	// Parent 是当前节点的父节点引用，根节点的 Parent 为 nil。
	Parent *Node
	// Childs 是当前节点的子节点映射表，键为子节点的字典键值（MapKey）。
	// 为了减少内存占用，叶子节点的 Childs 为 nil 而非空 map。
	Childs map[string]*Node
}

// newNodeMeta 创建节点的元数据。
// 该辅助函数用于消除各工厂函数中 NodeMeta 初始化代码的重复。
func newNodeMeta(ntype models.NodeType, vtype models.ValueType, key string, depth int64, hits int64, variants bitmap.Bitmap, now time.Time) NodeMeta {
	return NodeMeta{
		ID:                  serializer.NewHexUUIDv4(),
		NType:               ntype,
		VType:               vtype,
		Key:                 key,
		Depth:               depth,
		Hits:                hits,
		Variants:            variants,
		ChildsPopularity:    ml.NewBirchClusterFeature(),
		ChildsDispersion:    ml.NewBirchClusterFeature(),
		ChildsConcentration: ml.NewBirchClusterFeature(),
		CreateTime:          now,
		LastHitTime:         now,
	}
}

// newRootNode 创建一个根节点。
// 根节点是 API 树的入口，深度为 0，命中次数为 0。
// 目前只有根节点的值类型为 models.ValueTypeEmpty。
func newRootNode(now time.Time) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeRoot, models.ValueTypeEmpty, "", 0, 0, nil, now),
		Parent:   nil,
		Childs:   nil,
	}
}

// newTenantNode 创建一个租户节点。
// 租户节点是根节点下的一级分区节点，键为租户名，其子树只由该租户的流量生长。
// 租户节点的值类型为 models.ValueTypeFix，其值和值类型永远不会发生改变。
func newTenantNode(parent *Node, tenant string, now time.Time) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeTenant, models.ValueTypeFix, tenant, parent.Depth+1, 1, nil, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// newEndpointNode 创建一个端点节点。
// 所谓 endpoint（端点）即主机名+端口的组合（如 "api.example.com:443"）。
// 端点节点的值类型为 models.ValueTypeFix，其值和值类型永远不会发生改变。
func newEndpointNode(parent *Node, endpoint string, now time.Time) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeEndpoint, models.ValueTypeFix, endpoint, parent.Depth+1, 1, nil, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// newSegmentNode 创建一个段节点。
// 所谓 segment（段）即 URL Path 部分按斜杠分隔的路径段。
// 段节点的值类型会跟随 API 段归并而发生变化，因此新增节点的值类型需要在外部确定。
//
// 参数：
//   - parent: 父节点
//   - vtype:  值类型（创建时通常为 models.ValueTypeFix，合并后可能升格为动态类型）
//   - segment: 段的值（固定段为实际值如 "users"，动态段为空字符串）
//   - now:    创建时间
//   - hits:   初始命中次数
func newSegmentNode(parent *Node, vtype models.ValueType, segment string, now time.Time, hits int64) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeSegment, vtype, segment, parent.Depth+1, hits, nil, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// newProtocolNode 创建一个协议节点。
// 协议节点位于段节点与方法节点之间，把「协议」并入 API 身份：
// 同一路径模板在 HTTP/1.x 与 HTTP/2 下各自成为一个独立 API。
// 协议节点的值类型为 models.ValueTypeFix，Key 只能取 models.ProtocolHTTP1 或 models.ProtocolHTTP2，其值和值类型永远不会发生改变。
//
// 参数：
//   - parent:   父节点（段节点，或路径为空时的端点节点）
//   - protocol: 协议标识（models.ProtocolHTTP1 / models.ProtocolHTTP2）
//   - now:      创建时间
func newProtocolNode(parent *Node, protocol models.Protocol, now time.Time) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeProtocol, models.ValueTypeFix, string(protocol), parent.Depth+1, 1, nil, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// newMethodNode 创建一个 HTTP 方法节点。
// 方法节点的值类型为 models.ValueTypeFix，其值和值类型永远不会发生改变。
func newMethodNode(parent *Node, method models.HTTPMethod, now time.Time) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeMethod, models.ValueTypeFix, string(method), parent.Depth+1, 1, nil, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// newRspStatusCodeNode 创建一个响应状态码节点。
// 响应状态码的值可枚举，值类型为 models.ValueTypeFix。
func newRspStatusCodeNode(parent *Node, code uint64, now time.Time) *Node {
	return &Node{
		NodeMeta: newNodeMeta(models.NodeTypeResponseStatusCode, models.ValueTypeFix, strconv.FormatUint(code, 10), parent.Depth+1, 1, nil, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// newFullRspStatusCodeNode 创建响应状态码节点及其后续的完整参数节点。
// 参数节点包含以下三类，均为“名称集合节点”，变体是键名而非取值：
//  1. URL 查询参数名集合节点（models.NodeTypeQuery）
//  2. 请求头名集合节点（models.NodeTypeRequestHeader）
//  3. 响应头名集合节点（models.NodeTypeResponseHeader）
//
// 参数：
//   - parent:      父节点（通常为方法节点）
//   - code:        HTTP 响应状态码
//   - now:         创建时间
//   - queries:         URL 查询参数名列表
//   - reqHeaderNames:  请求头名列表
//   - rspHeaderNames:  响应头名列表
func newFullRspStatusCodeNode(parent *Node, code uint64, now time.Time, queries, reqHeaderNames, rspHeaderNames []string) (*Node, error) {
	statusCodeNode := newRspStatusCodeNode(parent, code, now)
	if err := statusCodeNode.upsertNameSet(models.NodeTypeQuery, ANY_QUERIES, queries, now); err != nil {
		return nil, errors.WithStack(err)
	}
	if err := statusCodeNode.upsertNameSet(models.NodeTypeRequestHeader, ANY_REQ_HEADERS, reqHeaderNames, now); err != nil {
		return nil, errors.WithStack(err)
	}
	if err := statusCodeNode.upsertNameSet(models.NodeTypeResponseHeader, ANY_RSP_HEADERS, rspHeaderNames, now); err != nil {
		return nil, errors.WithStack(err)
	}
	return statusCodeNode, nil
}

// paramNames 取出键值对映射中出现的全部键名（跳过无取值的键）。
func paramNames(values map[string][]string) []string {
	names := make([]string, 0, len(values))
	for name, items := range values {
		if len(items) == 0 {
			continue
		}
		names = append(names, name)
	}
	return names
}

// hitNameSet 记录一条流量命中的名称集合。
// 与 setVariant 不同，命中次数按流量计一次，名称只并入变体位图；
// 否则多个名称会把 Hits 放大成「名称数 × 流量数」，让热度特征失真。
func (n *Node) hitNameSet(names []string, hitTime time.Time) {
	n.Hits += 1
	n.LastHitTime = hitTime
	variants := n.getVariants()
	for _, name := range names {
		variants.Set(CalBitmapPosition(name))
	}
}

// upsertNameSet 创建或命中名称集合节点（查询参数、请求头、响应头共用）。
// 集合节点每类型至多一个，其变体是键名而非取值，
// 使“参数名/头名集合”成为稳定特征、与具体取值波动解耦。
func (n *Node) upsertNameSet(ntype models.NodeType, setKey string, names []string, now time.Time) error {
	if len(names) == 0 {
		return nil
	}
	if _, _, node := n.matchChild(ntype, setKey); node == nil {
		return errors.WithStack(n.setChild(newKVNode(n, ntype, setKey, names, now)))
	} else {
		node.hitNameSet(names, now)
		return nil
	}
}

// newKVNode 创建名称集合节点。
// 同一个流量下，同一条流量可能出现多个名称，这些名称会通过位图记录。
func newKVNode(parent *Node, ntype models.NodeType, key string, values []string, now time.Time) *Node {
	variants := make(bitmap.Bitmap, 0, len(values))
	for _, value := range values {
		variants.Set(CalBitmapPosition(value))
	}
	return &Node{
		NodeMeta: newNodeMeta(ntype, models.ValueTypeString, key, parent.Depth+1, 1, variants, now),
		Parent:   parent,
		Childs:   nil,
	}
}

// getMapKey 生成节点的字典键值，格式为 "ntype:vtype:key"。
// 该键值用于在父节点的 Childs 映射中唯一标识一个子节点。
// 节点类型和值类型相同的节点会被归为同一组，从而支持合并和匹配。
func getMapKey(ntype models.NodeType, vtype models.ValueType, key string) string {
	return fmt.Sprintf("%d:%d:%s", ntype, vtype, key)
}

// getVariants 获取节点的变体位图。
// 为了减少整个 API 树上的内存占用，部分类型的节点其变体位图不会立刻创建，
// 仅在需要使用时才延迟创建。
//
// 对于新创建的变体位图，若节点的值类型为 models.ValueTypeFix，则会自动将 Key 作为值计算变体哈希并存入位图。
func (n *Node) getVariants() *bitmap.Bitmap {
	if n.Variants == nil {
		n.Variants = make(bitmap.Bitmap, 0, 1)
		if n.VType == models.ValueTypeFix {
			n.Variants.Set(CalBitmapPosition(n.Key))
		}
	}
	return &n.Variants
}

// setVariant 设置变体值，同时增加命中次数并更新最后命中时间。
//
// 对于以下类型的节点，不会实际添加变体哈希（因为它们的值是固定的）：
//   - models.NodeTypeRoot：根节点无实际值
//   - models.NodeTypeTenant：租户名固定不变
//   - models.NodeTypeEndpoint：端点值固定不变
//   - models.NodeTypeProtocol：协议标识固定不变
//   - models.NodeTypeMethod：方法值固定不变
//   - models.NodeTypeResponseStatusCode：状态码值固定不变
//   - models.NodeTypeSegment 且 VType 为 models.ValueTypeFix：固定路径段值不变
func (n *Node) setVariant(value string, hitTime time.Time) {
	n.Hits += 1
	n.LastHitTime = hitTime
	switch n.NType {
	case models.NodeTypeRoot, models.NodeTypeTenant, models.NodeTypeEndpoint, models.NodeTypeProtocol, models.NodeTypeMethod, models.NodeTypeResponseStatusCode:
		return
	case models.NodeTypeSegment:
		if n.VType == models.ValueTypeFix {
			return
		}
	}
	n.getVariants().Set(CalBitmapPosition(value))
}

// getChild 根据字典键值获取子节点。
// 为了减少节点的内存占用，Childs 属性默认为 nil，仅在有子节点时才会创建。
func (n *Node) getChild(mapKey string) *Node {
	if n.Childs == nil {
		return nil
	}
	return n.Childs[mapKey]
}

// setChild 将子节点添加到当前节点的 Childs 映射中。
// 如果已存在相同字典键值的子节点，则返回错误。
// 设置成功后会自动建立子节点到当前节点的父子引用。
func (n *Node) setChild(child *Node) error {
	mapKey := child.MapKey()
	if n.Childs == nil {
		n.Childs = make(map[string]*Node, 1)
	}
	if _, ok := n.Childs[mapKey]; !ok {
		n.Childs[mapKey] = child
		child.Parent = n
	} else {
		return errors.Newf(
			`Cannot set already exists node %s to %s`,
			mapKey,
			n.fullKeyName(),
		)
	}
	return nil
}

// deleteChild 从当前节点的 Childs 映射中删除指定子节点。
// 会验证子节点的父节点是否为当前节点，以及子节点是否存在于映射中。
// 删除成功后会清除子节点的父引用。
func (n *Node) deleteChild(child *Node) error {
	mapKey := child.MapKey()
	if n != child.Parent {
		return errors.Newf(
			`Cannot delete the child node %s because its parent node is not the current node %s`,
			mapKey,
			n.fullKeyName(),
		)
	}
	if n.Childs == nil || n.Childs[mapKey] == nil {
		return errors.Newf(
			`Cannot delete the the not exists child node %s`,
			mapKey,
		)
	}
	delete(n.Childs, mapKey)
	child.Parent = nil
	return nil
}

// matchChild 尝试在当前节点的子节点中匹配指定类型和键值的子节点。
// 根据不同的节点类型采用不同的匹配策略：
//
//   - models.NodeTypeSegment：优先尝试匹配固定值（models.ValueTypeFix）的子节点，
//     若不存在则识别 key 的值类型，查找值类型兼容的子节点
//
//   - models.NodeTypeEndpoint/models.NodeTypeTenant/models.NodeTypeProtocol/models.NodeTypeMethod/models.NodeTypeResponseStatusCode：精确匹配字典键值
//
//   - models.NodeTypeQuery/models.NodeTypeRequestHeader/models.NodeTypeResponseHeader：以 models.ValueTypeString 类型精确匹配字典键值
//
// 返回值：
//   - string: 匹配到的子节点字典键值，未匹配则为空
//   - string: 匹配到的原始值字符串，未匹配则为空
//   - *Node:  匹配到的子节点指针，未匹配则为 nil
func (n *Node) matchChild(ntype models.NodeType, key string) (string, string, *Node) {
	switch ntype {
	case models.NodeTypeSegment:
		mapKey := getMapKey(ntype, models.ValueTypeFix, key)
		if node := n.getChild(mapKey); node != nil {
			return mapKey, key, node
		}
		segmentVType := SegmentVTypeRecognize(key)
		for mapKey, node := range n.Childs {
			if node.NType != ntype {
				continue
			}
			if !VTypeInclude(node.VType, segmentVType) {
				continue
			}
			return mapKey, key, node
		}
		return "", "", nil
	case models.NodeTypeEndpoint, models.NodeTypeTenant, models.NodeTypeProtocol, models.NodeTypeMethod, models.NodeTypeResponseStatusCode:
		mapKey := getMapKey(ntype, models.ValueTypeFix, key)
		if node := n.getChild(mapKey); node == nil {
			return "", "", nil
		} else {
			return mapKey, key, node
		}
	case models.NodeTypeQuery, models.NodeTypeRequestHeader, models.NodeTypeResponseHeader:
		mapKey := getMapKey(ntype, models.ValueTypeString, key)
		if node := n.getChild(mapKey); node == nil {
			return "", "", nil
		} else {
			return mapKey, key, node
		}
	}
	return "", "", nil
}

// MapKey 返回节点的字典键值，格式为 "ntype:vtype:key"。
// 该键值用于在父节点的 Childs 映射中唯一标识一个子节点。
// 节点类型和值类型相同的节点会被归为同一组，从而支持合并和匹配。
func (n *Node) MapKey() string {
	return getMapKey(n.NType, n.VType, n.Key)
}

// fullKeyName 获取从根节点到当前节点完整路径的字典键值，
// 各节点之间用 "/" 分隔，用于日志输出和错误信息。
func (n *Node) fullKeyName() string {
	if n.Parent != nil {
		return fmt.Sprintf(`%s/%s`, n.Parent.fullKeyName(), n.MapKey())
	} else {
		return n.MapKey()
	}
}

// matchLabel 获取当前节点在 API 上的标签标识字符串。
// 需要特别注意的是，models.ValueTypeFix 值类型的节点在 API 上应该直接用 key 值表示，
// 而 MatchLabel 方法对于 models.ValueTypeFix 会返回固定的 "<fix>"，因此需要特殊处理。
func (n *Node) matchLabel() string {
	switch n.VType {
	case models.ValueTypeFix:
		return n.Key
	default:
		return MatchLabel(n.VType)
	}
}

// apiMeta 获取 API 的元信息。
// 该方法必须从方法节点（models.NodeTypeMethod）调用。
//
// 返回的 ApiMeta 包含：
//   - ID: 方法节点的唯一标识
//   - Method: HTTP 方法名（如 GET、POST）
//   - Tenant: 该 API 所属租户，取自父链上的租户节点
//   - Protocol: 该 API 所属协议，取自父链上协议节点的 Key（http1 / http2）
//   - Api: 从端点节点到方法节点的完整 API 路径，不包含租户节点与协议节点
//   - Hits: 命中次数
//   - StatusCodes: 该 API 的所有响应状态码列表
//   - CreateTime/LastHitTime: 创建和最后命中时间
//
// 租户节点只承担子树分区，不参与 API 路径模板：路径模板以端点为起点，
// 租户信息单独放在 Tenant 字段，避免同一 API 因租户不同而模板不同。
// 协议节点只承担协议隔离，同样不进入路径模板：Api 恒为「主机 + 路径模板」，
// 协议以结构化字段 Protocol 单独下发，避免模板串里出现 http1/http2 字样。
func (n *Node) apiMeta(batch uint32) (*api.HttpApiMeta, error) {
	if n.NType != models.NodeTypeMethod {
		panic("api meta must get from method node")
	}
	if n.Parent == nil {
		panic("method node's parent cannnot be null")
	}
	statusCodes := make([]uint64, 0, len(n.Childs))
	for _, node := range n.Childs {
		statusCode, err := strconv.ParseUint(node.Key, 10, 64)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		statusCodes = append(statusCodes, statusCode)
	}
	method := n.Key
	parent := n.Parent
	apiPath := ""
	tenant := ""
	protocol := ""
	for parent != nil && !parent.isRoot() {
		switch parent.NType {
		case models.NodeTypeTenant:
			tenant = parent.Key
		case models.NodeTypeProtocol:
			protocol = parent.Key
		default:
			apiPath = fmt.Sprintf(`%s/%s`, parent.matchLabel(), apiPath)
		}
		parent = parent.Parent
	}
	return &api.HttpApiMeta{
		Batch:       batch,
		Tenant:      tenant,
		Protocol:    models.Protocol(protocol),
		ID:          n.ID,
		Method:      models.HTTPMethod(method),
		Api:         apiPath,
		Hits:        n.Hits,
		StatusCodes: statusCodes,
		CreateTime:  n.CreateTime,
		LastHitTime: n.LastHitTime,
	}, nil
}

// isLeaf 判断当前节点是否为叶子节点（无子节点）。
func (n *Node) isLeaf() bool {
	return len(n.Childs) == 0
}

// isRoot 判断当前节点是否为根节点。
func (n *Node) isRoot() bool {
	return n.NType == models.NodeTypeRoot
}

// vtypeHash 获取当前节点的值类型哈希值。
// 对于非固定类型（models.ValueTypeFix 以外），哈希值即值类型的枚举值；
// 对于固定类型，取 Key 值的 MD5 哈希前两个字节，加上 V_SPEC_MAX 偏移，
// 以尽量区分固定类型和其他类型的哈希值，增强相似度计算的区分度。
func (n *Node) vtypeHash() int64 {
	if n.VType != models.ValueTypeFix {
		return int64(n.VType)
	}
	hash := md5.Sum([]byte(n.Key))
	hashValue := int64(binary.BigEndian.Uint16(hash[:2]))
	return hashValue + V_SPEC_MAX
}

// variantsCount 获取当前节点值变体的个数。
// 如果变体位图为空，则返回 1（表示至少有一个默认值）。
func (n *Node) variantsCount() int64 {
	count := n.getVariants().Count()
	if count == 0 {
		return 1
	}
	return int64(count)
}

// calChildsPopularity 递归计算当前节点及其所有子节点的热度指标。
// 热度指标 = 子节点热度特征的聚合 + depth * hits。
// 叶子节点仅重置特征，不添加任何数据。
func (n *Node) calChildsPopularity() {
	n.ChildsPopularity.Reset()
	if n.isLeaf() {
		return
	}
	for _, child := range n.Childs {
		child.calChildsPopularity()
		n.ChildsPopularity.Append(child.ChildsPopularity)
		n.ChildsPopularity.AddInt64(child.Depth * child.Hits)
	}
}

// calChildsDispersion 递归计算当前节点及其所有子节点的类型分布指标。
// 类型分布指标 = 子节点类型分布特征的聚合 + depth * (childVTypeHash * childNType) * (curVTypeHash * curNType)。
// 该指标反映了子节点的类型组成，类型分布越相似的节点，相似度越高。
func (n *Node) calChildsDispersion() {
	n.ChildsDispersion.Reset()
	if n.isLeaf() {
		return
	}
	curVTypeHash := n.vtypeHash()
	for _, child := range n.Childs {
		child.calChildsDispersion()
		childVTypeHash := child.vtypeHash()
		n.ChildsDispersion.Append(child.ChildsDispersion)
		n.ChildsDispersion.AddInt64(child.Depth * (childVTypeHash * int64(child.NType)) * (curVTypeHash * int64(n.NType)))
	}
}

// calChildsConcentration 递归计算当前节点及其所有子节点的值离散度指标。
// 值离散度指标 = 子节点值离散度特征的聚合 + depth * variantsCount。
// 该指标反映了子节点的值多样性，值分布越相似的节点，相似度越高。
func (n *Node) calChildsConcentration() {
	n.ChildsConcentration.Reset()
	if n.isLeaf() {
		return
	}
	for _, child := range n.Childs {
		child.calChildsConcentration()
		n.ChildsConcentration.Append(child.ChildsConcentration)
		n.ChildsConcentration.AddInt64(child.Depth * child.variantsCount())
	}
}

// calChildsClusterFeature 计算当前节点的全部聚类特征，
// 包括热度、类型分布和值离散度三个维度。
func (n *Node) calChildsClusterFeature() {
	n.calChildsPopularity()
	n.calChildsConcentration()
	n.calChildsDispersion()
}

// compare 比较两个节点的相似度，并根据配置判断两个节点是否相似。
//
// 比较的前提条件（任一不满足则返回 0 相似度）：
//   - other 不为 nil
//   - cfg 不为 nil
//   - 两节点的 NType 相同
//   - 两节点的 Depth 相同
//   - 两节点的 Parent 相同且不为 nil
//
// 相似度按节点类型选择口径：
//
//	归并口径（段节点）  similarity = popularity*w1 + dispersion*w2 + concentration*w3
//	匹配口径（状态码节点）similarity = structure*(w1+w3) + dispersion*w2，再乘以名称集合覆盖度
//
// 归并口径比较节点的累计聚类特征，用于把同构的固定段泛化为动态段；
// 匹配口径只取与流量数无关的结构特征（树侧是历次流量的累计、候选只有一条流量，
// 累计量不可比），名称集合的身份差异由 nameSetCoverage 承担。
// 若 similarity >= ConfidenceThreshold，则判定为相同节点。
func (n *Node) compare(other *Node, cfg *CompareSimilarityConfig) (*big.Float, bool) {
	if other == nil ||
		cfg == nil ||
		n.NType != other.NType ||
		n.Depth != other.Depth ||
		n.Parent != other.Parent ||
		n.Parent == nil {
		return big.NewFloat(0), false
	}
	var similarity *big.Float
	if n.NType == models.NodeTypeResponseStatusCode {
		similarity = matchSimilarity(n, other, cfg)
	} else {
		similarity = mergeSimilarity(n, other, cfg)
	}
	return similarity, similarity.Cmp(cfg.ConfidenceThreshold) >= 0
}

// mergeSimilarity 归并口径：比较累计聚类特征（累计 Hits 与变体数均参与），
// 用于段节点归并——把同构的固定段泛化成动态段。
func mergeSimilarity(n, other *Node, cfg *CompareSimilarityConfig) *big.Float {
	ps := n.ChildsPopularity.Compare(other.ChildsPopularity)
	ds := n.ChildsDispersion.Compare(other.ChildsDispersion)
	cs := n.ChildsConcentration.Compare(other.ChildsConcentration)
	ps.Mul(ps, cfg.PopularityWeight)
	ds.Mul(ds, cfg.DispersionWeight)
	cs.Mul(cs, cfg.ConcentrationWeight)
	ps.Add(ps, ds)
	ps.Add(ps, cs)
	return ps
}

// matchSimilarity 匹配口径：结构一致度乘以名称集合覆盖度。
//
// 匹配两侧口径天然不同——树侧是历次流量的累计（Hits、变体位图持续增长），
// 候选侧只有单条流量——累计特征会让“完全相同的流量”随学习量增加而失配，
// 因此这里只取与流量数无关的结构量：子节点深度分布（structure）与类型组合（dispersion）。
// 匹配口径下热度与集中度同源（都只能看到结构），故合并为同一项权重。
func matchSimilarity(n, other *Node, cfg *CompareSimilarityConfig) *big.Float {
	structure := n.structuralFeature().Compare(other.structuralFeature())
	dispersion := n.structuralDispersion().Compare(other.structuralDispersion())
	structure.Mul(structure, new(big.Float).Add(cfg.PopularityWeight, cfg.ConcentrationWeight))
	dispersion.Mul(dispersion, cfg.DispersionWeight)
	structure.Add(structure, dispersion)
	return structure.Mul(structure, nameSetCoverage(n, other))
}

// structuralFeature 按子节点深度分布计算结构特征（与累计 Hits、变体数无关）。
func (n *Node) structuralFeature() *ml.BirchClusterFeature {
	feature := ml.NewBirchClusterFeature()
	for _, child := range n.Childs {
		feature.AddInt64(child.Depth)
	}
	return feature
}

// structuralDispersion 按子节点类型组合计算类型分布特征（VType × NType × 父节点类型哈希）。
func (n *Node) structuralDispersion() *ml.BirchClusterFeature {
	feature := ml.NewBirchClusterFeature()
	curVTypeHash := n.vtypeHash()
	for _, child := range n.Childs {
		feature.AddInt64(child.Depth * (child.vtypeHash() * int64(child.NType)) * (curVTypeHash * int64(n.NType)))
	}
	return feature
}

// nameSetNodes 是状态码节点下三类名称集合节点的类型与固定 Key：
// 三者都以各自的键名（查询参数名、请求头名、响应头名）作为变体累计。
var nameSetNodes = []struct {
	ntype models.NodeType
	key   string
}{
	{models.NodeTypeQuery, ANY_QUERIES},
	{models.NodeTypeRequestHeader, ANY_REQ_HEADERS},
	{models.NodeTypeResponseHeader, ANY_RSP_HEADERS},
}

// nameSetCoverage 计算候选流量在已学习名称集合中的覆盖度（0~1），
// 把“参数名/头名集合身份”的差异计入相似度；只比较变体位图的交集，与取值无关。
//
// 以候选集合为分母而非 Jaccard 相似度：树侧位图是历次流量的并集，包含偶发可选名，
// 用并集作分母会让正常流量因“树里多出来的名字”被误判为不相似；
// 覆盖度只惩罚「候选出现了树里从未出现过的名字」这一真实差异。
// 两侧都为空视为一致（1 分），一侧为空一侧非空视为结构不匹配（0 分）。
func nameSetCoverage(cur, other *Node) *big.Float {
	total := new(big.Float)
	for _, item := range nameSetNodes {
		mapKey := getMapKey(item.ntype, models.ValueTypeString, item.key)
		curChild, otherChild := cur.getChild(mapKey), other.getChild(mapKey)
		total.Add(total, big.NewFloat(nameSetNodeCoverage(curChild, otherChild)))
	}
	return total.Quo(total, big.NewFloat(float64(len(nameSetNodes))))
}

// nameSetNodeCoverage 计算单个名称集合节点的覆盖度：交集置位数 / 候选置位数。
func nameSetNodeCoverage(cur, other *Node) float64 {
	curCount, otherCount := variantsCountOf(cur), variantsCountOf(other)
	switch {
	case curCount == 0 && otherCount == 0:
		return 1
	case curCount == 0 || otherCount == 0:
		return 0
	}
	inter := other.Variants.Clone(nil)
	inter.And(cur.Variants)
	return float64(inter.Count()) / float64(otherCount)
}

// variantsCountOf 返回节点变体位图的置位数，nil 节点或空位图返回 0。
// 与 variantsCount 的区别是不触发位图的惰性创建，避免比较过程修改被比较的节点。
func variantsCountOf(node *Node) int {
	if node == nil {
		return 0
	}
	return node.Variants.Count()
}

// leafFirstWalk 通过递归遍历整个 API 树，优先将叶子节点传入回调函数。
// 遍历顺序为：叶子节点 -> 中间节点 -> 根节点（后序遍历）。
// 如果回调函数返回错误，遍历会立即终止并返回该错误。
func (n *Node) leafFirstWalk(f func(*Node) error) error {
	if n.isLeaf() {
		return f(n)
	}
	for _, child := range n.Childs {
		if err := child.leafFirstWalk(f); err != nil {
			return errors.WithStack(err)
		}
	}
	return f(n)
}

// currentFirstWalk 通过递归遍历整个 API 树，优先将当前节点传入回调函数。
// 遍历顺序为：当前节点 -> 子节点（前序遍历）。
// 回调函数返回的布尔值指示是否需要跳过当前节点的子节点遍历，
// 该机制主要用于减少不必要的遍历。
func (n *Node) currentFirstWalk(f func(*Node) (bool, error)) error {
	if skipChilds, err := f(n); err != nil {
		return errors.WithStack(err)
	} else if skipChilds {
		return nil
	}
	for _, child := range n.Childs {
		if err := child.currentFirstWalk(f); err != nil {
			return errors.WithStack(err)
		}
	}
	return nil
}

// inheritChilds 让当前节点继承传入节点的所有子节点。
// 继承逻辑：
//  1. 若传入节点为叶子节点，直接跳过
//  2. 遍历传入节点的子节点：
//     a. 若当前节点有相同字典键值的子节点，则融合（递归继承孙子节点、合并 Hits 和 Variants）
//     b. 将子节点从传入节点中移除，添加到当前节点中
//  3. 重新计算当前节点的聚类特征
func (n *Node) inheritChilds(other *Node) error {
	if other.isLeaf() {
		return nil
	}
	keys := make([]string, 0, len(other.Childs))
	for key := range other.Childs {
		keys = append(keys, key)
	}
	for _, y := range keys {
		yChild := other.getChild(y)
		if xChild := n.getChild(y); xChild != nil {
			err := xChild.inheritChilds(yChild)
			if err != nil {
				return errors.WithStack(err)
			}
			if yChild.LastHitTime.After(xChild.LastHitTime) {
				xChild.LastHitTime = yChild.LastHitTime
			}
			xChild.Hits += yChild.Hits
			xChild.getVariants().Or(*yChild.getVariants())
			if err := other.deleteChild(yChild); err != nil {
				return errors.WithStack(err)
			}
		} else {
			if err := other.deleteChild(yChild); err != nil {
				return errors.WithStack(err)
			}
			if err := n.setChild(yChild); err != nil {
				return errors.WithStack(err)
			}
		}
	}
	n.calChildsClusterFeature()
	return nil
}

// inherit 使一个节点继承另一个节点。
// 这个方法的调用时机非常特殊，仅在段节点（segment）做合并时才会触发。
//
// 继承操作包括：
//   - 更新 LastHitTime（取较晚的时间）
//   - 合并 Hits
//   - 合并 Variants（位图或运算）
//   - 继承所有子节点（inheritChilds）
func (n *Node) inherit(other *Node) error {
	if other.LastHitTime.After(n.LastHitTime) {
		n.LastHitTime = other.LastHitTime
	}
	n.Hits += other.Hits
	n.getVariants().Or(*other.getVariants())
	return n.inheritChilds(other)
}

// mergeChilds 合并当前节点下的子节点，分为两个阶段：
//
// 阶段一（STAGE1）：将识别出相同特殊类型的 models.ValueTypeFix 段节点升格为动态类型。
//   - 当子节点数量达到 ChildsThreshold 时触发
//   - 对每个 models.ValueTypeFix 的段节点，使用 SegmentVTypeRecognize 识别其值类型
//   - 将相同值类型的 models.ValueTypeFix 节点分组，组内节点两两比较相似度
//   - 若组内所有相邻节点都相似，则将它们合并升格为对应的动态类型节点
//
// 阶段二（STAGE2）：两两比较子节点，将相似的段节点混合并升格。
//   - 仅处理段节点（models.NodeTypeSegment），且 Hits 需达到 HitsThreshold
//   - 对满足条件的节点两两进行相似度比较
//   - 若相似且值类型可以混合（VTypeMixin），则创建升格后的新节点继承两者
//   - 原始节点被标记为已合并，最终清理
func (n *Node) mergeChilds(cfg *CompareSimilarityConfig) error {
	if n.isLeaf() {
		return nil
	}
	now := time.Now()
	vtypeCache := make(map[string]models.ValueType, len(n.Childs))
	if uint64(len(n.Childs)) >= cfg.ChildsThreshold {
		fixed := make(map[models.ValueType][]string, 0)
		for key, child := range n.Childs {
			err := child.mergeChilds(cfg)
			if err != nil {
				return errors.WithStack(err)
			}
			if child.NType != models.NodeTypeSegment || child.VType != models.ValueTypeFix {
				continue
			}
			vtype, cached := vtypeCache[child.Key]
			if !cached {
				vtype = SegmentVTypeRecognize(child.Key)
				vtypeCache[child.Key] = vtype
			}
			if group, ok := fixed[vtype]; ok {
				fixed[vtype] = append(group, key)
			} else {
				fixed[vtype] = []string{key}
			}
		}
	STAGE1_FIX_LOOP:
		for vtype, group := range fixed {
			length := len(group)
			if uint64(length) < cfg.ChildsThreshold || length < 2 {
				continue
			}
			sort.Strings(group)
			for i := 1; i < length; i++ {
				left := n.getChild(group[i-1])
				right := n.getChild(group[i])
				if left == nil || right == nil {
					panic(fmt.Sprintf(`%s or %s key must exists in childs map`, group[i-1], group[i]))
				}
				_, ok := left.compare(right, cfg)
				if !ok {
					continue STAGE1_FIX_LOOP
				}
			}
			leader := newSegmentNode(n, vtype, "", now, 0)
			for _, key := range group {
				node := n.getChild(key)
				if err := leader.inherit(node); err != nil {
					return errors.WithStack(err)
				}
				if err := n.deleteChild(node); err != nil {
					return errors.WithStack(err)
				}
			}
			mapKey := leader.MapKey()
			if node := n.getChild(mapKey); node == nil {
				if err := n.setChild(leader); err != nil {
					return errors.WithStack(err)
				}
			} else if err := node.inherit(leader); err != nil {
				return errors.WithStack(err)
			}
		}
	}
	keys := make([]string, 0, len(n.Childs))
	for key := range n.Childs {
		keys = append(keys, key)
	}
	mergedKeys := make(map[string]any, len(n.Childs)-1)
	for x := 0; x < len(keys); x++ {
		xKey := keys[x]
		xChild := n.getChild(xKey)
		if xChild.NType != models.NodeTypeSegment ||
			uint64(xChild.Hits) < cfg.HitsThreshold {
			continue
		}
		if _, ok := mergedKeys[xKey]; ok {
			continue
		}
		xVType := xChild.VType
		if xVType == models.ValueTypeFix {
			vtype, cached := vtypeCache[xChild.Key]
			if !cached {
				vtype = SegmentVTypeRecognize(xChild.Key)
				vtypeCache[xChild.Key] = vtype
			}
			xVType = vtype
		}
		for y := x + 1; y < len(keys); y++ {
			yKey := keys[y]
			yChild := n.getChild(yKey)
			if yChild.NType != models.NodeTypeSegment ||
				uint64(yChild.Hits) < cfg.HitsThreshold {
				continue
			}
			if _, ok := mergedKeys[yKey]; ok {
				continue
			}
			if _, ok := xChild.compare(yChild, cfg); !ok {
				continue
			}
			yVType := yChild.VType
			if yVType == models.ValueTypeFix {
				vtype, cached := vtypeCache[yChild.Key]
				if !cached {
					vtype = SegmentVTypeRecognize(yChild.Key)
					vtypeCache[yChild.Key] = vtype
				}
				yVType = vtype
			}
			newVType, ok := VTypeMixin(xVType, yVType)
			if !ok {
				continue
			}
			leader := newSegmentNode(n, newVType, "", now, 0)
			if err := leader.inherit(xChild); err != nil {
				return errors.WithStack(err)
			} else if err := leader.inherit(yChild); err != nil {
				return errors.WithStack(err)
			}
			mapKey := leader.MapKey()
			if node := n.getChild(mapKey); node == nil {
				if err := n.setChild(leader); err != nil {
					return errors.WithStack(err)
				}
			} else {
				if err := node.inherit(leader); err != nil {
					return errors.WithStack(err)
				}
			}
			mergedKeys[xKey] = nil
			mergedKeys[yKey] = nil
			break
		}
	}
	for key := range mergedKeys {
		node := n.getChild(key)
		node.cleanup()
		if err := n.deleteChild(node); err != nil {
			return errors.WithStack(err)
		}
	}
	n.calChildsClusterFeature()
	return nil
}

// cleanup 递归清理节点及其子节点的引用，避免内存泄漏。
// 清理操作会将所有子节点的 Parent 引用置为 nil，并将 Childs 置为 nil。
func (n *Node) cleanup() {
	for _, child := range n.Childs {
		child.cleanup()
		child.Parent = nil
	}
	n.Childs = nil
}

// clearChildTimeout 清除所有过期的子节点。
// 一个子节点被视为过期需要同时满足：
//   - Hits 低于 ClearHitsThreshold
//   - LastHitTime 加上 ClearTimeout 超时时间早于当前时间
//
// 清理操作会递归地对非过期子节点执行，确保整棵树的过期节点都被清除。
func (n *Node) clearChildTimeout(cfg *CompareSimilarityConfig) error {
	if n.isLeaf() {
		return nil
	}
	deleteKeys := make([]string, 0)
	for key, child := range n.Childs {
		if child.Hits < int64(cfg.ClearHitsThreshold) && child.LastHitTime.Add(cfg.ClearTimeout).Before(time.Now()) {
			deleteKeys = append(deleteKeys, key)
			continue
		}
		if err := child.clearChildTimeout(cfg); err != nil {
			return errors.WithStack(err)
		}
	}
	for _, key := range deleteKeys {
		child := n.Childs[key]
		child.cleanup()
		child.Parent = nil
		delete(n.Childs, key)
	}
	return nil
}

// merge 开始归并节点，必须从根节点调用。
// 内部会调用 mergeChilds 递归地合并整棵树的子节点。
// 若调用节点不是根节点，会触发 panic。
func (n *Node) merge(cfg *CompareSimilarityConfig) error {
	if !n.isRoot() {
		panic("must start merge from ROOT node")
	}
	return n.mergeChilds(cfg)
}
