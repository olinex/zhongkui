// Package apitree 提供了 HTTP API 树结构的构建与分析功能。
// 本文件定义了 API 树的顶层结构（Tree）及其全部方法，包括：
//   - 从通道构建 API 树
//   - 批量追加 HTTP 流量数据
//   - 匹配流量到已有 API
//   - 遍历生成节点和 API 元信息
//   - 导出到 ClickHouse 历史批次与 PostgreSQL head 快照
//
// API 树的层级结构为：
//
//	根节点(ROOT) -> 租户节点(TENANT) -> 端点节点(ENDPOINT) -> 段节点(SEGMENT) -> 协议节点(PROTOCOL)
//	-> 方法节点(METHOD) -> 状态码节点(STATUS_CODE)
//
// 状态码节点之下是三类名称集合节点：URL 查询参数名(QUERY)、请求头名(REQ_HEADER)、响应头名(RSP_HEADER)。
// 协议节点把协议并入 API 身份：同一路径模板在 HTTP/1.x 与 HTTP/2 下各自成为独立 API。
// 租户节点是根节点下的一级分区：每个租户拥有并只访问自己的子树，
// 任意一层匹配失败即视为未识别，不跨租户回退。
//
// API 树的核心能力：
//  1. 随着流量的不断积累自行成长，归纳出更加精准的 API
//  2. 为每一条 HTTP 流量赋予其所归属的 API 模板字符串和置信度
//  3. 树结构可导入/导出：head 快照持久化到 PostgreSQL，历史批次写入 ClickHouse
//  4. TODO：用户可反馈节点归纳是否正确，强制排除或锁定某个 API，避免自动归纳导致的 API 丢失和噪音再现
package http

