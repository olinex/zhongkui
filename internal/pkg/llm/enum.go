// 本文件把 LLM 模型类型、接口形态、切片模式与分块结构单元注册为枚举类 llmModelKind / llmAPIMode /
// chunkMode / chunkUnitKind。四者取值空间均以本包已有的单一来源为准，故此处不重复声明：模型类型取自
// ModelKind 常量、接口形态取自 APIMode 常量、切片模式与分块结构单元取自 chunker.go 的
// chunkModeValues / chunkUnitKindValues；类名须与 search.toml 字段绑定及参数注册表登记一致。
// 模型档位枚举（llmSlot）的取值空间 Slot / AllSlots
// 已迁出本包，现声明于 internal/models/enum.go（类名与其 search.toml 绑定一致）；其余业务枚举亦已
// 迁出：工具来源、Agent 类型、记忆类别/状态与运行现场状态均声明于 internal/models/enum.go。
package llm

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// modelKindValues 是 llmModelKind 枚举类的取值空间，取自模型类型常量（ModelKind*），声明顺序即
// 枚举类条目顺序与前端下拉的展示顺序。
var modelKindValues = []ModelKind{ModelKindChat, ModelKindEmbedding}

// apiModeValues 是 llmAPIMode 枚举类的取值空间，取自接口形态常量（APIMode*），声明顺序即枚举类
// 条目顺序与前端下拉的展示顺序（默认值 chat 在前）。
var apiModeValues = []APIMode{APIModeChat, APIModeResponses}

// init 注册枚举类 llmModelKind / llmAPIMode / chunkMode / chunkUnitKind（取值空间固定，条目在注册时
// 快照）。llmAPIMode 复用 apiModeValues，接口形态成员仍只在 model.go 一处声明；chunkMode 复用
// chunkModeValues、chunkUnitKind 复用 chunkUnitKindValues，切片模式与分块结构单元成员仍只在
// chunker.go 一处声明。
func init() {
	enum.Register(enum.Type{Name: "llmModelKind", Entries: enum.EntriesOf(modelKindValues)})
	enum.Register(enum.Type{Name: "llmAPIMode", Entries: enum.EntriesOf(apiModeValues)})
	enum.Register(enum.Type{Name: "chunkMode", Entries: enum.EntriesOf(chunkModeValues)})
	enum.Register(enum.Type{Name: "chunkUnitKind", Entries: enum.EntriesOf(chunkUnitKindValues)})
}
