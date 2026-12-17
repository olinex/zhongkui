package http

import (
	"fmt"
	"math/big"
	"time"
)

// CompareSimilarityConfig 是 API 树节点相似度比较的核心配置结构体。
//
// 在 API 树的构建过程中，需要判断两个节点是否"相似"以决定是否将它们合并。
// 该配置控制了相似度比较的所有细节参数，每个参数都会很大程度上影响最终的合并结果。
// 调整这些参数可以在"合并敏感度"与"合并精确度"之间取得平衡。
//
// 相似度按节点类型选择口径：
//
//	归并口径（段节点）：
//	  similarity = ChildsPopularity × PopularityWeight + ChildsDispersion × DispersionWeight + ChildsConcentration × ConcentrationWeight
//	匹配口径（状态码节点）：
//	  similarity = 结构一致度 × (PopularityWeight + ConcentrationWeight) + 类型分布 × DispersionWeight
//	               × 名称集合覆盖度（查询参数名/请求头名/响应头名）
//
// 归并口径比较累计聚类特征，用于把同构的固定段泛化为动态段；
// 匹配口径只取与流量数无关的结构特征（树侧为历次流量累计、候选仅一条流量，累计量不可比），
// 名称集合身份差异由覆盖度承担。
// 当 similarity >= ConfidenceThreshold 时，判定两个节点为相似节点。
type CompareSimilarityConfig struct {
	// AppendMergeInterval 是追加传输数据时的合并间隔。
	// 在 AppendTransports 方法中，每处理 AppendMergeInterval 条传输数据后，
	// 会触发一次节点的 merge 操作，将相似的子节点合并。
	// 值越大，合并频率越低，内存占用越高但处理速度越快；
	// 值越小，合并频率越高，内存占用越低但处理速度越慢。
	AppendMergeInterval uint64

	// HitsThreshold 是节点命中次数阈值，用于 mergeChilds 的阶段二（STAGE2）。
	// 只有当段节点的 Hits 达到该阈值时，才会参与两两相似度比较和混合升格。
	// 较低的阈值意味着更多节点会被纳入比较，可能产生更多合并；
	// 较高的阈值则只有高频节点才会参与合并，结果更保守。
	HitsThreshold uint64

	// ChildsThreshold 是子节点数量阈值，用于 mergeChilds 的阶段一（STAGE1）。
	// 当某个节点的子节点数量达到该阈值时，才会触发对 models.ValueTypeFix 段节点的
	// 类型识别和分组升格操作。
	// 较低的阈值会更早触发升格，可能导致误合并；
	// 较高的阈值则要求更多子节点积累后才升格，结果更精确。
	ChildsThreshold uint64

	// ClearHitsThreshold 是清除操作中的命中次数下限。
	// 在 clearChildTimeout 方法中，当一个子节点的 Hits 低于该阈值
	// 且超过 ClearTimeout 未被命中时，该子节点将被视为过期并清除。
	// 值越大，越多低频节点会被清理；值越小，低频节点更容易被保留。
	ClearHitsThreshold uint64

	// ClearTimeout 是清除操作中的超时时间。
	// 当一个子节点的 LastHitTime 加上 ClearTimeout 早于当前时间，
	// 且 Hits 低于 ClearHitsThreshold 时，该节点将被清除。
	// 较短的超时时间会更快清理不活跃节点，减少内存占用；
	// 较长的超时时间则给予节点更多存活机会。
	ClearTimeout time.Duration

	// ConfidenceThreshold 是相似度置信度阈值，使用 big.Float 以保证精度。
	// 当两个节点的加权相似度大于等于该阈值时，判定为相似节点。
	// 值越接近 1，合并条件越严格，只有非常相似的节点才会合并；
	// 值越接近 0，合并条件越宽松，更容易产生合并但也可能引入误合并。
	// 取值范围：[0, 1]
	ConfidenceThreshold *big.Float

	// PopularityWeight 是子节点热度（ChildsPopularity）在相似度计算中的权重系数。
	// 热度反映了一个节点被访问的频繁程度，权重越高则热度对相似度的影响越大。
	// 取值范围：[0, 1]，须与 DispersionWeight、ConcentrationWeight 之和为 1。
	PopularityWeight *big.Float

	// DispersionWeight 是子节点值离散度（ChildsDispersion）在相似度计算中的权重系数。
	// 离散度反映了一个节点的值分布的分散程度，权重越高则离散度对相似度的影响越大。
	// 取值范围：[0, 1]，须与 PopularityWeight、ConcentrationWeight 之和为 1。
	DispersionWeight *big.Float

	// ConcentrationWeight 是子节点值集中度（ChildsConcentration）在相似度计算中的权重系数。
	// 集中度反映了一个节点的值分布的集中趋势，权重越高则集中度对相似度的影响越大。
	// 取值范围：[0, 1]，须与 PopularityWeight、DispersionWeight 之和为 1。
	ConcentrationWeight *big.Float
}

// NewCompareSimilarityConfig 创建并返回一个新的 CompareSimilarityConfig 实例。
//
// 该构造函数仅初始化相似度比较相关的核心参数（置信度阈值和三个权重系数），
// 其余字段（AppendMergeInterval、HitsThreshold、ChildsThreshold、
// ClearHitsThreshold、ClearTimeout）需在创建后手动设置。
//
// 参数校验规则：
//   - confidenceThreshold 必须在 [0, 1] 范围内
//   - popularityWeight 必须在 [0, 1] 范围内
//   - dispersionWeight 必须在 [0, 1] 范围内
//   - concentrationWeight 必须在 [0, 1] 范围内
//   - 三个权重之和必须接近 1（允许 0.01 的浮点误差）
//
// 若任何校验不通过，将触发 panic。
func NewCompareSimilarityConfig(
	confidenceThreshold,
	popularityWeight,
	dispersionWeight,
	concentrationWeight float64,
) *CompareSimilarityConfig {
	if confidenceThreshold < 0 || confidenceThreshold > 1 {
		panic(fmt.Sprintf("confidenceThreshold %f must be in [0, 1]", confidenceThreshold))
	}
	if popularityWeight < 0 || popularityWeight > 1 {
		panic(fmt.Sprintf("popularityWeight %f must be in [0, 1]", popularityWeight))
	}
	if dispersionWeight < 0 || dispersionWeight > 1 {
		panic(fmt.Sprintf("dispersionWeight %f must be in [0, 1]", dispersionWeight))
	}
	if concentrationWeight < 0 || concentrationWeight > 1 {
		panic(fmt.Sprintf("concentrationWeight %f must be in [0, 1]", concentrationWeight))
	}
	totalWeight := popularityWeight + dispersionWeight + concentrationWeight
	if totalWeight < 0.99 || totalWeight > 1.01 {
		panic(fmt.Sprintf("totalWeight %f must be close to 1", totalWeight))
	}
	return &CompareSimilarityConfig{
		ConfidenceThreshold: big.NewFloat(confidenceThreshold),
		PopularityWeight:    big.NewFloat(popularityWeight),
		DispersionWeight:    big.NewFloat(dispersionWeight),
		ConcentrationWeight: big.NewFloat(concentrationWeight),
	}
}