import (
	"context"
	"math/big"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// convertBatch 将时间转换为小时批次号。
// 批次号取 Unix 小时数，与 http_api_meta / http_api_nodes 表的
// TTL 表达式 toDateTime(batch * 3600) 保持一致，便于按批次过期清理；
// 该编码可逆（见 convertBatchToTime），保证从数据库加载的树能还原批次。
func convertBatch(now time.Time) uint32 {
	return uint32(now.Unix() / 3600)
}

// convertBatchToTime 将小时批次号还原为批次起始时间（UTC，整点）。
func convertBatchToTime(batch uint32) time.Time {
	return time.Unix(int64(batch)*3600, 0).UTC()
}

// BatchOf 返回给定时间所属的小时批次号。
// 与树的批次号编码一致，供调用方按时间定位批次（如按触发时刻确定学习目标批次）。
func BatchOf(now time.Time) uint32 {
	return convertBatch(now)
}

// BatchTime 返回批次号对应的批次起始时间（UTC 整点）。
func BatchTime(batch uint32) time.Time {
	return convertBatchToTime(batch)
}

// Tree 是 HTTP API 识别树的最顶层容器结构。
// 它持有一棵以 Node 为节点的树，用于组织、归纳和匹配 HTTP 流量数据。
//
// Tree 提供了以下核心能力：
//   - 构建与还原：通过 NewTree 创建空树，或通过 NewFromChan 从数据库中还原已有树
//   - 流量学习：通过 AppendTransports 批量追加流量数据，树会自动归纳和合并相似节点
//   - 流量匹配：通过 MatchTransport 将单条流量匹配到树中已有的 API，返回相似度和置信度
//   - 数据导出：通过 GenerateNode 和 GenerateApiMeta 遍历树的所有节点或 API 元信息
type Tree struct {
	// batch 是当前树数据所属的批次时间，批次号由该时间按小时精度换算而来。
	batch time.Time
	// root 是 API 树的根节点，是整棵树的入口。
	// 根节点的类型为 models.NodeTypeRoot，深度为 0，无父节点。
	root *Node
}

// NewTree 创建并返回一棵空的 API 树。
// 树仅包含一个新创建的根节点，根节点的创建时间为传入的当前时间；
// 租户节点及其下游节点由后续追加的流量按租户逐个创建。
//
// 返回值：
//   - *Tree: 新创建的 API 树实例
func NewTree(now time.Time) *Tree {
	return &Tree{
		batch: now,
		root:  newRootNode(now),
	}
}

// NewFromChan 从通道中按序读取节点元数据，重建 API 树。
// 该方法用于从数据库（PostgreSQL head 快照）中还原之前持久化的 API 树。
//
// 通道必须按照树的中序遍历顺序返回节点的元数据（NodeMeta），
// 即先返回父节点，再返回子节点，同层节点按任意顺序返回。
// 重建算法基于每个节点的 Depth 字段来确定父子关系：
//   - 如果当前节点的深度等于前一节点深度+1，则当前节点是前一节点的子节点
//   - 如果当前节点的深度小于等于前一节点深度，则向上回溯到正确深度的祖先节点
//   - 如果当前节点的深度比前一节点深度大超过1（跳级），则返回错误
//
// 租户节点与其它节点一样按 Depth 还原，因此快照往返后租户分区保持不变。
//
// 参数：
//   - c: 按中序遍历顺序返回节点元数据的只读通道
//
// 返回值：
//   - *Tree: 从通道数据重建的 API 树实例
//   - error: 当通道中的节点深度关系不合法时返回错误
func NewFromChan(c <-chan NodeMeta) (*Tree, error) {
	rootNode := &Node{
		NodeMeta: <-c,
	}
	prevNode := rootNode
	for meta := range c {
		currentNode := &Node{NodeMeta: meta}
		if step := prevNode.Depth - meta.Depth; step >= 0 {
			for i := 0; int64(i) <= step; i++ {
				prevNode = prevNode.Parent
			}
		} else if step < -1 {
			return nil, errors.Newf(
				`current node %s must be the child of node %s`,
				currentNode.ID.String(),
				prevNode.ID.String(),
			)
		}
		prevNode.setChild(currentNode)
		prevNode = currentNode
	}
	return &Tree{
		root: rootNode,
	}, nil
}

// Batch 返回当前树数据所属的批次号。
// 批次号由树内部的批次时间按小时精度换算得到（年*1000+月 -> *100+日 -> *100+时），
// 用于标识树数据在数据库中的存储批次，每次 Handle 后会推进到下一个批次。
//
// 返回值：
//   - uint32: 当前树的批次号
func (t *Tree) Batch() uint32 {
	return convertBatch(t.batch)
}

// Merge 立即执行一次全树归并，并刷新各节点的聚类特征。
// AppendTransports 只在累计到 AppendMergeInterval 条流量时归并，
// 学习流程在追加结束后需调用本方法，确保导出的节点携带最新聚类特征
// （匹配时的相似度判定依赖这些特征）。
func (t *Tree) Merge(cfg *CompareSimilarityConfig) error {
	if cfg == nil {
		return errors.New("compare similarity config cannot be nil")
	}
	return t.root.merge(cfg)
}

// matchTransport 尝试通过流量数据匹配 API 树中已有的节点。
// 该方法只能通过根节点调用。
//
// 匹配流程：
//  1. 在根节点的子节点中按流量租户匹配租户节点，未命中即视为未识别，不回退到其它租户
//  2. 从 URL 提取端点（endpoint），在租户节点的子节点中匹配端点节点
//  3. 将 URL Path 按斜杠分隔为段，逐段匹配段节点
//  4. 在段节点下按流量协议匹配协议节点，未命中即视为未识别，不跨协议回退
//  5. 匹配 HTTP 方法节点
//  6. 匹配响应状态码节点
//  7. 从状态码节点开始，创建一个完整的输入节点，计算其聚类特征，
//     与树中已有的状态码节点进行相似度比较
//
// 租户为空的流量无法归因到任何租户子树，直接返回零值。
//
// 返回值：
//   - node:       匹配到的状态码节点
//   - similarity: 相似度分数（0~1 之间的浮点数）
//   - same:       是否判定为相同 API
//   - err:        错误信息
func (t *Tree) matchTransport(tran *Transport, cfg *CompareSimilarityConfig) (node *Node, similarity *big.Float, same bool, err error) {
	if tran.Tenant == "" {
		return
	}
	var endpoint string
	endpoint, err = ExtractHttpEndpoint(tran.UrlParsed)
	if err != nil {
		return
	}
	prevNode := t.root
	if _, _, currentNode := prevNode.matchChild(models.NodeTypeTenant, tran.Tenant); currentNode == nil {
		return
	} else {
		prevNode = currentNode
	}
	if _, _, currentNode := prevNode.matchChild(models.NodeTypeEndpoint, endpoint); currentNode == nil {
		return
	} else {
		prevNode = currentNode
	}
	if purePath := strings.Trim(tran.UrlParsed.Path, "/"); purePath != "" {
		segments := strings.SplitSeq(purePath, "/")
		for segment := range segments {
			if _, _, currentNode := prevNode.matchChild(models.NodeTypeSegment, segment); currentNode == nil {
				return
			} else {
				prevNode = currentNode
			}
		}
	}
	if _, _, currentNode := prevNode.matchChild(models.NodeTypeProtocol, string(tran.protocolKey())); currentNode == nil {
		return
	} else {
		prevNode = currentNode
	}
	if _, _, currentNode := prevNode.matchChild(models.NodeTypeMethod, string(tran.Method)); currentNode == nil {
		return
	} else {
		prevNode = currentNode
	}
	if _, _, currentNode := prevNode.matchChild(models.NodeTypeResponseStatusCode, strconv.FormatUint(tran.StatusCode, 10)); currentNode == nil {
		return
	} else {
		var inputStatusCodeNode *Node
		inputStatusCodeNode, err = newFullRspStatusCodeNode(
			prevNode,
			tran.StatusCode,
			time.Now(),
			paramNames(tran.UrlParsed.Query()),
			tran.ReqHeaderNames,
			tran.RspHeaderNames,
		)
		if err != nil {
			return
		}
		// 状态码节点走匹配口径（结构 + 名称集合覆盖度），不读取累计聚类特征，
		// 因此既不修改快照树，也不依赖 merge 是否已经跑过。
		similarity, same = currentNode.compare(inputStatusCodeNode, cfg)
		node = currentNode
		return
	}
}

// MatchTransport 尝试将一条 HTTP 流量匹配到 API 树中已有的 API。
//
// 匹配流程：
//  1. 从根节点出发，按租户 -> 端点 -> 路径段 -> 协议 -> HTTP 方法 -> 状态码的层级逐级匹配
//  2. 如果在任意层级匹配失败（含租户不在树中、树中无对应协议子树），返回的 meta 为 nil，similarity 为 0，same 为 false
//  3. 如果在状态码层级匹配成功，会基于当前流量构建一个完整的状态码子树，
//     计算其与树中已有状态码节点的加权相似度
//
// 返回值：
//   - meta:       匹配到的 API 元信息（包含 API 路径模板、方法、状态码等），匹配失败时为 nil
//   - similarity: 相似度分数（0~1 之间的 big.Float），值越大表示匹配度越高
//   - same:       是否判定为相同 API（相似度 >= 置信度阈值时为 true）
//   - err:        错误信息
func (t *Tree) MatchTransport(tran *Transport, cfg *CompareSimilarityConfig) (meta *api.HttpApiMeta, similarity *big.Float, same bool, err error) {
	var node *Node
	node, similarity, same, err = t.matchTransport(
		tran,
		cfg,
	)
	if err != nil {
		return
	}
	if node == nil {
		return
	}
	meta, err = node.Parent.apiMeta(t.Batch())
	return
}

// appendTransport 将流量数据添加至 API 树内。
// 该方法只能通过根节点调用。
//
// 添加流程：
//  1. 匹配或创建租户节点
//  2. 提取端点，在租户节点下匹配或创建端点节点
//  3. 逐段匹配或创建段节点
//  4. 在最后一段下匹配或创建协议节点（路径为空时挂在端点节点下）
//  5. 匹配或创建方法节点
//  6. 匹配或创建状态码节点
//  7. 匹配或创建查询参数名集合节点
//  8. 匹配或创建请求头名集合节点
//  9. 匹配或创建响应头名集合节点
//
// 租户为空的流量不符合数据规范，直接跳过、不创建任何节点（包括租户节点）。
//
// 状态码节点下的参数类子节点只有名称集合节点：变体是参数名/头名，
// 不引入具体取值，避免取值波动污染相似度特征。
//
// 对于已存在的节点，会调用 setVariant 更新命中信息和变体位图。
func (t *Tree) appendTransport(tran *Transport) error {
	if tran.Tenant == "" {
		return nil
	}
	endpoint, err := ExtractHttpEndpoint(tran.UrlParsed)
	if err != nil {
		return errors.WithStack(err)
	}
	prevNode := t.root
	if _, rawStr, node := prevNode.matchChild(models.NodeTypeTenant, tran.Tenant); node == nil {
		tenantNode := newTenantNode(prevNode, tran.Tenant, tran.ReqTime)
		if err := prevNode.setChild(tenantNode); err != nil {
			return errors.WithStack(err)
		}
		prevNode = tenantNode
	} else {
		node.setVariant(rawStr, tran.ReqTime)
		prevNode = node
	}
	if _, rawStr, node := prevNode.matchChild(models.NodeTypeEndpoint, endpoint); node == nil {
		endpointNode := newEndpointNode(prevNode, endpoint, tran.ReqTime)
		if err := prevNode.setChild(endpointNode); err != nil {
			return errors.WithStack(err)
		}
		prevNode = endpointNode
	} else {
		node.setVariant(rawStr, tran.ReqTime)
		prevNode = node
	}
	if purePath := strings.Trim(tran.UrlParsed.Path, "/"); purePath != "" {
		segments := strings.SplitSeq(purePath, "/")
		for segment := range segments {
			if _, rawStr, node := prevNode.matchChild(models.NodeTypeSegment, segment); node == nil {
				segmentNode := newSegmentNode(prevNode, models.ValueTypeFix, segment, tran.ReqTime, 1)
				if err := prevNode.setChild(segmentNode); err != nil {
					return errors.WithStack(err)
				}
				prevNode = segmentNode
			} else {
				node.setVariant(rawStr, tran.ReqTime)
				prevNode = node
			}
		}
	}
	if _, rawStr, node := prevNode.matchChild(models.NodeTypeProtocol, string(tran.protocolKey())); node == nil {
		protocolNode := newProtocolNode(prevNode, tran.protocolKey(), tran.ReqTime)
		if err := prevNode.setChild(protocolNode); err != nil {
			return errors.WithStack(err)
		}
		prevNode = protocolNode
	} else {
		node.setVariant(rawStr, tran.ReqTime)
		prevNode = node
	}
	if _, rawStr, node := prevNode.matchChild(models.NodeTypeMethod, string(tran.Method)); node == nil {
		methodNode := newMethodNode(prevNode, tran.Method, tran.ReqTime)
		if err := prevNode.setChild(methodNode); err != nil {
			return errors.WithStack(err)
		}
		prevNode = methodNode
	} else {
		node.setVariant(rawStr, tran.ReqTime)
		prevNode = node
	}
	if _, rawStr, node := prevNode.matchChild(models.NodeTypeResponseStatusCode, strconv.FormatUint(tran.StatusCode, 10)); node == nil {
		statusCodeNode := newRspStatusCodeNode(prevNode, tran.StatusCode, tran.ReqTime)
		if err := prevNode.setChild(statusCodeNode); err != nil {
			return errors.WithStack(err)
		}
		prevNode = statusCodeNode
	} else {
		node.setVariant(rawStr, tran.ReqTime)
		prevNode = node
	}
	if err := prevNode.upsertNameSet(models.NodeTypeQuery, ANY_QUERIES, paramNames(tran.UrlParsed.Query()), tran.ReqTime); err != nil {
		return errors.WithStack(err)
	}
	if err := prevNode.upsertNameSet(models.NodeTypeRequestHeader, ANY_REQ_HEADERS, tran.ReqHeaderNames, tran.ReqTime); err != nil {
		return errors.WithStack(err)
	}
	if err := prevNode.upsertNameSet(models.NodeTypeResponseHeader, ANY_RSP_HEADERS, tran.RspHeaderNames, tran.ReqTime); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// AppendTransports 从通道中批量读取 HTTP 流量数据并追加到 API 树中。
// 每条流量会被添加到其租户子树中对应的节点路径上，若节点不存在则自动创建；
// 租户为空的流量直接跳过，不建任何节点。
//
// 在追加过程中，方法会：
//  1. 先调用 clearChildTimeout 清除超过超时时间且命中次数低于阈值的过期节点，
//     避免嗅探流量不断创建新节点导致树无限膨胀
//  2. 每处理 AppendMergeInterval 条流量后，触发一次 merge 操作，
//     将相似的段节点合并，归纳出更加精准的 API 路径模板
//
// 参数：
//   - c:   提供流量数据的只读通道
//   - cfg: 相似度比较配置，控制合并行为和清理策略
//
// 返回值：
//   - error: 追加过程中遇到的任何错误
func (t *Tree) AppendTransports(c <-chan *Transport, cfg *CompareSimilarityConfig) error {
	var interval uint64 = 0
	if err := t.root.clearChildTimeout(cfg); err != nil {
		return errors.WithStack(err)
	}
	for tran := range c {
		interval += 1
		if interval > cfg.AppendMergeInterval {
			interval = 0
			if err := t.root.merge(cfg); err != nil {
				return errors.WithStack(err)
			}
		}
		if err := t.appendTransport(tran); err != nil {
			return errors.WithStack(err)
		}
	}
	return nil
}

// GenerateNode 遍历 API 树的所有节点并通过通道输出。
// 节点按照 currentFirstWalk（当前节点优先）的顺序生成，
// 即先输出父节点，再输出子节点。
//
// 该方法通常用于将 API 树的节点数据持久化到数据库（如 ClickHouse）。
// 调用方负责在读取完毕后关闭通道。
//
// 参数：
//   - c: 用于输出节点的只写通道
//
// 返回值：
//   - error: 遍历过程中遇到的任何错误
func (t *Tree) GenerateNode(c chan<- *Node) error {
	return t.root.currentFirstWalk(func(n *Node) (bool, error) {
		c <- n
		return false, nil
	})
}

// GenerateApiMeta 遍历 API 树中所有方法节点，生成 API 元信息并通过通道输出。
// 只有类型为 models.NodeTypeMethod 的节点才会生成 ApiMeta，因为每个方法节点对应一个独立的 API。
//
// 输出的 ApiMeta 包含：
//   - ID: 方法节点的唯一标识
//   - Method: HTTP 方法名（如 GET、POST）
//   - Tenant: 该 API 所属租户
//   - Protocol: 该 API 所属协议（http1 / http2）
//   - Api: 完整的 API 路径模板（如 "/api/<int>/users"），不包含租户段与协议段
//   - Hits: 命中次数
//   - StatusCodes: 该 API 的所有响应状态码列表
//   - CreateTime/LastHitTime: 创建和最后命中时间
//
// 方法在遍历完成后会自动关闭通道。
//
// 参数：
//   - c: 用于输出 API 元信息的只写通道
//
// 返回值：
//   - error: 遍历过程中遇到的任何错误
func (t *Tree) GenerateApiMeta(c chan<- *api.HttpApiMeta) error {
	defer close(c)
	batch := t.Batch()
	return t.root.currentFirstWalk(func(n *Node) (bool, error) {
		if n.NType != models.NodeTypeMethod {
			return false, nil
		}
		meta, err := n.apiMeta(batch)
		if err != nil {
			return true, errors.WithStack(err)
		}
		c <- meta
		return true, nil
	})
}

// SetBatch 将树的批次时间设置为给定时间。
// 批次号由该时间按小时换算，用于把一次学习结果显式落到目标批次
// （如加载上一批次树后，把本次追加学习的结果写回下一批次）。
func (t *Tree) SetBatch(now time.Time) {
	t.batch = now
}

// DumpApiMeta 将 API 树中所有 API 元信息批量导出到历史批次表 http_api_meta。
// 该表仍位于 ClickHouse raw 库，按 batch 分区并在 24 小时后过期。
//
// 参数：
//   - ctx: 上下文，用于控制导出过程的取消与超时
//   - db: 目标数据库连接（raw 库）
//   - batchSize: 每批写入的数据条数
//
// 返回值：
//   - total: 成功导出的元信息总条数
//   - err: 遍历或写入过程中遇到的任何错误
func (t *Tree) DumpApiMeta(ctx context.Context, db *database.DB, batchSize int) (total uint32, err error) {
	table := (&api.HttpApiMeta{}).TableName()
	return dumpMetas(t, ctx, db, table, batchSize, func(meta *api.HttpApiMeta) *api.HttpApiMeta {
		return meta
	})
}

// DumpApiNode 将 API 树中所有节点批量导出到历史批次表 http_api_nodes。
// 该表仍位于 ClickHouse raw 库，批次号、父节点标识与序号都会随节点一并持久化，
// 供按批次追溯与审计；重建树只读取 head 快照表。
//
// 参数：
//   - ctx: 上下文，用于控制导出过程的取消与超时
//   - db: 目标数据库连接（raw 库）
//   - batchSize: 每批写入的数据条数
//
// 返回值：
//   - total: 成功导出的节点总条数
//   - err: 遍历或写入过程中遇到的任何错误
func (t *Tree) DumpApiNode(ctx context.Context, db *database.DB, batchSize int) (total uint32, err error) {
	table := (&api.HttpApiNode{}).TableName()
	return dumpNodes(t, ctx, db, table, batchSize, func(node *Node, sequence uint32) *api.HttpApiNode {
		return &api.HttpApiNode{
			Batch:                        t.Batch(),
			ID:                           node.ID,
			Parent:                       parentID(node),
			Sequence:                     sequence,
			NType:                        node.NType,
			VType:                        node.VType,
			Key:                          node.Key,
			Depth:                        node.Depth,
			Hits:                         node.Hits,
			Variants:                     string(node.Variants.ToBytes()),
			CreateTime:                   node.CreateTime,
			LastHitTime:                  node.LastHitTime,
			ChildsPopularityN:            node.ChildsPopularity.N.String(),
			ChildsPopularityLineSum:      node.ChildsPopularity.LineSum.String(),
			ChildsPopularitySquareSum:    node.ChildsPopularity.SquareSum.String(),
			ChildsDispersionN:            node.ChildsDispersion.N.String(),
			ChildsDispersionLineSum:      node.ChildsDispersion.LineSum.String(),
			ChildsDispersionSquareSum:    node.ChildsDispersion.SquareSum.String(),
			ChildsConcentrationN:         node.ChildsConcentration.N.String(),
			ChildsConcentrationLineSum:   node.ChildsConcentration.LineSum.String(),
			ChildsConcentrationSquareSum: node.ChildsConcentration.SquareSum.String(),
		}
	})
}

// DumpHead 通过 staging 表把整棵树原子替换为 head 快照。
//
// 流程分两个阶段：
//  1. 清空 staging（没有读者，TRUNCATE 不会阻塞前端），把节点与元信息完整写入 staging；
//  2. 用一个只含 ALTER TABLE RENAME 的短事务交换 staging 与 head 的表名。
//
// 第一阶段失败只会留下 staging 的半成品（下次写入前会再次清空），head 不受影响；
// 第二阶段是纯元数据操作，读者最多被阻塞毫秒级，DDL 事务回滚不会留下半交换状态。
// 交换后 staging 中保存的是上一份快照，立即清空以释放磁盘，因此不会产生 dead tuple 碎片。
// head 表不设 TTL，是停机恢复时重建 API 树的唯一权威来源。
//
// 参数：
//   - ctx: 上下文，用于控制导出过程的取消与超时
//   - db: 目标数据库连接（core 库）
//   - batchSize: 每批写入的数据条数
//
// 返回值：
//   - nodes: 写入快照的节点总条数
//   - metas: 写入快照的 API 元信息总条数
//   - err: 写入 staging 或交换表名时遇到的任何错误
func (t *Tree) DumpHead(ctx context.Context, db *database.DB, batchSize int) (nodes uint32, metas uint32, err error) {
	nodesHead := (&api.HttpApiNodeHead{}).TableName()
	nodesStaging := (&api.HttpApiNodeHeadStaging{}).TableName()
	metasHead := (&api.HttpApiMetaHead{}).TableName()
	metasStaging := (&api.HttpApiMetaHeadStaging{}).TableName()

	// 阶段一：清空 staging 并写入完整快照。staging 没有读者，清空它不会影响前端。
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := truncateTables(tx, nodesStaging, metasStaging); err != nil {
			return err
		}
		// tenantByDepth 记录前序遍历中「当前路径」每个深度所属的租户。
		// dumpNodes 按前序顺序调用 buildNode，父节点一定先于子节点处理，故子节点可直接
		// 继承 depth-1 的租户；同一深度的兄弟子树会覆盖该值，O(1) 即可得到每行租户，
		// 无需额外遍历或全量映射。
		tenantByDepth := make(map[int64]string)
		buildNode := func(node *Node, sequence uint32) *api.HttpApiNodeHead {
			tenant := ""
			switch node.NType {
			case models.NodeTypeRoot:
				// 根节点不属于任何租户
			case models.NodeTypeTenant:
				tenant = node.Key
			default:
				tenant = tenantByDepth[node.Depth-1]
			}
			tenantByDepth[node.Depth] = tenant

			// 空位图的 ToBytes 返回 nil，BYTEA NOT NULL 不接受 NULL，显式转为空切片
			variants := node.Variants.ToBytes()
			if variants == nil {
				variants = []byte{}
			}
			return &api.HttpApiNodeHead{
				Batch:                        t.Batch(),
				Tenant:                       tenant,
				ID:                           node.ID,
				Parent:                       parentID(node),
				Sequence:                     sequence,
				NType:                        node.NType,
				VType:                        node.VType,
				Key:                          node.Key,
				Depth:                        node.Depth,
				ChildsCount:                  int64(len(node.Childs)),
				Hits:                         node.Hits,
				Variants:                     variants,
				CreateTime:                   node.CreateTime,
				LastHitTime:                  node.LastHitTime,
				ChildsPopularityN:            node.ChildsPopularity.N.String(),
				ChildsPopularityLineSum:      node.ChildsPopularity.LineSum.String(),
				ChildsPopularitySquareSum:    node.ChildsPopularity.SquareSum.String(),
				ChildsDispersionN:            node.ChildsDispersion.N.String(),
				ChildsDispersionLineSum:      node.ChildsDispersion.LineSum.String(),
				ChildsDispersionSquareSum:    node.ChildsDispersion.SquareSum.String(),
				ChildsConcentrationN:         node.ChildsConcentration.N.String(),
				ChildsConcentrationLineSum:   node.ChildsConcentration.LineSum.String(),
				ChildsConcentrationSquareSum: node.ChildsConcentration.SquareSum.String(),
			}
		}
		if nodes, err = dumpNodes(t, ctx, tx, nodesStaging, batchSize, buildNode); err != nil {
			return err
		}

		buildMeta := func(meta *api.HttpApiMeta) *api.HttpApiMetaHead {
			statusCodes := make([]int64, len(meta.StatusCodes))
			for i, code := range meta.StatusCodes {
				statusCodes[i] = int64(code)
			}
			return &api.HttpApiMetaHead{
				Batch:       meta.Batch,
				Tenant:      meta.Tenant,
				Protocol:    meta.Protocol,
				ID:          meta.ID,
				Method:      meta.Method,
				Api:         meta.Api,
				Hits:        meta.Hits,
				StatusCodes: statusCodes,
				CreateTime:  meta.CreateTime,
				LastHitTime: meta.LastHitTime,
			}
		}
		if metas, err = dumpMetas(t, ctx, tx, metasStaging, batchSize, buildMeta); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	// 阶段二：只含表名重命名的短事务，是 head 的原子提交点。
	if err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := swapTables(tx, nodesHead, nodesStaging); err != nil {
			return err
		}
		return swapTables(tx, metasHead, metasStaging)
	}); err != nil {
		return 0, 0, err
	}

	// 交换后 staging 中是上一份快照；清空释放磁盘，失败不影响 head 正确性。
	_ = truncateTables(db, nodesStaging, metasStaging)
	return nodes, metas, nil
}
