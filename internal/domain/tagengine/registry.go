package tagengine

import (
	"fmt"
	"reflect"
	"sort"
	"sync"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

var (
	// registeredTargets 全局模型注册表索引：类型键 → 目标模型元信息。
	registeredTargets sync.Map

	// expectedIDType 目标模型 ID 字段的共享类型锚点（UUID）。
	// 所有可打标目标模型必须具有唯一 ID 字段且类型必须为该锚点，
	// 保证 tag_summings.ids（Array(UUID)）列类型跨模型统一。
	expectedIDType = reflect.TypeFor[serializer.HexUUID]()
)

// Target 表示一个已注册的可打标目标模型。
// 目标模型在全局注册表中登记后，其类型键（pkgpath.TypeName 完整路径）
// 方可作为 TagRule.Model / TagSumming.Model / TagEventCondition.Model 等
// 模型字段的合法取值；展示 label 统一经 tagRuleModel 枚举类（Key 取 models.DisplayKey，
// 见 enum.go）按 enum.tagRuleModel.<短展示键> 推导。
// 每个目标模型必须具有唯一 ID 字段且类型为 serializer.HexUUID（共享类型锚点），
// 与 ClickHouse tag_summings.ids（Array(UUID)）列类型保持一致，保证打标结果
// 跨模型统一以 UUID 锚定数据行。
type Target struct {
	// Type 目标模型的零值实例（指针），用于计算类型键（如 *network.HttpTransport）
	Type any
	// Dimensions 该模型合法标签维度取值列表（对应 tag_summings.dimension 的存储值，
	// 须与 ClickHouse 物化视图的展开列保持一致）。
	// 未登记任何维度的模型不参与标签维度统计，dimension 下拉不出选项。
	Dimensions []models.Dimension
}

// targets 可打标目标模型的静态注册清单，包初始化时构建索引。
// 新增可打标模型时在此登记，并同步 models.TaggableModelKey 子集常量与 modelKey / tagRuleModel
// 的 i18n 条目（一致性由 models 包的守卫测试强制）；展示 label 无需人工维护，经 tagRuleModel
// 枚举类按 enum.tagRuleModel.<短展示键> 推导。
// 参与标签维度统计的模型须同时登记 Dimensions（与 ClickHouse 物化视图展开列一致）。
// 所有登记模型必须满足 Register 的 ID 约束：具有唯一 ID 字段且类型为
// serializer.HexUUID（对应 ClickHouse tag_summings.ids Array(UUID) 列）。
var targets = []Target{
	{
		Type: &network.HttpTransport{},
		Dimensions: []models.Dimension{
			models.DimensionFPTcpClientSig,
			models.DimensionFPTcpServerSig,
			models.DimensionAPI,
			models.DimensionClientID,
			models.DimensionUserID,
		},
	},
	{
		// 明文 HTTP/2 流：维度展开与 h1 一致（客户端/服务端指纹签名 + API 路径模板 +
		// 客户端/用户标识），对应 ClickHouse 物化视图 http2_transports_2_tag_summings_mv 的展开列。
		Type: &network.Http2Transport{},
		Dimensions: []models.Dimension{
			models.DimensionFPTcpClientSig,
			models.DimensionFPTcpServerSig,
			models.DimensionAPI,
			models.DimensionClientID,
			models.DimensionUserID,
		},
	},
}

// Register 运行时注册一个可打标目标模型。
// 注册表默认由静态清单（targets）在包初始化时构建；本函数供测试注入自定义
// 模型或未来运行时扩展使用。目标模型必须具有唯一 ID 字段且类型为
// serializer.HexUUID（与 ClickHouse tag_summings.ids Array(UUID) 列对齐），
// 否则直接 panic。类型键无法计算或重复注册时同样 panic，
// 与静态注册语义保持一致，避免静默的未知模型。
func Register(target Target) {
	typeKey := utils.MustTypeKey(target.Type)
	t := reflect.TypeOf(target.Type)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	idField, ok := t.FieldByName("ID")
	if !ok {
		panic(fmt.Sprintf("tagengine: target %s must have a unique ID field", typeKey))
	}
	if idField.Type != expectedIDType {
		panic(fmt.Sprintf("tagengine: target %s ID field type %s must be %s", typeKey, idField.Type, expectedIDType))
	}
	if _, loaded := registeredTargets.LoadOrStore(typeKey, &target); loaded {
		panic(fmt.Sprintf("tagengine: duplicate target type key: %s", typeKey))
	}
}

// IsRegistered 判断可打标模型键是否已注册。
// 接口层校验 TagRule.Model / TagSumming.Model 等模型字段取值时使用。
func IsRegistered(typeKey models.TaggableModelKey) bool {
	_, ok := registeredTargets.Load(string(typeKey))
	return ok
}

// targetInfo 返回模型键对应的注册目标模型元信息，未注册时返回 false。
// 参数取全局模型键：调用方可能持有由反射推导的任意模型键（如 BuildInput），
// 查表-未命中即降级，不要求调用方先把宽类型收窄为子集类型。
func targetInfo(modelKey models.ModelKey) (*Target, bool) {
	v, ok := registeredTargets.Load(string(modelKey))
	if !ok {
		return nil, false
	}
	return v.(*Target), true
}

// TargetInfo 返回可打标模型键对应的注册目标模型元信息，未注册时返回 false。
func TargetInfo(typeKey models.TaggableModelKey) (*Target, bool) {
	return targetInfo(models.ModelKey(typeKey))
}

// Dimensions 返回已注册模型合法标签维度取值列表，未注册模型返回 nil。
// 供接口层作为 dimension 下拉选择的数据源，保证前后端维度配置同步。
func Dimensions(typeKey models.TaggableModelKey) []models.Dimension {
	if target, ok := TargetInfo(typeKey); ok {
		return target.Dimensions
	}
	return nil
}

// AllDimensions 返回全部已注册目标模型的合法标签维度取值的
// 跨模型去重并集，按取值升序排序。供接口层参数校验使用；维度展示 label 不在
// 此输出，统一经 tagEventDimension 枚举类按 enum.tagEventDimension.<取值> 本地化
// （枚举类与维度常量同源，见 models/tag 的 Dimension）。
func AllDimensions() []models.Dimension {
	seen := make(map[models.Dimension]struct{})
	for _, typeKey := range TypeKeys() {
		for _, dim := range Dimensions(typeKey) {
			seen[dim] = struct{}{}
		}
	}
	dims := make([]models.Dimension, 0, len(seen))
	for d := range seen {
		dims = append(dims, d)
	}
	sort.Slice(dims, func(i, j int) bool { return dims[i] < dims[j] })
	return dims
}

// TypeKeys 返回全部已注册可打标模型键列表，按完整类型键升序排序。
// 供本包注册 tagRuleModel 枚举类条目（见 enum.go，Key 取 models.DisplayKey(typeKey)、Value 取完整
// 类型键）与参数校验使用；模型展示 label 不在此输出，统一经 tagRuleModel 枚举类
// 按 enum.tagRuleModel.<短展示键> 经统一枚举接口本地化。
func TypeKeys() []models.TaggableModelKey {
	keys := make([]models.TaggableModelKey, 0)
	registeredTargets.Range(func(k, _ any) bool {
		keys = append(keys, models.TaggableModelKey(k.(string)))
		return true
	})
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// init 构建全局模型注册表索引。
// 注册项的类型键无法计算（非结构体）或类型键重复时直接 panic，
// 避免启动后出现静默的未知模型，保证注册表恒为合法状态的单一事实来源。
func init() {
	for _, target := range targets {
		Register(target)
	}
}
