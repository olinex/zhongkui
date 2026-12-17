package recognizer

import (
	"context"
	"math/big"
	"sync/atomic"
	"time"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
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
// 识别到的 API 方法与流量自身的 Method 恒等，故不单独返回。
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

// Match 把一条流量的最小输入匹配到当前快照中的 API。
// 输入由 h1 / h2 各自的适配函数（HTTP1Input / HTTP2Input）构造，
// 协议是 API 身份的一部分，树中无对应协议子树即视为未识别，不跨协议回退。
// 快照未加载、流量字段不足、树中无匹配或相似度低于阈值时返回未识别结果
// （Batch 仍为快照批次）；仅当流量无法转换为引擎输入时返回错误。
// 埋点口径：快照缺失与无响应状态码不构成受检单元，只记 skips{no_snapshot|no_status_code}；
// 其余情况每个受检单元记一次 evaluations（命中/未命中/出错）与一次耗时，
// 命中时另记 findings、api.matches（按 API 标识）与 api.similarity（相似度分布）。
// 租户与协议取自入参（识别路径无 ctx，租户不会从上下文回退）。
func (r *Recognizer) Match(input Input) (Result, error) {
	start := time.Now()
	ctx := context.Background()
	ev := metrics.APIEvent{
		Event:    metrics.Event{Tenant: input.Tenant, Domain: models.IdentificationDomainAPI, Stage: metrics.StageRecognize},
		Protocol: input.Protocol,
	}
	// evaluated 标记本次是否构成受检单元：跳过不计入耗时样本
	evaluated := false
	defer func() {
		if !evaluated {
			return
		}
		metrics.Duration(ctx, ev, time.Since(start))
	}()

	snapshot := r.snapshot.Load()
	if snapshot == nil || snapshot.Tree == nil {
		metrics.Skips(ctx, ev, metrics.SkipNoSnapshot)
		return Result{}, nil
	}
	result := Result{Batch: snapshot.Batch}
	if input.StatusCode == 0 {
		// 无响应状态码的流量无法参与状态码层匹配，直接视为未识别
		metrics.Skips(ctx, ev, metrics.SkipNoStatusCode)
		return result, nil
	}
	tran, err := ToTransport(input)
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return result, err
	}
	meta, similarity, same, err := snapshot.Tree.MatchTransport(tran, r.similarity)
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return result, err
	}
	evaluated = true
	if meta == nil || !same {
		miss := ev
		miss.Outcome = metrics.OutcomeMiss
		metrics.Evaluations(ctx, miss)
		return result, nil
	}
	result.ApiID = meta.ID
	result.Api = meta.Api
	result.Confidence = bigFloatToFloat64(similarity)
	hit := ev
	hit.Outcome = metrics.OutcomeHit
	metrics.Evaluations(ctx, hit)
	metrics.Findings(ctx, hit, 1)
	metrics.APISimilarity(ctx, hit, result.Confidence)
	metrics.APIMatches(ctx, hit, result.ApiID.String())
	return result, nil
}

// recordError 记录一次匹配出错：受检单元的 evaluations 按 outcome=error 计数。
func recordError(ctx context.Context, ev metrics.APIEvent) {
	failed := ev
	failed.Outcome = metrics.OutcomeError
	metrics.Evaluations(ctx, failed)
}

// bigFloatToFloat64 把相似度转换为 float64，nil 时返回 0。
func bigFloatToFloat64(value *big.Float) float64 {
	if value == nil {
		return 0
	}
	f, _ := value.Float64()
	return f
}
