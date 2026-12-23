// 本文件定义运行时就绪的配置快照 Snapshot 与档位展示信息 SlotInfo：给出空快照的构造入口、
// 快照上的只读访问器与可用性判定（含 AI 整体关闭原因的本地化拼装），以及已装配工具的挂载、
// 列举与释放。快照的读库来源见 store.go；本文件不触碰数据库。
package llmaccess

import (
	"maps"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// SlotInfo 是单个档位绑定的展示信息（不含凭据），用于管理端展示与状态自检：无论绑定
// 是否可用都保留一条记录，供运维定位「已绑定但被禁用/类型不符」的情况。
type SlotInfo struct {
	// Slot 档位标识
	Slot models.Slot
	// Name 绑定模型的本地标识（llm_models.name）
	Name string
	// Model 供应商侧的模型名（llm_models.model）
	Model string
	// Kind 模型类型（chat / embedding）
	Kind llm.ModelKind
	// APIMode 对话模型的 API 形态（chat / responses）
	APIMode llm.APIMode
	// Enabled 被绑定模型是否启用
	Enabled bool
	// Dimensions 被绑定模型的向量维度（仅 embedding 有意义）
	Dimensions int
	// Bound 该绑定是否可用（模型已启用且类型与档位匹配）
	Bound bool
}

// Snapshot 是一份不可变的 LLM 配置快照：由数据库在某一时刻的状态组装而成，构造后在
// 运行期内只读，因此可被任意 goroutine 并发读取而无需加锁。
//
// 持有者约定：快照由 Runtime 独占持有并整体替换，不存在就地更新——配置变更时先组装新快照、
// 发布新快照后再关闭旧快照持有的 MCP 会话（见 CloseTools）。工具等可变部分只在发布前由
// MountTools 写入一次；读取方只持有快照指针做无锁读取，快照被替换后旧快照在被关闭前仍可
// 安全读取，调用方不得修改快照字段，也不得自行关闭快照的会话句柄。
type Snapshot struct {
	slots       map[models.Slot]llm.ModelConfig // 可用档位 → 模型端点配置
	infos       map[models.Slot]SlotInfo        // 全部档位绑定（含不可用）的展示信息
	params      *config.Params                  // 行为参数读取器（值全部取自 agent_params.value）
	deviated    int                             // 当前值与出厂值不同的参数条数
	enabled     bool                            // AI 能力是否可用（standard 与 embedding 档位均可用）
	defaultSlot models.Slot                     // 参数 agent.defaultSlot 的生效值（未装配时为空）
	tools       []tool.BaseTool                 // 已启用工具（发布前一次性挂载，发布后只读）
	toolInfos   []*schema.ToolInfo              // 与 tools 一一对应的 schema 清单（顺序一致）
	toolRefs    map[string]tools.Ref            // 按工具名索引的来源引用（来源 / MCP 服务器 / 版本）
	// toolBlacklist 工具级租户黑名单（工具名 → 被拉黑租户集合），与工具同批挂载，发布后只读
	toolBlacklist tools.TenantBlacklist
	closeTools    func() error // MCP 会话关闭句柄（本次装配未拨号时为 nil）
}

// EmptySnapshot 返回一份未启用且无任何绑定的空快照，用于运行时尚未完成首次装配时的
// 安全读取（各读取方法均返回零值/错误，不会 panic）。
func EmptySnapshot() *Snapshot {
	return &Snapshot{
		slots:  map[models.Slot]llm.ModelConfig{},
		infos:  map[models.Slot]SlotInfo{},
		params: config.NewParams(config.Settings{}),
	}
}

// ModelConfig 返回档位对应的模型端点配置；档位未绑定或绑定不可用时返回
// ErrSlotNotBound，调用方据此报告「指定档位不可用」而非静默降级。
func (s *Snapshot) ModelConfig(slot models.Slot) (llm.ModelConfig, error) {
	if s == nil {
		return llm.ModelConfig{}, ErrSlotNotBound
	}
	if cfg, ok := s.slots[slot]; ok {
		return cfg, nil
	}
	return llm.ModelConfig{}, ErrSlotNotBound
}

// Params 返回行为参数读取器（值全部取自库内 agent_params.value；出厂值只由 migrate
// fixture 注入 default_value，代码内不持有任何出厂值）。
func (s *Snapshot) Params() *config.Params {
	if s == nil {
		return config.NewParams(config.Settings{})
	}
	return s.params
}

// ParamOverrideCount 返回当前值与出厂值（default_value）不同的参数条数：0 表示全部参数
// 仍是出厂值，供状态接口展示当前生效值偏离出厂值的规模。
func (s *Snapshot) ParamOverrideCount() int {
	if s == nil {
		return 0
	}
	return s.deviated
}

// DefaultSlot 返回参数 agent.defaultSlot 的生效值，供状态接口下发「未显式指定档位且会话未记录
// 档位时使用的默认档位」，使前端无需自持档位字面量；快照尚未完成首次装配时返回空串。
func (s *Snapshot) DefaultSlot() models.Slot {
	if s == nil {
		return ""
	}
	return s.defaultSlot
}

// Enabled 报告 AI 能力是否可用：standard（默认对话档位）与 embedding 档位均有可用绑定
// 时为 true，任一缺失即整体关闭，避免以残缺能力运行。
func (s *Snapshot) Enabled() bool {
	return s != nil && s.enabled
}

// DisabledReason 返回 AI 能力整体不可用的原因（按请求语言本地化），供状态接口向运维说明
// 「为什么没启用」而不是只给一个 false：逐个检查必需的 standard 档位与 embedding 槽位，并把
// 原因以本地化分隔符连接；AI 可用时返回空串。快照缺失（尚未装配）时同样给出明确原因。
// 文案取自 translate 的 ai.disabled.* 消息，占位符为 [[.Slot]] / [[.Model]] / [[.Want]]。
func (s *Snapshot) DisabledReason(lang *base.Language) string {
	if s == nil {
		return translate.L(lang, "ai.disabled.not-assembled", nil)
	}
	if s.enabled {
		return ""
	}
	issues := make([]string, 0, 2)
	for _, slot := range []models.Slot{models.SlotStandard, models.SlotEmbedding} {
		if reason := s.slotIssue(lang, slot); reason != "" {
			issues = append(issues, reason)
		}
	}
	return strings.Join(issues, translate.L(lang, "ai.disabled.separator", nil))
}

// slotIssue 返回单个必需档位不可用的原因（按请求语言本地化）：区分「无绑定记录」「绑定模型
// 被禁用」「绑定模型类型与档位不符」，档位可用时返回空串。
func (s *Snapshot) slotIssue(lang *base.Language, slot models.Slot) string {
	if s.has(slot) {
		return ""
	}
	info, ok := s.infos[slot]
	if !ok {
		return translate.L(lang, "ai.disabled.slot-unbound", map[string]any{"Slot": slot})
	}
	if !info.Enabled {
		return translate.L(lang, "ai.disabled.model-disabled", map[string]any{"Slot": slot, "Model": info.Name})
	}
	return translate.L(lang, "ai.disabled.kind-mismatch", map[string]any{
		"Slot": slot, "Model": info.Name, "Want": models.SlotKind(slot),
	})
}

// EmbeddingDimensions 返回 embedding 档位绑定模型的向量维度（未绑定或不可用时为 0）。
// 该值须与 knowledge_chunks.embedding 列的 pgvector 维度一致。
func (s *Snapshot) EmbeddingDimensions() int {
	if s == nil {
		return 0
	}
	return s.slots[models.SlotEmbedding].Dimensions
}

// Slots 返回全部档位绑定的展示信息（含不可用绑定），按档位清单顺序。
func (s *Snapshot) Slots() map[models.Slot]SlotInfo {
	out := make(map[models.Slot]SlotInfo, len(s.infos))
	if s == nil {
		return out
	}
	maps.Copy(out, s.infos)
	return out
}

// Bindings 返回「档位 → 绑定模型本地标识」的映射，供管理端展示绑定关系。
func (s *Snapshot) Bindings() map[models.Slot]string {
	out := make(map[models.Slot]string, len(s.infos))
	if s == nil {
		return out
	}
	for slot, info := range s.infos {
		out[slot] = info.Name
	}
	return out
}

// SlotContextLimit 返回档位绑定模型的上下文窗口容量（llm_models.context_tokens，token 数）：
// agent 使用该档位模型时据此计算上下文占用比例并判定是否自动压缩。档位未绑定、绑定不可用或
// 非对话档位（embedding）时返回 0，表示该档位关闭占用展示与自动压缩。
func (s *Snapshot) SlotContextLimit(slot models.Slot) int {
	if s == nil {
		return 0
	}
	return s.slots[slot].ContextTokens
}

// has 报告档位是否已有可用绑定。
func (s *Snapshot) has(slot models.Slot) bool {
	_, ok := s.slots[slot]
	return ok
}

// Tools 返回已启用工具的副本（调用方修改返回值不会影响快照内部状态）；未装配或 AI 未启用
// 时返回空切片（非 nil）。视图层与 Agent 由它取得可消费的 eino 工具清单。
func (s *Snapshot) Tools() []tool.BaseTool {
	if s == nil {
		return []tool.BaseTool{}
	}
	out := make([]tool.BaseTool, len(s.tools))
	copy(out, s.tools)
	return out
}

// ToolInfos 返回已启用工具的 schema 清单副本，顺序与 Tools 一一对应；未装配或 AI 未启用时
// 返回空切片（非 nil）。节点 4 以它作为 model.WithTools 的入参。
func (s *Snapshot) ToolInfos() []*schema.ToolInfo {
	if s == nil {
		return []*schema.ToolInfo{}
	}
	out := make([]*schema.ToolInfo, len(s.toolInfos))
	copy(out, s.toolInfos)
	return out
}

// ToolRefs 返回按工具名索引的来源引用副本（来源 / 所属 MCP 服务器 / 版本）；未装配时返回空映射
// （非 nil）。Agent 以它在审核日志中记录工具出处。
func (s *Snapshot) ToolRefs() map[string]tools.Ref {
	if s == nil {
		return map[string]tools.Ref{}
	}
	out := make(map[string]tools.Ref, len(s.toolRefs))
	maps.Copy(out, s.toolRefs)
	return out
}

// ToolBlacklist 返回工具级租户黑名单的深拷贝（工具名 → 被拉黑租户集合，恒非 nil）：调用方
// 修改返回值不会影响快照内部状态。Agent 以它在每次模型调用前按运行租户过滤工具 schema。
func (s *Snapshot) ToolBlacklist() tools.TenantBlacklist {
	if s == nil {
		return tools.TenantBlacklist{}
	}
	out := make(tools.TenantBlacklist, len(s.toolBlacklist))
	for name, tenants := range s.toolBlacklist {
		copied := make(map[string]struct{}, len(tenants))
		for tenant := range tenants {
			copied[tenant] = struct{}{}
		}
		out[name] = copied
	}
	return out
}

// CloseTools 关闭本快照持有的 MCP 会话（幂等）；nil 接收者或本次装配未拨号时返回 nil。快照在
// 发布后只读，会话句柄由快照持有：仅供 Runtime 在替换快照后（或关闭时）关闭旧快照的连接时
// 调用，调用方不得自行关闭，否则会与他人的读取竞争。
func (s *Snapshot) CloseTools() error {
	if s == nil || s.closeTools == nil {
		return nil
	}
	return s.closeTools()
}

// MountTools 把一次工具装配的产出挂到快照上：已构建工具、与之一一对应的 schema 清单、工具
// 来源引用、租户黑名单以及 MCP 会话关闭句柄。仅供 Runtime.build 在快照发布前调用一次
// （快照发布后即只读，不得再写入）。
func (s *Snapshot) MountTools(set *ToolSet) {
	if s == nil || set == nil {
		return
	}
	s.tools = set.Tools
	s.toolInfos = set.Infos
	s.toolRefs = set.Refs
	s.toolBlacklist = set.TenantBlacklist
	if s.toolBlacklist == nil {
		s.toolBlacklist = tools.TenantBlacklist{}
	}
	s.closeTools = set.Close
}
