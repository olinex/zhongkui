// 本文件声明封闭取值参数的取值类型（检索路）：由类型自身给出可选清单与枚举类名，注册表据此派生
// 元信息。取值类型由归属包声明的参数（agent.defaultSlot 用 models.Slot、agent.auditFallback 用
// contract.AuditFallbackStrategy、retrieval.fusion 用 retrieval.FusionStrategy、chunking.mode 用
// llm.ChunkMode）不在此声明，其取值空间登记在 params.go 的 externalValueSpaces，枚举类由各归属包
// 自行注册。
package config

import (
	"slices"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// paramOptioned 是封闭取值参数的取值空间声明：字段类型实现该接口后，注册表在派生元信息时
// 直接取其 Options 与 EnumType，不在结构体声明处重抄字面量。
type paramOptioned interface {
	// paramOptions 返回封闭取值清单（库内存储值，顺序即前端下拉顺序）
	paramOptions() []string
	// paramEnumType 返回可选项文案所属的枚举类名（类名全局唯一）
	paramEnumType() string
}

// RetrievalPaths 是一次检索执行哪些路的参数值（retrieval.paths）。
type RetrievalPaths string

// paramOptions 返回检索路取值清单。
func (RetrievalPaths) paramOptions() []string {
	return slices.Clone(retrievalPathsValues)
}

// paramEnumType 返回检索路文案所属的枚举类名。
func (RetrievalPaths) paramEnumType() string {
	return "retrievalPath"
}

// retrievalPathsValues 是检索路取值空间的唯一声明（声明顺序即前端下拉顺序）：
// 枚举类条目与参数 Options 均由它派生。
var retrievalPathsValues = []string{
	string(RetrievalPathHybrid),
	string(RetrievalPathVector),
	string(RetrievalPathKeyword),
}

// registerParamEnums 把本包声明的参数取值空间登记为正式枚举类（类名全局唯一）：登记后前端可经
// /admin/enum/list 取得双语 label，参数下拉据此渲染可选项文案。须在注册表派生之前调用；取值类型
// 归归属包的枚举类（auditFallback / chunkMode）由各包 init 自行注册，不在此重复登记。
func registerParamEnums() {
	enum.Register(enum.Type{Name: "fusionStrategy", Entries: enum.EntriesOf(retrieval.FusionStrategyValues())})
	enum.Register(enum.Type{Name: "retrievalPath", Entries: enum.EntriesOf(retrievalPathsValues)})
}
