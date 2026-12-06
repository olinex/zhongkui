package recognizer

import (
	"math/big"
	"sync/atomic"

	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Snapshot 是一份不可变的 API 树快照，由识别方原子读取、刷新方整体替换。
// 持有者约定：快照一旦发布不再被修改，刷新必须构造新的树后整体替换，
// 从而让匹配路径无锁读取，且不会观察到半更新的树。
type Snapshot struct {
	// Tree API 树实例，发布后只读
	Tree *apithttp.Tree
	// Batch 该树对应的批次号，与 http_api_nodes / http_api_meta 的 batch 列一致
	Batch uint32
}

// Result 是一条流量的 API 识别结果。
// 未识别时 ApiID/Api 为零值、Confidence 为 0，但 Batch 仍记录
// 本次识别所依据的快照批次，便于排查“为何未识别”。
// 识别到的 API 方法与流量自身的 Method 恒等，不再单独返回。
type Result struct {
	// ApiID 识别到的 API 方法节点唯一标识
	ApiID serializer.HexUUID
	// Api 识别到的 API 路径模板（含端点）
	Api string
	// Confidence 识别置信度（0~1）
	Confidence float64
	// Batch 本次识别所依据的 API 树批次
	Batch uint32
}

// Recognizer 持有当前 API 树快照，并把 HTTP 流量匹配到树中已有的 API。
// 匹配路径只读取快照，不加锁；快照由 SnapshotRefresher 原子替换。
type Recognizer struct {
	// similarity 相似度比较配置，构造后不再修改
	similarity *apithttp.CompareSimilarityConfig
	// snapshot 当前 API 树快照，nil 表示尚未加载任何树
	snapshot atomic.Pointer[Snapshot]
}

// New 按配置创建 API 识别器。
func New(cfg *Config) *Recognizer {
	return &Recognizer{
		similarity: cfg.Similarity(),
	}
}

// Replace 原子替换当前快照。
// 传入 nil 表示清空快照（后续匹配一律返回未识别结果）。
func (r *Recognizer) Replace(snapshot *Snapshot) {
	r.snapshot.Store(snapshot)
}

// Current 返回当前快照，未加载时返回 nil。
func (r *Recognizer) Current() *Snapshot {
	return r.snapshot.Load()
}

// Match 把一条 HTTP 流量匹配到当前快照中的 API。
// 快照未加载、流量字段不足、树中无匹配或相似度低于阈值时返回未识别结果
// （Batch 仍为快照批次）；仅当流量无法转换为引擎输入时返回错误。
// 无租户的流量无法归因到任何租户子树，直接返回未识别结果而不报错，
// 避免流水线对数据规范问题逐条告警。
func (r *Recognizer) Match(transport *network.HttpTransport) (Result, error) {
	snapshot := r.snapshot.Load()
	if snapshot == nil || snapshot.Tree == nil {
		return Result{}, nil
	}
	result := Result{Batch: snapshot.Batch}
	if transport.RspStatusCode == 0 {
		// 无响应状态码的流量无法参与状态码层匹配，直接视为未识别
		return result, nil
	}
	if !TenantValid(transport.Tenant) {
		// 无租户的流量无法参与租户层匹配，直接视为未识别
		return result, nil
	}
	tran, err := ToTransport(transport)
	if err != nil {
		return result, err
	}
	meta, similarity, same, err := snapshot.Tree.MatchTransport(tran, r.similarity)
	if err != nil {
		return result, err
	}
	if meta == nil || !same {
		return result, nil
	}
	result.ApiID = meta.ID
	result.Api = meta.Api
	result.Confidence = bigFloatToFloat64(similarity)
	return result, nil
}

// bigFloatToFloat64 把相似度转换为 float64，nil 时返回 0。
func bigFloatToFloat64(value *big.Float) float64 {
	if value == nil {
		return 0
	}
	f, _ := value.Float64()
	return f
}
