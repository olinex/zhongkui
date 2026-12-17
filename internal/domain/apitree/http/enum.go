// Package apitree 提供了 HTTP API 树结构的构建与分析功能。
// 本文件把 API 树的节点类型与值类型注册为枚举类 apiNodeType / apiValueType，
// 使这三套取值空间经枚举注册表统一下发给前端：前端只按符号名取文案与颜色，
// 结构性判断（方法节点、名称集合节点、models.ValueTypeFix）先由枚举条目把符号名解析为数值再比较，
// 因此节点类型或值类型插入新常量导致的数值位移不需要改前端。协议标识（apiProtocol）的类型、取值与
// 注册均归平台模型层（internal/models/enum.go）。
//
// 取值空间即平台模型层的 models.NodeType* / models.ValueType* 常量，
// 节点类型与值类型的 key 取符号名（不含尖括号，可作为 i18n 键的一段），value 取常量的十进制字符串
// （数据库列 n_type / v_type 的存储值）。
//
// 视图层不把 nType / vType 写进 search.toml 的 [[enums]]：api-tree/children 的 bodyOutput 是
// ApiTreeChildrenOut，节点字段位于其 children 嵌套切片元素 ApiTreeNodeOut 上，而 meta 自省
// 只反射 bodyOutput 的体层字段，绑定后 OPTIONS 也不会下发 enumType。前端因此直接从枚举类
// store 按符号名解析这两个字段，不依赖接口元信息。
package http

import (
	// 标准库
	"strconv"

	// 项目内部

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// apiNodeTypeItems 是节点类型的「符号名 → 数值常量」清单，顺序与常量声明顺序一致。
var apiNodeTypeItems = []struct {
	key   string
	value int64
}{
	{"root", models.NodeTypeRoot},
	{"tenant", models.NodeTypeTenant},
	{"endpoint", models.NodeTypeEndpoint},
	{"segment", models.NodeTypeSegment},
	{"protocol", models.NodeTypeProtocol},
	{"method", models.NodeTypeMethod},
	{"query", models.NodeTypeQuery},
	{"reqHeader", models.NodeTypeRequestHeader},
	{"statusCode", models.NodeTypeResponseStatusCode},
	{"rspHeader", models.NodeTypeResponseHeader},
}

// apiValueTypeItems 是值类型的「符号名 → 数值常量」清单。
// key 与后端 MatchLabel 的标签含义一一对应（如 fix 对应 "<fix>"），但不含尖括号，
// 以保证枚举类内的 key 可以直接拼成 i18n 键 enum.apiValueType.<key>。
var apiValueTypeItems = []struct {
	key   string
	value int64
}{
	{"fix", models.ValueTypeFix},
	{"md5", models.ValueTypeMD5},
	{"sha1", models.ValueTypeSHA1},
	{"sha256", models.ValueTypeSHA256},
	{"hex", models.ValueTypeHex},
	{"uuid", models.ValueTypeUUID},
	{"base32", models.ValueTypeBase32},
	{"base64", models.ValueTypeBase64},
	{"date", models.ValueTypeDate},
	{"datetime", models.ValueTypeDateTime},
	{"yearQuarter", models.ValueTypeYearQuarter},
	{"yearWeek", models.ValueTypeYearWeek},
	{"country", models.ValueTypeCountry},
	{"language", models.ValueTypeLanguage},
	{"currency", models.ValueTypeCurrency},
	{"script", models.ValueTypeScript},
	{"locale", models.ValueTypeLocale},
	{"filenameExtension", models.ValueTypeFilenameExtension},
	{"slug", models.ValueTypeSlug},
	{"empty", models.ValueTypeEmpty},
	{"nil", models.ValueTypeNull},
	{"bool", models.ValueTypeBool},
	{"int", models.ValueTypeInt},
	{"float", models.ValueTypeFloat},
	{"string", models.ValueTypeString},
	{"unknown", models.ValueTypeUnknown},
}

// entriesOf 把「符号名 → 数值常量」清单转换为枚举条目（value 为常量的十进制字符串）。
// models.NodeType 与 models.ValueType 都是 int64 的具名类型，其取值清单统一以 int64 承载后共用同一份转换逻辑。
func entriesOf(items []struct {
	key   string
	value int64
}) []enum.Entry {
	entries := make([]enum.Entry, 0, len(items))
	for _, item := range items {
		entries = append(entries, enum.Entry{Key: item.key, Value: strconv.FormatInt(item.value, 10)})
	}
	return entries
}

// init 注册 apiNodeType 与 apiValueType 两个枚举类。
// 取值空间均在本包就地声明，故在 init 中快照条目（enum.Register），
// 与包内常量的声明顺序无关。
func init() {
	enum.Register(enum.Type{Name: "apiNodeType", Entries: entriesOf(apiNodeTypeItems)})
	enum.Register(enum.Type{Name: "apiValueType", Entries: entriesOf(apiValueTypeItems)})
}
