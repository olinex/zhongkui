// Package apitree 提供了 HTTP API 树结构的构建与分析功能。
// 本文件定义了值类型（ValueType）系统，用于识别、分类和比较
// HTTP 请求/响应中的各种数据类型，包括基础类型（整数、浮点数、字符串等）
// 和特殊语义类型（MD5、SHA、UUID、日期、国家代码等）。
package http

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"

	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// ValueType 是值类型的底层表示，使用 int64 作为基础类型。
// 所有值类型常量均基于此类型定义，分为两个区间：
//   - 特殊语义类型区间: [1, V_SPEC_MAX)，用于识别具有特定语义的字符串值
//   - 基础类型区间: [V_SPEC_MAX+1, V_BASE_MAX]，用于表示 Go 语言的内置数据类型
type ValueType = int64

// BITMAP_SIZE 定义了位图的大小，用于 CalBitmapPosition 函数中
// 将 MD5 哈希值映射到有限的位图位置范围内。
const (
	BITMAP_SIZE = 4096
)

// 以下常量定义了特殊语义类型的值类型标识。
// 这些类型用于识别字符串中具有特定语义的值，如哈希摘要、编码格式、
// 时间格式、ISO/RFC 标准代码等。
// 值从 1 开始递增，到 V_SPEC_MAX 为止。
const (
	// V_FIX 表示固定路径段（如 URL 路径中的固定部分 /api/users 中的 "api" 和 "users"）
	V_FIX ValueType = iota + 1

	// V_MD5 表示 MD5 哈希值（32 位十六进制字符串）
	V_MD5
	// V_SHA1 表示 SHA-1 哈希值（40 位十六进制字符串）
	V_SHA1
	// V_SHA256 表示 SHA-256 哈希值（64 位十六进制字符串）
	V_SHA256
	// V_HEX 表示通用十六进制字符串
	V_HEX

	// V_UUID 表示 UUID/GUID 标识符
	V_UUID

	// V_BASE32 表示 Base32 编码字符串
	V_BASE32
	// V_BASE64 表示 Base64 编码字符串
	V_BASE64

	// V_DATE 表示日期值（支持多种日期格式）
	V_DATE
	// V_DATETIME 表示日期时间值（包含日期和时间部分）
	V_DATETIME
	// V_YEAR_QUARTER 表示年份-季度格式（如 "2024-Q1"）
	V_YEAR_QUARTER
	// V_YEAR_WEEK 表示年份-周数格式（如 "2024-W01"）
	V_YEAR_WEEK

	// V_COUNTRY 表示 ISO 3166-1 国家代码（如 "CN"、"USA"）
	V_COUNTRY
	// V_LANGUAGE 表示 ISO 639-2 语言代码（如 "zho"、"eng"）
	V_LANGUAGE
	// V_CURRENCY 表示 ISO 4217 货币代码（如 "CNY"、"USD"）
	V_CURRENCY
	// V_SCRIPT 表示 ISO 15924 文字脚本代码（如 "Hani"、"Latn"）
	V_SCRIPT

	// V_LOCALE 表示 RFC 1766/4646 区域设置标识（如 "zh-CN"、"en-US"）
	V_LOCALE

	// V_FILENAME_EXTENSION 表示文件扩展名（如 "txt"、"json"）
	V_FILENAME_EXTENSION

	// V_SLUG 表示 slug 格式字符串（小写字母、数字与连字符/下划线的组合，如 "my-post-title"）
	V_SLUG

	// V_SPEC_MAX 是特殊语义类型区间的上界，用于分隔特殊类型和基础类型
	V_SPEC_MAX = 1000
)

