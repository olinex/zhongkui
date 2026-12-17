// Package apitree 提供了 HTTP API 树结构的构建与分析功能。
// 本文件定义了值类型（ValueType）系统，用于识别、分类和比较
// HTTP 请求/响应中的各种数据类型，包括基础类型（整数、浮点数、字符串等）
// 和特殊语义类型（MD5、SHA、UUID、日期、国家代码等）。
package http

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// 值类型的具体取值直接引用平台模型层常量（枚举类 apiValueType）：
// models.ValueTypeFix、models.ValueTypeMD5、…、models.ValueTypeSlug（特殊语义类型），
// 以及 models.ValueTypeEmpty、…、models.ValueTypeString、models.ValueTypeUnknown（基础类型）。
// 本包只保留区间边界常量 V_SPEC_MAX / V_BASE_MAX。

// BITMAP_SIZE 定义了位图的大小，用于 CalBitmapPosition 函数中
// 将 MD5 哈希值映射到有限的位图位置范围内。
const (
	BITMAP_SIZE = 4096
)

// V_SPEC_MAX 是特殊语义类型区间的上界，用于分隔特殊类型和基础类型
const (
	V_SPEC_MAX = 1000
)

// 以下常量定义基础类型区间的上界。
// 值从 V_SPEC_MAX+1 开始递增。
const (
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
//   - 更具体的类型向更通用的类型升格（如 models.ValueTypeMD5 -> models.ValueTypeHex -> models.ValueTypeString）
//   - 窄类型向宽类型升格（如 models.ValueTypeInt -> models.ValueTypeFloat）
//   - 升格结果必须是参与升格的两种类型之一
//
// 约束：key 中左值（key[0]）必须小于右值（key[1]），由 init 函数校验。
var (
	valueTypeUpgradeRelationship = map[[2]models.ValueType]models.ValueType{
		// md5 -> hex 或 string
		{models.ValueTypeMD5, models.ValueTypeHex}:    models.ValueTypeHex,
		{models.ValueTypeMD5, models.ValueTypeString}: models.ValueTypeString,
		// sha1 -> hex 或 string
		{models.ValueTypeSHA1, models.ValueTypeHex}:    models.ValueTypeHex,
		{models.ValueTypeSHA1, models.ValueTypeString}: models.ValueTypeString,
		// sha256 -> hex 或 string
		{models.ValueTypeSHA256, models.ValueTypeHex}:    models.ValueTypeHex,
		{models.ValueTypeSHA256, models.ValueTypeString}: models.ValueTypeString,
		// hex -> string
		{models.ValueTypeHex, models.ValueTypeString}: models.ValueTypeString,
		// uuid -> string
		{models.ValueTypeUUID, models.ValueTypeString}: models.ValueTypeString,
		// base32 -> string
		{models.ValueTypeBase32, models.ValueTypeString}: models.ValueTypeString,
		// base64 -> string
		{models.ValueTypeBase64, models.ValueTypeString}: models.ValueTypeString,
		// date -> string
		{models.ValueTypeDate, models.ValueTypeString}: models.ValueTypeString,
		// datetime -> string
		{models.ValueTypeDateTime, models.ValueTypeString}: models.ValueTypeString,
		// quarter -> string
		{models.ValueTypeYearQuarter, models.ValueTypeString}: models.ValueTypeString,
		// week -> string
		{models.ValueTypeYearWeek, models.ValueTypeString}: models.ValueTypeString,
		// country -> string
		{models.ValueTypeCountry, models.ValueTypeString}: models.ValueTypeString,
		// language -> string
		{models.ValueTypeLanguage, models.ValueTypeString}: models.ValueTypeString,
		// currency -> string
		{models.ValueTypeCurrency, models.ValueTypeString}: models.ValueTypeString,
		// script language -> string
		{models.ValueTypeScript, models.ValueTypeString}: models.ValueTypeString,
		// locale -> slug 或 string
		{models.ValueTypeLocale, models.ValueTypeSlug}:   models.ValueTypeSlug,
		{models.ValueTypeLocale, models.ValueTypeString}: models.ValueTypeString,
		// filename extension -> string
		{models.ValueTypeFilenameExtension, models.ValueTypeString}: models.ValueTypeString,
		// slug -> string
		{models.ValueTypeSlug, models.ValueTypeString}: models.ValueTypeString,
		// bool -> string
		{models.ValueTypeBool, models.ValueTypeString}: models.ValueTypeString,
		// int -> float 或 string
		{models.ValueTypeInt, models.ValueTypeFloat}:  models.ValueTypeFloat,
		{models.ValueTypeInt, models.ValueTypeString}: models.ValueTypeString,
		// float -> string
		{models.ValueTypeFloat, models.ValueTypeString}: models.ValueTypeString,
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
func MatchLabel(vtype models.ValueType) string {
	switch vtype {
	case models.ValueTypeEmpty:
		return "<empty>"
	case models.ValueTypeNull:
		return "<nil>"
	case models.ValueTypeBool:
		return "<bool>"
	case models.ValueTypeInt:
		return "<int>"
	case models.ValueTypeFloat:
		return "<float>"
	case models.ValueTypeString:
		return "<str>"
	case models.ValueTypeUnknown:
		return "<unknown>"
	case models.ValueTypeFix:
		return "<fix>"
	case models.ValueTypeMD5:
		return "<md5>"
	case models.ValueTypeSHA1:
		return "<sha1>"
	case models.ValueTypeSHA256:
		return "<sha256>"
	case models.ValueTypeHex:
		return "<hex>"
	case models.ValueTypeUUID:
		return "<uuid>"
	case models.ValueTypeBase32:
		return "<base32>"
	case models.ValueTypeBase64:
		return "<base64>"
	case models.ValueTypeDate:
		return "<date>"
	case models.ValueTypeDateTime:
		return "<datetime>"
	case models.ValueTypeYearQuarter:
		return "<year_quarter>"
	case models.ValueTypeYearWeek:
		return "<year_week>"
	case models.ValueTypeCountry:
		return "<country>"
	case models.ValueTypeLanguage:
		return "<language>"
	case models.ValueTypeCurrency:
		return "<currency>"
	case models.ValueTypeScript:
		return "<script>"
	case models.ValueTypeLocale:
		return "<locale>"
	case models.ValueTypeFilenameExtension:
		return "<filename_extension>"
	case models.ValueTypeSlug:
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
//  8. 兜底类型：models.ValueTypeString（无法识别为以上任何类型的字符串）
//
// 参数：
//   - segment: 需要识别类型的字符串值
//
// 返回值：
//   - ValueType: 识别出的值类型标识
func SegmentVTypeRecognize(segment string) models.ValueType {
	if validator.IsBool(segment) {
		return models.ValueTypeBool
	} else if validator.IsInt(segment) {
		return models.ValueTypeInt
	} else if validator.IsFloat(segment) {
		return models.ValueTypeFloat
	}
	if validator.IsDate(segment) {
		return models.ValueTypeDate
	} else if validator.IsDatetime(segment) {
		return models.ValueTypeDateTime
	} else if validator.IsYearQuarter(segment) {
		return models.ValueTypeYearQuarter
	} else if validator.IsYearWeek(segment) {
		return models.ValueTypeYearWeek
	}
	if validator.IsCodesISO31661(segment) {
		return models.ValueTypeCountry
	} else if validator.IsCodesISO6392(segment) {
		return models.ValueTypeLanguage
	} else if validator.IsCodesISO4217(segment) {
		return models.ValueTypeCurrency
	} else if validator.IsCodeISO15924(segment) {
		return models.ValueTypeScript
	}
	if validator.IsCodesRFC1766(segment) || validator.IsCodesRFC4646(segment) {
		return models.ValueTypeLocale
	}
	if validator.IsCodesFilenameExtension(segment) {
		return models.ValueTypeFilenameExtension
	}
	if validator.IsHex(segment) {
		switch len(segment) {
		case 32:
			return models.ValueTypeMD5
		case 40:
			return models.ValueTypeSHA1
		case 64:
			return models.ValueTypeSHA256
		default:
			return models.ValueTypeHex
		}
	}
	if validator.IsSlug(segment) {
		return models.ValueTypeSlug
	} else {
		return models.ValueTypeString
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
//   - ValueType: 升格后的目标类型；如果不存在升格关系则返回 models.ValueTypeEmpty
//   - bool: 是否存在升格关系
func VTypeMixin(left, right models.ValueType) (models.ValueType, bool) {
	index := [2]models.ValueType{left, right}
	if left > right {
		index[0] = right
		index[1] = left
	}
	if result, ok := valueTypeUpgradeRelationship[index]; ok {
		return result, true
	} else {
		return models.ValueTypeEmpty, false
	}
}

// VTypeInclude 判断 main 类型是否"包含"sub 类型。
// 类型包含意味着 sub 类型可以安全地升格为 main 类型，
// 即 main 类型是 sub 类型的超集。
//
// 判断逻辑：
//   - 如果任一类型为 models.ValueTypeEmpty，返回 false（空类型不参与包含关系）
//   - 如果两个类型相同，返回 true（类型自包含）
//   - 如果两者存在升格关系，且升格结果等于 main，返回 true
//   - 其他情况返回 false
//
// 示例：
//   - VTypeInclude(models.ValueTypeString, models.ValueTypeInt) == true   // INT 可以升格为 STRING，STRING 包含 INT
//   - VTypeInclude(models.ValueTypeInt, models.ValueTypeString) == false   // STRING 不能降格为 INT
//   - VTypeInclude(models.ValueTypeFloat, models.ValueTypeInt) == true     // INT 可以升格为 FLOAT，FLOAT 包含 INT
//
// 参数：
//   - main: 主类型（被判断是否包含子类型的类型）
//   - sub:  子类型（被判断是否可被主类型包含的类型）
//
// 返回值：
//   - bool: main 是否包含 sub
func VTypeInclude(main, sub models.ValueType) bool {
	if main == models.ValueTypeEmpty || sub == models.ValueTypeEmpty {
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
