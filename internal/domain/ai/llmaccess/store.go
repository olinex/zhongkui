// Package llmaccess 是 AI 的模型接入层，分两块职责：
//
//   - 接入配置（store.go / snapshot.go / tools.go）：从 core 库读取模型注册表 llm_models、
//     档位绑定 llm_bindings、行为参数 agent_params、工具注册表 llm_tools 与 MCP 服务器
//     mcp_servers，组装为一份不可变的运行时就绪快照 Snapshot，并把已启用工具连同 MCP 会话
//     句柄一并挂载其上。
//   - 接入基础设施（ports.go / chat.go / embed.go / probe.go / embedding_compat.go / mcp_probe.go）：
//     能力包消费模型所需的窄接口（Embedder / ChatResolver / ChatGenerator 等）、按档位解析模型的
//     助手函数、端点探活、embedding 维度校准与 MCP 探活。
//
// 本包只做「读库 + 校验 + 快照」与无状态基础设施：不持有运行时状态、不做热重载调度（由
// internal/domain/ai 的 Runtime 负责整体重建）、不执行工具调用。配置非法（参数缺行、取值不可解析、
// embedding 维度不一致）一律返回英文错误并由装配层中止；MCP 端点故障只按服务器粒度降级为告警，
// 不使装配失败。
//
// 本文件承载模型接入的存储 Store 及其全部方法：读库与启动期强校验、把绑定与参数组装为快照，
// 以及把启用中的工具行装配为可运行的 ToolSet（内置工具、MCP 连接与 client 工具）。
package llmaccess

import (
	"context"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jsengine"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// ErrSlotNotBound 档位没有可用模型绑定的错误哨兵：该档位无绑定记录，或绑定记录指向的
// 模型未启用/类型与档位不匹配。调用方经 errors.Is 判断后按「未配置」处理。
var ErrSlotNotBound = errors.New("ai: no usable model bound to the requested slot")

// Store 从 core 库读取 LLM 配置：模型注册表（llm_models）、档位绑定（llm_bindings，含
// 关联的模型实体）与行为参数（agent_params，出厂值与当前值）。模型绑定携带明文凭据，
// 故 Store 只应在进程内使用，不得序列化输出。
type Store struct {
	// db core 库连接（模型注册表、档位绑定与行为参数读取）。
	db     *database.DB
	dialer mcpDialer // MCP 连接器（生产实现委托 internal/domain/ai/tools/mcp，测试可替换为假实现）
	// jsEngine 是进程内 JS 运行时，供依赖嵌入式脚本的内置工具使用；未注入时相应工具装配报错。
	jsEngine *jsengine.Engine
	// catalog 是 MCP 工具清单与会话的短 TTL 缓存：跨运行时重建复用已握手会话与已取回工具，
	// 并保留各服务器的健康快照供状态页展示。
	catalog *mcpCatalogCache
}

// SetJSEngine 注入 JS 运行时：由装配层在构造 Store 后、首次 LoadTools 之前调用。
func (s *Store) SetJSEngine(engine *jsengine.Engine) {
	s.jsEngine = engine
}

// NewStore 构造 Store；db 为空时返回英文错误。MCP 连接器默认取生产实现（本包不引用 MCP SDK）。
func NewStore(db *database.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("ai store: nil database")
	}
	return &Store{db: db, dialer: realMCPDialer{}, catalog: newMCPCatalogCache()}, nil
}

// MCPHealth 返回全部 MCP 服务器的健康快照（按服务器名排序）：握手耗时、连续失败次数与最后成功
// 时刻，供状态页展示停摆服务器。
func (s *Store) MCPHealth() []MCPHealth {
	if s == nil || s.catalog == nil {
		return []MCPHealth{}
	}
	return s.catalog.healthSnapshot()
}

// CloseMCP 关闭缓存持有的全部 MCP 会话（运行时关停时调用；幂等）。
func (s *Store) CloseMCP() error {
	if s == nil || s.catalog == nil {
		return nil
	}
	return s.catalog.closeAll()
}