// 以下常量定义了基础数据类型的值类型标识。
// 这些类型对应 Go 语言的内置数据类型，用于识别运行时值的基本类型。
// 值从 V_SPEC_MAX+1 开始递增。
const (
	// V_EMPTY 表示空值（未初始化或缺失的值）
	V_EMPTY ValueType = iota + V_SPEC_MAX + 1
	// V_NULL 表示 nil 值
	V_NULL
	// V_BOOL 表示布尔值
	V_BOOL
	// V_INT 表示整数值（包括有符号和无符号整数）
	V_INT
	// V_FLOAT 表示浮点数值（包括 float32 和 float64）
	V_FLOAT
	// V_STRING 表示字符串值
	V_STRING
	// V_UNKNOWN 表示无法识别的未知类型
	V_UNKNOWN = V_SPEC_MAX + 99
	// V_BASE_MAX 是基础类型区间的上界
	V_BASE_MAX = V_SPEC_MAX + 100
)

// valueTypeUpgradeRelationship 定义了两个不同值类型之间的升格（升级）关系。
// 当同一 API 参数在不同请求中呈现出不同的值类型时，需要通过升格规则
// 将它们统一到一个兼容的类型。
//
// 映射的 key 是由两个值类型组成的数组 [较小类型, 较大类型]，
// 映射的 value 是升格后的目标类型。
//
// 升格规则的核心原则：
//   - 更具体的类型向更通用的类型升格（如 V_MD5 -> V_HEX -> V_STRING）
//   - 窄类型向宽类型升格（如 V_INT -> V_FLOAT）
//   - 升格结果必须是参与升格的两种类型之一
//
// 约束：key 中左值（key[0]）必须小于右值（key[1]），由 init 函数校验。
var (
	valueTypeUpgradeRelationship = map[[2]ValueType]ValueType{
		// md5 -> hex 或 string
		{V_MD5, V_HEX}:    V_HEX,
		{V_MD5, V_STRING}: V_STRING,
		// sha1 -> hex 或 string
		{V_SHA1, V_HEX}:    V_HEX,
		{V_SHA1, V_STRING}: V_STRING,
		// sha256 -> hex 或 string
		{V_SHA256, V_HEX}:    V_HEX,
		{V_SHA256, V_STRING}: V_STRING,
		// hex -> string
		{V_HEX, V_STRING}: V_STRING,
		// uuid -> string
		{V_UUID, V_STRING}: V_STRING,
		// base32 -> string
		{V_BASE32, V_STRING}: V_STRING,
		// base64 -> string
		{V_BASE64, V_STRING}: V_STRING,
		// date -> string
		{V_DATE, V_STRING}: V_STRING,
		// datetime -> string
		{V_DATETIME, V_STRING}: V_STRING,
		// quarter -> string
		{V_YEAR_QUARTER, V_STRING}: V_STRING,
		// week -> string
		{V_YEAR_WEEK, V_STRING}: V_STRING,
		// country -> string
		{V_COUNTRY, V_STRING}: V_STRING,
		// language -> string
		{V_LANGUAGE, V_STRING}: V_STRING,
		// currency -> string
		{V_CURRENCY, V_STRING}: V_STRING,
		// script language -> string
		{V_SCRIPT, V_STRING}: V_STRING,
		// locale -> slug 或 string
		{V_LOCALE, V_SLUG}:   V_SLUG,
		{V_LOCALE, V_STRING}: V_STRING,
		// filename extension -> string
		{V_FILENAME_EXTENSION, V_STRING}: V_STRING,
		// slug -> string
		{V_SLUG, V_STRING}: V_STRING,
		// bool -> string
		{V_BOOL, V_STRING}: V_STRING,
		// int -> float 或 string
		{V_INT, V_FLOAT}:  V_FLOAT,
		{V_INT, V_STRING}: V_STRING,
		// float -> string
		{V_FLOAT, V_STRING}: V_STRING,
	}
)

