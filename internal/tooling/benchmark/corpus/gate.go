// 本文件声明跨基准共用的门禁结论：报告 JSON 与 HTML 渲染都用它表达「这次基线比较的结论」。
// 门禁只保留语义字段（状态、基线路径、差异、未执行用例、基线审计信息），差异项带容差与方向，
// 不含任何本地化文案——文案由展示层按 Kind 与 Status 选择，同一份报告可换语言重渲染。
package corpus

// GateStatus 是基线门禁的结论状态。
type GateStatus string

// 门禁状态取值。
const (
	// GateUnknown 状态未赋值：展示层必须按「未知」处理，不得视为通过
	GateUnknown GateStatus = "unknown"
	// GatePassed 与基线比较通过
	GatePassed GateStatus = "passed"
	// GateRegressed 存在超出容差的退化项
	GateRegressed GateStatus = "regressed"
	// GateIncomparable 指纹不一致，本次指标与基线不可比
	GateIncomparable GateStatus = "incomparable"
	// GateSkipped 本次未执行比较（--no-baseline）
	GateSkipped GateStatus = "skipped"
	// GateRefreshed 本次以 --baseline 重写了基线
	GateRefreshed GateStatus = "refreshed"
	// GateObservationOnly 结果依赖模型生成，只落盘不参与门禁（开启重排或改写的臂）
	GateObservationOnly GateStatus = "observation-only"
	// GateBaselineMissing 基线文件或可执行用例缺失，未能比较
	GateBaselineMissing GateStatus = "baseline-missing"
	// GatePartial 基线中的部分用例本次未成功执行，其余用例通过
	GatePartial GateStatus = "partial"
)

// DiffDirection 是差异项的比较方向：展示层据此决定「变好还是变坏」与容差带画在哪一侧。
type DiffDirection string

// 差异方向取值。
const (
	// DiffHigherIsBetter 越高越好（低于基线减容差即退化）
	DiffHigherIsBetter DiffDirection = "higher-is-better"
	// DiffLowerIsBetter 越低越好（高于基线加容差即退化）
	DiffLowerIsBetter DiffDirection = "lower-is-better"
	// DiffExact 必须相等或只表达存在性（发送量、缺失用例等）
	DiffExact DiffDirection = "exact"
)

// Gate 是一次基线门禁的结论：状态、基线出处、可比性、差异清单与未执行用例。
type Gate struct {
	// Status 门禁结论状态
	Status GateStatus `json:"status"`
	// BaselinePath 本次比较（或写入）的基线文件路径；未涉及基线时为空
	BaselinePath string `json:"baselinePath,omitempty"`
	// Comparable 指纹是否与基线一致；未比较时为 false
	Comparable bool `json:"comparable"`
	// Diffs 不达标的差异项
	Diffs []Diff `json:"diffs,omitempty"`
	// NotRun 基线中存在、本次未成功执行的对象（用例名 / 模式 / 臂）
	NotRun []string `json:"notRun,omitempty"`
	// BaselineGeneratedAt 基线生成时间（仅 RAG 基线记录，审计用）
	BaselineGeneratedAt string `json:"baselineGeneratedAt,omitempty"`
	// BaselineBuild 生成基线时的构建标识（仅 RAG 基线记录，审计用）
	BaselineBuild string `json:"baselineBuild,omitempty"`
}