// Load 组装一份配置快照：读取全部档位绑定与行为参数，计算可用性，并在 embedding 档位
// 可用且声明了向量维度时强校验 knowledge_chunks.embedding 列的维度（不一致返回错误，
// 由启动路径中止启动并提示用户执行 migrate 子命令校准）。行为参数同样做启动期强校验：
// 注册表声明的每个键都必须有库内记录且取值可按类型解析，缺失或非法即返回英文错误
// （提示执行 migrate up 种子化出厂值）。首次装配时若模型注册表为空，返回未启用的空
// 快照而非错误。
func (s *Store) Load(ctx context.Context) (*Snapshot, error) {
	bindings, err := s.loadBindings(ctx)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	snap := EmptySnapshot()
	for i := range bindings {
		binding := &bindings[i]
		slot, err := models.ParseSlot(binding.Slot)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		cfg, usable, err := modelConfigOf(binding)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		snap.infos[slot] = SlotInfo{
			Slot:       slot,
			Name:       binding.Model.Name,
			Model:      binding.Model.ModelName,
			Kind:       llm.ModelKind(binding.Model.Kind),
			APIMode:    binding.Model.APIMode,
			Enabled:    binding.Model.Enabled,
			Dimensions: binding.Model.Dimensions,
			Bound:      usable,
		}
		if usable {
			snap.slots[slot] = cfg
		}
	}
	params, deviated, err := s.loadParams(ctx)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	snap.params = params
	snap.deviated = deviated
	// 默认档位随参数一并快照：装配前已校验全部注册表键均有可解析的值，此处读取不会 panic
	snap.defaultSlot = params.Get().Agent.DefaultSlot
	snap.enabled = snap.has(models.SlotStandard) && snap.has(models.SlotEmbedding)
	if dims := snap.EmbeddingDimensions(); dims > 0 {
		if err := CheckEmbeddingDimension(ctx, s.db, dims); err != nil {
			return nil, errors.WithStack(err)
		}
	}
	return snap, nil
}

// ModelConfig 读取单个档位的模型端点配置；未绑定或绑定不可用时返回 ErrSlotNotBound。
// 供不持有运行时快照的场景（如依赖状态探测）按档位单独取值。
func (s *Store) ModelConfig(ctx context.Context, slot models.Slot) (llm.ModelConfig, error) {
	binding, err := s.findBinding(ctx, slot)
	if err != nil {
		return llm.ModelConfig{}, errors.WithStack(err)
	}
	cfg, usable, err := modelConfigOf(binding)
	if err != nil {
		return llm.ModelConfig{}, errors.WithStack(err)
	}
	if !usable {
		return llm.ModelConfig{}, ErrSlotNotBound
	}
	return cfg, nil
}

// EmbeddingDimensions 返回 embedding 槽位绑定模型的本地标识、向量维度以及该槽位是否已绑定，
// 服务于「运维调整 knowledge_chunks.embedding 向量列维度前的绑定冲突检查」：已绑定时
// 调整维度会与绑定模型冲突，须先解绑（冲突提示需要报出模型名）。未绑定返回
// ("", 0, false, nil)；已绑定返回 (name, dimensions, true, nil)，其中 dimensions 为 0 表示
// 「已绑定但维度未知」（模型尚未经探测写入维度），与「未绑定」是两种不同状态，调用方须分开
// 处理；读库失败返回 ("", 0, false, err)。只要存在绑定记录即返回其维度（不要求模型已启用：
// 禁用模型不改变维度）。
func (s *Store) EmbeddingDimensions(ctx context.Context) (string, int, bool, error) {
	binding, err := s.findBinding(ctx, models.SlotEmbedding)
	if err != nil {
		if errors.Is(err, ErrSlotNotBound) {
			return "", 0, false, nil
		}
		return "", 0, false, errors.WithStack(err)
	}
	return binding.Model.Name, binding.Model.Dimensions, true, nil
}