// MatchLabel 返回值类型对应的人类可读标签字符串。
// 标签格式为尖括号包裹的类型名称，如 "<int>"、"<md5>" 等，
// 用于日志输出和调试显示。
//
// 参数：
//   - vtype: 值类型标识
//
// 返回值：
//   - string: 对应的标签字符串
//
// 注意：如果传入不支持的值类型，函数会触发 panic。
func MatchLabel(vtype ValueType) string {
	switch vtype {
	case V_EMPTY:
		return "<empty>"
	case V_NULL:
		return "<nil>"
	case V_BOOL:
		return "<bool>"
	case V_INT:
		return "<int>"
	case V_FLOAT:
		return "<float>"
	case V_STRING:
		return "<str>"
	case V_UNKNOWN:
		return "<unknown>"
	case V_FIX:
		return "<fix>"
	case V_MD5:
		return "<md5>"
	case V_SHA1:
		return "<sha1>"
	case V_SHA256:
		return "<sha256>"
	case V_HEX:
		return "<hex>"
	case V_UUID:
		return "<uuid>"
	case V_BASE32:
		return "<base32>"
	case V_BASE64:
		return "<base64>"
	case V_DATE:
		return "<date>"
	case V_DATETIME:
		return "<datetime>"
	case V_YEAR_QUARTER:
		return "<year_quarter>"
	case V_YEAR_WEEK:
		return "<year_week>"
	case V_COUNTRY:
		return "<country>"
	case V_LANGUAGE:
		return "<language>"
	case V_CURRENCY:
		return "<currency>"
	case V_SCRIPT:
		return "<script>"
	case V_LOCALE:
		return "<locale>"
	case V_FILENAME_EXTENSION:
		return "<filename_extension>"
	case V_SLUG:
		return "<slug>"
	default:
		panic(fmt.Sprintf(`Unsupported value type %d`, vtype))
	}
}

// CalBitmapPosition 计算给定字符串值在位图中的位置。
// 使用 MD5 哈希算法将任意字符串映射到 [0, BITMAP_SIZE) 范围内的位图位置，
// 用于快速判断某个值是否可能出现在给定的数据集中（布隆过滤器原理）。
//
// 算法步骤：
//  1. 对输入字符串计算 MD5 哈希值（128 位）
//  2. 取哈希值的前 4 个字节，按大端序解读为 uint32
//  3. 对 BITMAP_SIZE 取模，得到最终的位图位置
//
// 参数：
//   - value: 需要计算位图位置的字符串值
//
// 返回值：
//   - uint32: 位图位置，范围 [0, BITMAP_SIZE)
func CalBitmapPosition(value string) uint32 {
	hash := md5.Sum([]byte(value))
	return binary.BigEndian.Uint32(hash[:4]) % BITMAP_SIZE
}

// SegmentVTypeRecognize 识别 URL 路径段或参数值的语义类型。
// 通过一系列优先级递减的类型检测，将字符串值归类为最具体的值类型。
//
// 检测优先级（从高到低）：
//  1. 基础类型：布尔值、整数值、浮点数值
//  2. 时间类型：日期、日期时间、年份季度、年份周数
//  3. ISO 标准代码：国家代码(ISO 3166-1)、语言代码(ISO 639-2)、货币代码(ISO 4217)、文字脚本代码(ISO 15924)
//  4. RFC 标准代码：区域设置标识(RFC 1766/4646)
//  5. 集合类型：文件扩展名
//  6. 十六进制类型：根据长度区分 MD5(32位)、SHA1(40位)、SHA256(64位)、通用 HEX
//  7. Slug 类型：小写字母数字与连字符/下划线的组合
//  8. 兜底类型：V_STRING（无法识别为以上任何类型的字符串）
//
// 参数：
//   - segment: 需要识别类型的字符串值
//
// 返回值：
//   - ValueType: 识别出的值类型标识
func SegmentVTypeRecognize(segment string) ValueType {
	if validator.IsBool(segment) {
		return V_BOOL
	} else if validator.IsInt(segment) {
		return V_INT
	} else if validator.IsFloat(segment) {
		return V_FLOAT
	}
	if validator.IsDate(segment) {
		return V_DATE
	} else if validator.IsDatetime(segment) {
		return V_DATETIME
	} else if validator.IsYearQuarter(segment) {
		return V_YEAR_QUARTER
	} else if validator.IsYearWeek(segment) {
		return V_YEAR_WEEK
	}
	if validator.IsCodesISO31661(segment) {
		return V_COUNTRY
	} else if validator.IsCodesISO6392(segment) {
		return V_LANGUAGE
	} else if validator.IsCodesISO4217(segment) {
		return V_CURRENCY
	} else if validator.IsCodeISO15924(segment) {
		return V_SCRIPT
	}
	if validator.IsCodesRFC1766(segment) || validator.IsCodesRFC4646(segment) {
		return V_LOCALE
	}
	if validator.IsCodesFilenameExtension(segment) {
		return V_FILENAME_EXTENSION
	}
	if validator.IsHex(segment) {
		switch len(segment) {
		case 32:
			return V_MD5
		case 40:
			return V_SHA1
		case 64:
			return V_SHA256
		default:
			return V_HEX
		}
	}
	if validator.IsSlug(segment) {
		return V_SLUG
	} else {
		return V_STRING
	}
}

