// Package config 是 AI 行为参数与内置工具元信息的唯一注册表：Settings 结构体集中声明参数键、
// 默认值、取值范围、校验关系与中文说明，Params 以不可变快照提供读取入口，ToolSpecs 声明内置
// 工具的键与分组。
//
// 参数值以库内 agent_params 为唯一事实来源，每次读取均取当前快照，禁止在构造期固化；新增参数
// 必须同时更新结构体声明、migrate fixture 与前端中英文案，三处由守卫测试锁定。
package config

import (
	// 标准库
	"reflect"
	"slices"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// ParamKind 是参数值的类型标识，决定生效值的解析方式与前端表单控件类型。
type ParamKind string

// 参数类型常量：string（单行文本）、text（多行文本，如 prompt 原文）、int（整数）、
// float（浮点数）、bool（布尔开关）。
const (
	// ParamKindString 单行字符串（封闭取值参数，如融合策略名、切片模式、默认档位）
	ParamKindString ParamKind = "string"
	// ParamKindText 多行文本（prompt 原文）
	ParamKindText ParamKind = "text"
	// ParamKindInt 整数（topK、截断长度、各类上限等）
	ParamKindInt ParamKind = "int"
	// ParamKindFloat 浮点数（融合权重、温度等）
	ParamKindFloat ParamKind = "float"
	// ParamKindBool 布尔开关
	ParamKindBool ParamKind = "bool"
)

// 检索路 retrieval.paths 的封闭取值：枚举类 retrievalPath 与参数取值清单都以本处为唯一来源，
// 取值类型为 RetrievalPaths（知识检索器直接以该类型承载本次执行的路），决定一次检索执行哪些路。
// 与融合策略不同，它是「运行哪些检索路」的开关，不是两路结果的合并方式。
const (
	// RetrievalPathHybrid 向量路与关键词路同时执行并融合（默认）
	RetrievalPathHybrid RetrievalPaths = "hybrid"
	// RetrievalPathVector 仅执行向量路：保留语义召回，丢弃中文关键词召回
	RetrievalPathVector RetrievalPaths = "vector"
	// RetrievalPathKeyword 仅执行关键词路：不调用 embedding 模型，也不产生向量路召回
	RetrievalPathKeyword RetrievalPaths = "keyword"
)

// ParamSpec 是单个可调参数的元信息，由 Settings 结构体声明经 initSpecs 反射派生：本包只持有
// 键、类型、分组、封闭取值清单与枚举类名，既不含任何出厂值（含提示词正文），也不含任何面向
// 用户的文案。出厂值由 migrate fixture 注入 agent_params.default_value，当前生效值存于同表
// value 列，数据库是该类值的唯一来源；展示名与说明一律经后端 i18n 提供（param.<Key>.label /
// param.<Key>.comment，Key 全局唯一因而直接复用为文案键的一部分）。
type ParamSpec struct {
	// Key 点号分层参数键（如 agent.systemPrompt），注册表内唯一，并复用为 i18n 文案键的一部分
	Key string
	// Group 前端展示分组（如 agent、retrieval、session、chunking、eval、sanitize）
	Group string
	// Kind 参数值类型，决定生效值的解析方式
	Kind ParamKind
	// Options 封闭取值清单（仅 string 类型可有）：非空时该参数只能取清单中的一个值，
	// 前端据此渲染下拉框而非自由文本框，写入接口与解码校验据此拒绝清单外的值；
	// 为空表示自由文本。清单由字段类型的取值空间声明派生，不在注册表处重抄字面量。
	Options []string
	// EnumType 取值所属的枚举类名（与 Options 同时出现）：非空时 Options 内的字面量即该类
	// 条目的 value，消费方据此经枚举注册表的 label 键（enum.<类名>.<key>）渲染展示文案，
	// 与全站枚举展示同源。类名仅为引用，取值空间仍唯一来自枚举注册表；两者是否一致由视图层
	// 守卫测试兜底。
	EnumType string
}

// valueSpace 是参数取值空间声明：封闭取值清单（库内存储值，顺序即前端下拉顺序）与可选项文案
// 所属的枚举类名。
type valueSpace struct {
	// options 封闭取值清单
	options []string
	// enumType 可选项文案所属的枚举类名（类名全局唯一）
	enumType string
}

// externalValueSpaces 登记取值类型由归属包声明的参数取值空间（参数键 → 取值空间）：
// 跨包类型无法实现本包的 paramOptioned（未导出方法不能在包外实现），故此类参数在此显式登记，
// 与类型自带的取值空间一起由 initSpecs 派生元信息。
//   - agent.defaultSlot 直接使用 models.Slot，取值清单为 llmSlot 枚举类的对话档位子集
//     （models.ChatSlotValues，embedding 不可作默认档位）；
//   - agent.auditFallback 直接使用 contract.AuditFallbackStrategy（审核载体），枚举类由契约包注册；
//   - retrieval.fusion 直接使用 retrieval.FusionStrategy，取值空间归融合算法包所有；
//   - chunking.mode 直接使用 llm.ChunkMode（切片器实现方），枚举类由分块器包注册。
var externalValueSpaces = map[string]valueSpace{
	"agent.defaultSlot":   {options: models.ChatSlotValues(), enumType: "llmSlot"},
	"agent.auditFallback": {options: contract.AuditFallbackValues(), enumType: "auditFallback"},
	"retrieval.fusion":    {options: retrieval.FusionStrategyValues(), enumType: "fusionStrategy"},
	"chunking.mode":       {options: llm.ChunkModeValues(), enumType: "chunkMode"},
}

// Specs 是全部可调参数的派生注册表，由 Settings 结构体经 initSpecs 反射生成：声明顺序即前端
// 展示顺序，键、分组、类型与封闭取值清单全部来自结构体字段及其标签，本包不再手写第二份。
// 新增参数必须同时补齐三处，缺一处都会被守卫拦下：在 Settings 中加字段（缺 sanity 检查即
// init panic）、在 migrate fixture 中注入出厂值（缺则启动期强校验中止，守卫测试更早暴露）、
// 在两份语言文件中补齐 param.<Key>.label 与 param.<Key>.comment 文案（缺则由视图层的 i18n
// 键完整性测试暴露）。
var Specs []ParamSpec

// paramField 是单个参数的派生元信息：除对外暴露的 spec 外，另持有 Settings 的字段索引链，
// 供解码时直接定位字段。
type paramField struct {
	// key 参数键（字段的 key 标签）
	key string
	// index 指向 Settings 的字段索引链（分组字段索引 + 组内字段索引）
	index []int
	// spec 对外暴露的参数元信息
	spec ParamSpec
}

var (
	// fields 按声明顺序保存全部参数的派生元信息
	fields []paramField
	// specByKey 参数键到元信息的索引，供 Lookup 使用
	specByKey map[string]ParamSpec
	// keyByNamespace 结构体命名空间到参数键的映射（含跨分组关系视图的命名空间）
	keyByNamespace map[string]string
)

// Lookup 按键查询参数元信息，未声明时返回 ok=false。
func Lookup(key string) (ParamSpec, bool) {
	spec, ok := specByKey[key]
	return spec, ok
}

// scalarKindOf 把注册表声明的参数类型映射为标量类型内核（string 与 text 同属字符串，
// text 仅表示多行文本语义）；未声明的类型返回 ok=false。
func scalarKindOf(kind ParamKind) (utils.ScalarKind, bool) {
	switch kind {
	case ParamKindString, ParamKindText:
		return utils.ScalarKindString, true
	case ParamKindInt:
		return utils.ScalarKindInt, true
	case ParamKindFloat:
		return utils.ScalarKindFloat, true
	case ParamKindBool:
		return utils.ScalarKindBool, true
	default:
		return "", false
	}
}

// OptionAllowed 判断字面量是否属于参数的封闭取值清单；清单为空表示自由文本，一律通过。
// 参数的封闭语义只有这一处实现，解码校验与写入接口共用。
func OptionAllowed(spec ParamSpec, literal string) bool {
	if len(spec.Options) == 0 {
		return true
	}
	return slices.Contains(spec.Options, literal)
}

// init 先注册参数取值空间对应的枚举类，再从 Settings 派生注册表：顺序固定（派生时要读字段
// 类型上的取值空间声明）。任一编程缺陷直接 panic，避免残缺注册表进入运行期：缺 key 标签、
// 键重复、分组与键前缀不一致、字段类型不受支持、封闭取值声明不完整。
func init() {
	registerParamEnums()
	initSpecs()
}

// initSpecs 反射遍历 Settings 生成 fields / Specs / specByKey / keyByNamespace。
func initSpecs() {
	settingsType := reflect.TypeOf(Settings{})
	fields = make([]paramField, 0, 64)
	specByKey = make(map[string]ParamSpec, 64)
	keyByNamespace = map[string]string{
		"relationRule.ToolResultTrimBytes": "context.toolResultTrimBytes",
		"relationRule.ExpandDocLimitBytes": "retrieval.expandDocLimitBytes",
	}
	for i := range settingsType.NumField() {
		groupField := settingsType.Field(i)
		if groupField.Type.Kind() != reflect.Struct {
			panic("ai: parameter group " + groupField.Name + " is not a struct")
		}
		group := strings.ToLower(groupField.Name)
		for j := range groupField.Type.NumField() {
			field := groupField.Type.Field(j)
			key := field.Tag.Get("key")
			if key == "" {
				panic("ai: parameter field " + groupField.Name + "." + field.Name + " has no key tag")
			}
			if prefix, _, ok := strings.Cut(key, "."); !ok || prefix != group {
				panic("ai: parameter " + key + " does not belong to the group " + group)
			}
			if _, dup := specByKey[key]; dup {
				panic("ai: duplicate parameter key: " + key)
			}
			kind, ok := kindOfType(field.Type)
			if !ok {
				panic("ai: parameter " + key + " has an unsupported type " + field.Type.String())
			}
			spec := ParamSpec{Key: key, Group: group, Kind: kind}
			declared := valueSpace{}
			if optioned, ok := reflect.Zero(field.Type).Interface().(paramOptioned); ok {
				declared = valueSpace{options: optioned.paramOptions(), enumType: optioned.paramEnumType()}
			} else if external, ok := externalValueSpaces[key]; ok {
				declared = external
			}
			if declared.enumType != "" || declared.options != nil {
				if kind != ParamKindString {
					panic("ai: parameter " + key + " declares a value space on the non-string kind " + string(kind))
				}
				if len(declared.options) == 0 || declared.enumType == "" {
					panic("ai: parameter " + key + " declares an incomplete value space")
				}
				spec.Options = declared.options
				spec.EnumType = declared.enumType
			}
			namespace := settingsType.Name() + "." + groupField.Name + "." + field.Name
			fields = append(fields, paramField{
				key:   key,
				index: []int{i, j},
				spec:  spec,
			})
			specByKey[key] = spec
			keyByNamespace[namespace] = key
		}
	}
	Specs = make([]ParamSpec, 0, len(fields))
	for _, field := range fields {
		Specs = append(Specs, field.spec)
	}
	// 外部取值空间必须命中已声明的参数键，避免登记表与 Settings 漂移（改键后遗留旧条目）
	for key := range externalValueSpaces {
		if _, ok := specByKey[key]; !ok {
			panic("ai: external value space declared for unknown parameter: " + key)
		}
	}
}

// kindOfType 把字段类型映射为参数类型：Text 为多行文本，其余具名 string 类型（封闭取值）与
// string 同属 string；未支持的类型返回 ok=false。
func kindOfType(t reflect.Type) (ParamKind, bool) {
	switch {
	case t == reflect.TypeFor[Text]():
		return ParamKindText, true
	case t.Kind() == reflect.String:
		return ParamKindString, true
	case t == reflect.TypeFor[int]():
		return ParamKindInt, true
	case t == reflect.TypeFor[float64]():
		return ParamKindFloat, true
	case t == reflect.TypeFor[bool]():
		return ParamKindBool, true
	default:
		return "", false
	}
}