// loadBindings 读取全部档位绑定并预加载关联的模型实体。
func (s *Store) loadBindings(ctx context.Context) ([]ai.LlmBinding, error) {
	var bindings []ai.LlmBinding
	if err := s.db.WithContext(ctx).Preload("Model").Find(&bindings).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return bindings, nil
}

// findBinding 读取指定档位的绑定（含模型实体）；无绑定时返回 ErrSlotNotBound。
func (s *Store) findBinding(ctx context.Context, slot models.Slot) (*ai.LlmBinding, error) {
	var binding ai.LlmBinding
	err := s.db.WithContext(ctx).Preload("Model").Where("slot = ?", string(slot)).First(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSlotNotBound
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &binding, nil
}

// loadParams 读取 agent_params 并构造参数读取器，同时做启动期强校验：注册表声明的每个键
// 都必须有库内记录，出厂值（default_value）与当前值（value）都必须非空；两组值各自经
// config.DecodeSettings 收敛为类型化参数结构，由结构标签一次完成类型解析、封闭取值、
// 必填与跨键关系校验。任一缺失、非法或不满足关系即返回英文错误（提示执行 migrate up
// 种子化出厂值），由启动路径中止启动。第二个返回值是当前值与出厂值不同的参数条数。
func (s *Store) loadParams(ctx context.Context) (*config.Params, int, error) {
	var rows []ai.AgentParam
	if err := s.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, 0, errors.WithStack(err)
	}
	byKey := make(map[string]ai.AgentParam, len(rows))
	for i := range rows {
		byKey[rows[i].Key] = rows[i]
	}
	defaults := make(map[string]string, len(config.Specs))
	values := make(map[string]string, len(config.Specs))
	missing := make([]string, 0, len(config.Specs))
	deviated := 0
	for _, spec := range config.Specs {
		row, ok := byKey[spec.Key]
		if !ok || row.Value == "" {
			missing = append(missing, spec.Key)
			continue
		}
		if row.DefaultValue == "" {
			return nil, 0, errors.Newf("ai: agent parameter %q has no factory value (default_value) in the database; run `migrate up` to seed the agent parameter defaults", spec.Key)
		}
		defaults[spec.Key] = row.DefaultValue
		values[spec.Key] = row.Value
		if row.Value != row.DefaultValue {
			deviated++
		}
	}
	if len(missing) > 0 {
		return nil, 0, errors.Newf("ai: agent parameters are not seeded in the database: %s; run `migrate up` to seed the agent parameter defaults", strings.Join(missing, ", "))
	}
	if _, err := config.DecodeSettings(defaults); err != nil {
		return nil, 0, errors.WithStack(err)
	}
	settings, err := config.DecodeSettings(values)
	if err != nil {
		return nil, 0, errors.WithStack(err)
	}
	return config.NewParams(settings), deviated, nil
}

// modelConfigOf 把一条档位绑定映射为模型端点配置，并报告该绑定是否可用：模型须已启用
// 且类型与档位匹配，否则视为不可用（返回 ok=false），避免以错误类型的客户端调用端点。
// 高级请求配置（extra_body）与思考开关的开/关取值须为合法 JSON，解析失败即返回英文错误
// （不静默降级），由调用方中止装配。
func modelConfigOf(binding *ai.LlmBinding) (llm.ModelConfig, bool, error) {
	slot := models.Slot(binding.Slot)
	model := &binding.Model
	if !model.Enabled || llm.ModelKind(model.Kind) != models.SlotKind(slot) {
		return llm.ModelConfig{}, false, nil
	}
	extraBody, err := llm.ParseExtraBody(model.ExtraBody)
	if err != nil {
		return llm.ModelConfig{}, false, errors.WithStack(err)
	}
	thinkingOnValue, err := llm.ParseJSONValue(model.ThinkingOnValue)
	if err != nil {
		return llm.ModelConfig{}, false, errors.WithStack(err)
	}
	thinkingOffValue, err := llm.ParseJSONValue(model.ThinkingOffValue)
	if err != nil {
		return llm.ModelConfig{}, false, errors.WithStack(err)
	}
	return llm.ModelConfig{
		Name:             model.Name,
		Kind:             llm.ModelKind(model.Kind),
		APIMode:          model.APIMode,
		BaseURL:          model.BaseURL,
		APIKey:           string(model.APIKeyData()),
		Model:            model.ModelName,
		Timeout:          time.Duration(model.TimeoutSeconds) * time.Second,
		Temperature:      model.Temperature,
		MaxTokens:        model.MaxTokens,
		ContextTokens:    model.ContextTokens,
		Dimensions:       model.Dimensions,
		ExtraBody:        extraBody,
		ThinkingField:    model.ThinkingField,
		ThinkingOnValue:  thinkingOnValue,
		ThinkingOffValue: thinkingOffValue,
	}, true, nil
}