// VTypeMixin 计算两个不同值类型的混合（升格）结果。
// 当同一 API 参数在不同请求中呈现不同的值类型时，
// 通过升格规则找到两者兼容的目标类型。
//
// 函数会自动将输入的两个类型按大小排序，确保 key[0] <= key[1]，
// 因此调用时无需关心参数顺序。
//
// 参数：
//   - left:  第一个值类型
//   - right: 第二个值类型
//
// 返回值：
//   - ValueType: 升格后的目标类型；如果不存在升格关系则返回 V_EMPTY
//   - bool: 是否存在升格关系
func VTypeMixin(left, right ValueType) (ValueType, bool) {
	index := [2]ValueType{left, right}
	if left > right {
		index[0] = right
		index[1] = left
	}
	if result, ok := valueTypeUpgradeRelationship[index]; ok {
		return result, true
	} else {
		return V_EMPTY, false
	}
}

// VTypeInclude 判断 main 类型是否"包含"sub 类型。
// 类型包含意味着 sub 类型可以安全地升格为 main 类型，
// 即 main 类型是 sub 类型的超集。
//
// 判断逻辑：
//   - 如果任一类型为 V_EMPTY，返回 false（空类型不参与包含关系）
//   - 如果两个类型相同，返回 true（类型自包含）
//   - 如果两者存在升格关系，且升格结果等于 main，返回 true
//   - 其他情况返回 false
//
// 示例：
//   - VTypeInclude(V_STRING, V_INT) == true   // INT 可以升格为 STRING，STRING 包含 INT
//   - VTypeInclude(V_INT, V_STRING) == false   // STRING 不能降格为 INT
//   - VTypeInclude(V_FLOAT, V_INT) == true     // INT 可以升格为 FLOAT，FLOAT 包含 INT
//
// 参数：
//   - main: 主类型（被判断是否包含子类型的类型）
//   - sub:  子类型（被判断是否可被主类型包含的类型）
//
// 返回值：
//   - bool: main 是否包含 sub
func VTypeInclude(main, sub ValueType) bool {
	if main == V_EMPTY || sub == V_EMPTY {
		return false
	}
	if main == sub {
		return true
	}
	if targetType, ok := VTypeMixin(main, sub); ok {
		return targetType == main
	}
	return false
}

// init 在包初始化时校验 valueTypeUpgradeRelationship 映射的完整性。
// 确保以下约束条件成立：
//  1. 每个 key 的左值（key[0]）必须小于右值（key[1]），保证查找时顺序一致
//  2. 升格结果（value）必须是参与升格的两种类型之一，保证升格的类型安全性
//
// 如果约束不满足，函数会触发 panic，阻止程序以错误的类型关系启动。
func init() {
	for key, vtype := range valueTypeUpgradeRelationship {
		if key[0] > key[1] {
			panic(fmt.Sprintf(`Key[0] (%d) must greater than key[1] (%d) in value type upgrade relationship`, key[0], key[1]))
		} else if vtype != key[0] && vtype != key[1] {
			panic(fmt.Sprintf(`Value %d must be one of the key item %v`, vtype, key))
		}
	}
}
