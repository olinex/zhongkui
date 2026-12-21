// 本文件声明封闭取值参数的取值类型（对话档位、融合策略、分块模式）：由类型自身给出可选清单
// 与枚举类名，注册表据此派生元信息。
package config

import (
	"slices"

	"zhongkuisec.com/zhongkui/internal/models"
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

// ChatSlot 是对话档位参数值（agent.defaultSlot）：取值空间为 models.ChatSlotValues()，
// 即 llmSlot 枚举类的对话档位子集，embedding 不可作为默认对话档位。
type ChatSlot string

// paramOptions 返回对话档位取值清单（新增档位只需改 models.AllSlots）。
func (ChatSlot) paramOptions() []string {
	return models.ChatSlotValues()
}

// paramEnumType 返回对话档位文案所属的枚举类名。
func (ChatSlot) paramEnumType() string {
	return "llmSlot"
}

// FusionStrategy 是混合检索融合策略参数值（retrieval.fusion）。
type FusionStrategy string

// paramOptions 返回融合策略取值清单。
func (FusionStrategy) paramOptions() []string {
	return slices.Clone(fusionStrategyValues)
}

// paramEnumType 返回融合策略文案所属的枚举类名。
func (FusionStrategy) paramEnumType() string {
	return "fusionStrategy"
}

// ChunkMode 是切片模式参数值（chunking.mode）。
type ChunkMode string

// paramOptions 返回切片模式取值清单。
func (ChunkMode) paramOptions() []string {
	return slices.Clone(chunkModeValues)
}

// paramEnumType 返回切片模式文案所属的枚举类名。
func (ChunkMode) paramEnumType() string {
	return "chunkMode"
}

// fusionStrategyValues 是融合策略取值空间的唯一声明（声明顺序即前端下拉顺序）：
// 枚举类条目与参数 Options 均由它派生。
var fusionStrategyValues = []string{FusionRRF, FusionWeighted}

// chunkModeValues 是切片模式取值空间的唯一声明（声明顺序即前端下拉顺序）：
// 枚举类条目与参数 Options 均由它派生。
var chunkModeValues = []string{ChunkModeStructural, ChunkModeRecursive, ChunkModeSemantic}

// registerParamEnums 把参数取值空间登记为正式枚举类（类名全局唯一）：登记后前端可经
// /admin/enum/list 取得双语 label，参数下拉据此渲染可选项文案。须在注册表派生之前调用。
func registerParamEnums() {
	enum.Register(enum.Type{Name: "fusionStrategy", Entries: enum.EntriesOf(fusionStrategyValues)})
	enum.Register(enum.Type{Name: "chunkMode", Entries: enum.EntriesOf(chunkModeValues)})
}