// LoadTools 把 llm_tools 中已启用的行装配为运行时可消费的 eino 工具集：内置工具经
// internal/domain/ai/tools 按名解析，MCP 工具经其所属服务器连接按 remote_name 取回。装配按服务器
// 粒度降级——某服务器的连接、握手或工具解析失败只跳过该服务器的全部工具并记入 Warnings，
// 绝不上抛；仅「读 llm_tools 表失败」这类数据库错误才返回 error。MCP 会话与工具清单由 Store 的
// 清单缓存持有：参数 agent.mcpCatalogTTLSeconds 有效期内重建运行时会复用已握手的会话（不再重复
// 全量拨号），本次装配归还引用时按引用计数决定是否关闭会话。行按 id 升序处理，保证工具与 schema
// 顺序确定（避免 prompt/schema 抖动）。logger 注入给内置工具的实现；params 提供缓存有效期，
// 为空时按不缓存处理。启用工具的租户黑名单在同一处读入 ToolSet：读库失败同样返回 error
// （拒绝层不可静默缺失），其余装配降级语义不变。
func (s *Store) LoadTools(ctx context.Context, logger *logging.Logger, params *config.Params) (*ToolSet, error) {
	rows, err := s.loadEnabledTools(ctx)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	blacklist, err := s.loadToolTenantBlacklist(ctx, rows)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	ttlSeconds := params.Get().Agent.McpCatalogTTLSeconds
	s.catalog.setTTL(time.Duration(ttlSeconds) * time.Second)
	set := &ToolSet{Tools: []tool.BaseTool{}, Infos: []*schema.ToolInfo{}, Refs: map[string]tools.Ref{}, TenantBlacklist: blacklist}
	ordered, byServer := s.groupMCPRows(set, rows)
	seen := make(map[uint]struct{}, len(ordered))
	releases := make([]func() error, 0, len(ordered))
	for _, group := range ordered {
		seen[group.server.ID] = struct{}{}
		if release := s.loadMCPGroup(ctx, set, group); release != nil {
			releases = append(releases, release)
		}
	}
	// 本次未涉及的服务器（停用 / 删除）不再保留会话与健康快照。
	s.catalog.retain(seen)
	set.release = func() error {
		errs := make([]error, 0, len(releases))
		for _, release := range releases {
			if err := release(); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	for i := range rows {
		row := &rows[i]
		switch row.Source {
		case models.ToolSourceBuiltin:
			s.appendBuiltinTool(ctx, set, logger, row)
		case models.ToolSourceMCP:
			s.appendMCPTool(ctx, set, row, byServer)
		case models.ToolSourceClient:
			s.appendClientTool(ctx, set, row)
		default:
			set.warnf("ai: tool %q has an unknown source %q and is skipped", row.Name, row.Source)
		}
	}
	return set, nil
}

// loadEnabledTools 读取 llm_tools 中 enabled=true 的行，预加载所属 MCP 服务器并按 id 升序。
// 这是装配流程中唯一可能返回数据库错误的一步。
func (s *Store) loadEnabledTools(ctx context.Context) ([]ai.LlmTool, error) {
	var rows []ai.LlmTool
	if err := s.db.WithContext(ctx).
		Preload("McpServer").
		Where("enabled = ?", true).
		Order("id").
		Find(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return rows, nil
}

// loadToolTenantBlacklist 读取本次装配涉及的启用工具的租户黑名单，聚合为「工具名 → 租户集合」。
// 关联表本身不存工具名，故按 tool_id 关联 llm_tools 直接取回名称，省去额外的 id → 名称索引；
// 只查本批工具一次。读库失败返回错误：租户拒绝层缺失会让受限工具意外对黑名单租户可见，
// 故不按降级处理。
func (s *Store) loadToolTenantBlacklist(ctx context.Context, rows []ai.LlmTool) (tools.TenantBlacklist, error) {
	blacklist := make(tools.TenantBlacklist, len(rows))
	if len(rows) == 0 {
		return blacklist, nil
	}
	ids := make([]uint, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	var entries []struct {
		Name       string
		TenantName string
	}
	if err := s.db.WithContext(ctx).
		Table("llm_tool_tenant_blacklists AS bl").
		Select("lt.name AS name", "bl.tenant_name AS tenant_name").
		Joins("JOIN llm_tools AS lt ON lt.id = bl.tool_id").
		Where("bl.tool_id IN ?", ids).
		Order("lt.id").
		Order("bl.tenant_name").
		Scan(&entries).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	for i := range entries {
		tenants, ok := blacklist[entries[i].Name]
		if !ok {
			tenants = map[string]struct{}{}
			blacklist[entries[i].Name] = tenants
		}
		tenants[entries[i].TenantName] = struct{}{}
	}
	return blacklist, nil
}

// groupMCPRows 预扫一遍行：把 source=mcp 的行按所属服务器分组（同服务器只拨号一次，返回按首次
// 出现顺序排列的分组），并在分组阶段就地剔除非法行——服务器指针/外键为空或 remote_name 为空
// 视为数据非法，记英文告警并跳过该行；服务器未启用是管理员的显式选择，整体跳过且不告警。
func (s *Store) groupMCPRows(set *ToolSet, rows []ai.LlmTool) ([]*mcpGroup, map[uint]*mcpGroup) {
	ordered := make([]*mcpGroup, 0)
	byServer := make(map[uint]*mcpGroup)
	for i := range rows {
		row := &rows[i]
		if row.Source != models.ToolSourceMCP {
			continue
		}
		if row.McpServerID == nil || row.McpServer == nil {
			set.warnf("ai: mcp tool %q has no valid owning server and is skipped", row.Name)
			continue
		}
		if !row.McpServer.Enabled {
			continue // 服务器未启用是显式选择：整体跳过且不告警
		}
		if row.RemoteName == "" {
			set.warnf("ai: mcp tool %q has an empty remote name and is skipped", row.Name)
			continue
		}
		id := *row.McpServerID
		group, ok := byServer[id]
		if !ok {
			group = &mcpGroup{server: row.McpServer}
			byServer[id] = group
			ordered = append(ordered, group)
		}
		group.rows = append(group.rows, row)
	}
	return ordered, byServer
}

// loadMCPGroup 经清单缓存取用一台服务器的工具（同服务器只拨号一次）：先解码请求头明文（为空或
// JSON 非法都不阻断，非法时告警并按「无请求头」继续，且绝不把明文写进日志），再由缓存按配置指纹
// 与 TTL 决定复用还是重新拨号；失败即记英文告警（含服务器名与错误、不含请求头）并标记该组失败，
// 其全部工具在第二遍整体跳过。成功时把远端名 → 工具索引写入分组，并返回缓存的引用归还函数。
func (s *Store) loadMCPGroup(ctx context.Context, set *ToolSet, group *mcpGroup) func() error {
	server := group.server
	headers, err := decodeHeaders(server.HeadersData())
	if err != nil {
		set.warnf("ai: MCP server %q has invalid request headers and is used without headers: %v", server.Name, err)
	}
	remoteNames := make([]string, 0, len(group.rows))
	for _, row := range group.rows {
		remoteNames = append(remoteNames, row.RemoteName)
	}
	conn, tools, warnings, release, err := s.catalog.acquire(ctx, s.dialer, server, headers, remoteNames)
	set.Warnings = append(set.Warnings, warnings...)
	if err != nil {
		set.warnf("ai: MCP server %q is unreachable, its tools are skipped: %v", server.Name, err)
		group.failed = true
		return nil
	}
	if conn != nil {
		set.conns = append(set.conns, conn)
	}
	group.tools = tools
	return release
}

// appendBuiltinTool 经 internal/domain/ai/tools 按名解析内置工具并追加其 schema；解析或取 schema 失败
// 只记英文告警并跳过该工具，不上抛（内置实现的缺失属编程缺陷，但按降级处理以免阻断其余工具）。
func (s *Store) appendBuiltinTool(ctx context.Context, set *ToolSet, logger *logging.Logger, row *ai.LlmTool) {
	built, err := tools.Build(ctx, row.Name, tools.Deps{DB: s.db, Logger: logger, JS: s.jsEngine})
	if err != nil {
		set.warnf("ai: builtin tool %q could not be built and is skipped: %v", row.Name, err)
		return
	}
	info, err := built.Info(ctx)
	if err != nil {
		set.warnf("ai: builtin tool %q has no info and is skipped: %v", row.Name, err)
		return
	}
	set.Tools = append(set.Tools, built)
	set.Infos = append(set.Infos, info)
	if spec, ok := tools.LookupSpec(row.Name); ok {
		set.Refs[info.Name] = tools.RefFromSpec(spec)
	} else {
		set.Refs[info.Name] = tools.Ref{Name: info.Name, Source: models.ToolSourceBuiltin}
	}
}

// appendMCPTool 按行序取用所属服务器已取回的工具：外键为空（非法行）、服务器未启用或该服务器
// 连接/取工具整体失败时直接跳过（前两者已在分组阶段处理或属显式选择）；远端已不提供该工具或取
// schema 失败则记英文告警并跳过该行。
func (s *Store) appendMCPTool(ctx context.Context, set *ToolSet, row *ai.LlmTool, byServer map[uint]*mcpGroup) {
	if row.McpServerID == nil {
		return // 非法行已在分组阶段告警
	}
	group, ok := byServer[*row.McpServerID]
	if !ok || group.failed {
		return // 服务器未启用、行非法或该服务器整体失败：已在分组阶段处理
	}
	built, ok := group.tools[row.RemoteName]
	if !ok {
		set.warnf("ai: mcp tool %q (remote name %q) is no longer provided by server %q and is skipped", row.Name, row.RemoteName, group.server.Name)
		return
	}
	info, err := built.Info(ctx)
	if err != nil {
		set.warnf("ai: mcp tool %q has no info and is skipped: %v", row.Name, err)
		return
	}
	set.Tools = append(set.Tools, built)
	set.Infos = append(set.Infos, info)
	set.Refs[info.Name] = tools.Ref{Name: info.Name, Source: models.ToolSourceMCP, Server: group.server.Name}
}

// appendClientTool 为 client 来源的工具并入 schema：client 工具由前端在用户自身凭据下执行，
// 后端只把工具注册表（internal/domain/ai/tools）中登记的 schema 追加进 Infos；执行器由 agent 装配
// 时按同一注册表按名构建，schema 与执行器因此始终同源。行指向未登记或未标记为 client 的工具属
// 元信息与注册表漂移，记英文告警并跳过，与 appendBuiltinTool 同风格。
func (s *Store) appendClientTool(_ context.Context, set *ToolSet, row *ai.LlmTool) {
	spec, ok := tools.LookupSpec(row.Name)
	if !ok || !spec.Client || spec.Schema == nil {
		set.warnf("ai: client tool %q has no schema in the tool registry and is skipped", row.Name)
		return
	}
	set.Infos = append(set.Infos, spec.Schema)
	set.Refs[spec.Schema.Name] = tools.RefFromSpec(spec)
}
