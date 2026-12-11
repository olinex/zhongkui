// Package apitree 提供了 HTTP API 树结构的构建与分析功能。
// 本文件把 API 树的节点类型、值类型与协议标识注册为枚举类 apiNodeType / apiValueType / apiProtocol，
// 使这三套取值空间经枚举注册表统一下发给前端：前端只按符号名取文案与颜色，
// 结构性判断（方法节点、名称集合节点、V_FIX）先由枚举条目把符号名解析为数值再比较，
// 因此节点类型或值类型插入新常量导致的数值位移不需要改前端。
//
// 取值空间即本包的 N_* / V_* 常量与 ProtocolHTTP1 / ProtocolHTTP2 常量，
// 节点类型与值类型的 key 取符号名（不含尖括号，可作为 i18n 键的一段），value 取常量的十进制字符串
// （数据库列 n_type / v_type 的存储值）；协议标识的 key 与 value 相同，均为协议标识字符串
// （ClickHouse protocol 列的存储值）。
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
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// apiNodeTypeItems 是节点类型的「符号名 → 数值常量」清单，顺序与常量声明顺序一致。
var apiNodeTypeItems = []struct {
	key   string
	value NodeType
}{
	{"root", N_ROOT},
	{"tenant", N_TENANT},
	{"endpoint", N_ENDPOINT},
	{"segment", N_SEGMENT},
	{"protocol", N_PROTOCOL},
	{"method", N_METHOD},
	{"query", N_QUERY},
	{"reqHeader", N_REQ_HEADER},
	{"statusCode", N_RSP_STATUS_CODE},
	{"rspHeader", N_RSP_HEADER},
}

// apiValueTypeItems 是值类型的「符号名 → 数值常量」清单。
// key 与后端 MatchLabel 的标签含义一一对应（如 fix 对应 "<fix>"），但不含尖括号，
// 以保证枚举类内的 key 可以直接拼成 i18n 键 enum.apiValueType.<key>。
var apiValueTypeItems = []struct {
	key   string
	value ValueType
}{
	{"fix", V_FIX},
	{"md5", V_MD5},
	{"sha1", V_SHA1},
	{"sha256", V_SHA256},
	{"hex", V_HEX},
	{"uuid", V_UUID},
	{"base32", V_BASE32},
	{"base64", V_BASE64},
	{"date", V_DATE},
	{"datetime", V_DATETIME},
	{"yearQuarter", V_YEAR_QUARTER},
	{"yearWeek", V_YEAR_WEEK},
	{"country", V_COUNTRY},
	{"language", V_LANGUAGE},
	{"currency", V_CURRENCY},
	{"script", V_SCRIPT},
	{"locale", V_LOCALE},
	{"filenameExtension", V_FILENAME_EXTENSION},
	{"slug", V_SLUG},
	{"empty", V_EMPTY},
	{"nil", V_NULL},
	{"bool", V_BOOL},
	{"int", V_INT},
	{"float", V_FLOAT},
	{"string", V_STRING},
	{"unknown", V_UNKNOWN},
}

// entriesOf 把「符号名 → 数值常量」清单转换为枚举条目（value 为常量的十进制字符串）。
// NodeType 与 ValueType 都是 int64 的别名，两份清单共用同一份转换逻辑。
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

// apiProtocolValues 是协议标识的取值序列，直接复用 ProtocolHTTP1 / ProtocolHTTP2 常量，
// 不在注册处重抄字面量。协议标识的 key 与 value 相同（均为 http1 / http2），
// 故经 enum.EntriesOf 生成条目，使该枚举类的取值空间与 ClickHouse protocol 列的存储值同源。
var apiProtocolValues = []string{
	ProtocolHTTP1,
	ProtocolHTTP2,
}

// init 注册 apiNodeType、apiValueType 与 apiProtocol 三个枚举类。
// 取值空间均在本包就地声明，故在 init 中快照条目（enum.Register），
// 与包内常量的声明顺序无关。
func init() {
	enum.Register(enum.Type{Name: "apiNodeType", Entries: entriesOf(apiNodeTypeItems)})
	enum.Register(enum.Type{Name: "apiValueType", Entries: entriesOf(apiValueTypeItems)})
	enum.Register(enum.Type{Name: "apiProtocol", Entries: enum.EntriesOf(apiProtocolValues)})
}
