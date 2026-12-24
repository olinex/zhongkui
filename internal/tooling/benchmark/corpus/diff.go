// 本文件声明基线比较的差异类型：差异只描述「哪一项、哪个对象、当前值与基线值」，不含文案，
// 由命令层按 Kind 选择本地化模板。切片基准与 RAG 端到端基准共用同一结构。
package corpus

// DiffKind 是基线差异的类型：同时作为 CLI 文案键的后缀，只用于选择终端展示文案，不落库、
// 不进入 API 契约。
type DiffKind string

// Diff 是一条基线差异（语言无关）：Target 为切片模式或检索路名称（RAG 端到端基准为单配置，
// 不使用该字段）。
type Diff struct {
	// Kind 差异类型
	Kind DiffKind
	// Target 差异对象（切片模式 / 检索路）
	Target string
	// TopK 评估深度（指标类差异用于 @K）
	TopK int
	// Current 本次值
	Current float64
	// Baseline 基线值（对象存在性差异为 0）
	Baseline float64
}
