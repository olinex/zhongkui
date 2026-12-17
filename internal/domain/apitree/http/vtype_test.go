package http

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
)

// TestCalBitmapPosition 测试 CalBitmapPosition 函数
// 验证字符串值到位图位置的映射是否正确、一致且在有效范围内
func TestCalBitmapPosition(t *testing.T) {
	Convey("Test CalBitmapPosition function", t, func() {
		Convey("相同输入应返回相同的位图位置", func() {
			value := "test_value_123"
			pos1 := CalBitmapPosition(value)
			pos2 := CalBitmapPosition(value)
			So(pos1, ShouldEqual, pos2)
			So(pos1, ShouldBeLessThan, BITMAP_SIZE)
			So(pos1, ShouldBeGreaterThanOrEqualTo, 0)
		})

		Convey("不同输入应返回不同的位图位置（大概率）", func() {
			pos1 := CalBitmapPosition("value_a")
			pos2 := CalBitmapPosition("value_b")
			So(pos1, ShouldNotEqual, pos2)
			So(pos1, ShouldBeLessThan, BITMAP_SIZE)
			So(pos2, ShouldBeLessThan, BITMAP_SIZE)
		})

		Convey("空字符串应返回有效位图位置", func() {
			pos := CalBitmapPosition("")
			So(pos, ShouldBeLessThan, BITMAP_SIZE)
			So(pos, ShouldBeGreaterThanOrEqualTo, 0)
		})

		Convey("包含特殊字符的字符串应返回有效位图位置", func() {
			testCases := []string{
				"hello world",
				"test@example.com",
				"123-456-7890",
				"中文测试",
				"🚀 emoji test",
				"/api/v1/users",
				"?key=value&foo=bar",
			}
			for _, tc := range testCases {
				pos := CalBitmapPosition(tc)
				So(pos, ShouldBeLessThan, BITMAP_SIZE)
				So(pos, ShouldBeGreaterThanOrEqualTo, 0)
			}
		})

		Convey("超长字符串应返回有效位图位置", func() {
			longString := ""
			for i := 0; i < 1000; i++ {
				longString += "a"
			}
			pos := CalBitmapPosition(longString)
			So(pos, ShouldBeLessThan, BITMAP_SIZE)
			So(pos, ShouldBeGreaterThanOrEqualTo, 0)
		})

		Convey("位图位置应在 [0, BITMAP_SIZE) 范围内", func() {
			for i := 0; i < 100; i++ {
				pos := CalBitmapPosition(string(rune(i)))
				So(pos, ShouldBeLessThan, BITMAP_SIZE)
				So(pos, ShouldBeGreaterThanOrEqualTo, 0)
			}
		})
	})
}

// TestMatchLabel 测试 MatchLabel 函数
// 验证所有值类型都能正确映射到对应的标签字符串
func TestMatchLabel(t *testing.T) {
	Convey("Test MatchLabel function", t, func() {
		Convey("基础类型应返回正确的标签", func() {
			testCases := []struct {
				vtype    models.ValueType
				expected string
			}{
				{models.ValueTypeEmpty, "<empty>"},
				{models.ValueTypeNull, "<nil>"},
				{models.ValueTypeBool, "<bool>"},
				{models.ValueTypeInt, "<int>"},
				{models.ValueTypeFloat, "<float>"},
				{models.ValueTypeString, "<str>"},
				{models.ValueTypeUnknown, "<unknown>"},
				{models.ValueTypeFix, "<fix>"},
			}
			for _, tc := range testCases {
				label := MatchLabel(tc.vtype)
				So(label, ShouldEqual, tc.expected)
			}
		})

		Convey("特殊语义类型应返回正确的标签", func() {
			testCases := []struct {
				vtype    models.ValueType
				expected string
			}{
				{models.ValueTypeMD5, "<md5>"},
				{models.ValueTypeSHA1, "<sha1>"},
				{models.ValueTypeSHA256, "<sha256>"},
				{models.ValueTypeHex, "<hex>"},
				{models.ValueTypeUUID, "<uuid>"},
				{models.ValueTypeBase32, "<base32>"},
				{models.ValueTypeBase64, "<base64>"},
				{models.ValueTypeDate, "<date>"},
				{models.ValueTypeDateTime, "<datetime>"},
				{models.ValueTypeYearQuarter, "<year_quarter>"},
				{models.ValueTypeYearWeek, "<year_week>"},
				{models.ValueTypeCountry, "<country>"},
				{models.ValueTypeLanguage, "<language>"},
				{models.ValueTypeCurrency, "<currency>"},
				{models.ValueTypeScript, "<script>"},
				{models.ValueTypeLocale, "<locale>"},
				{models.ValueTypeFilenameExtension, "<filename_extension>"},
				{models.ValueTypeSlug, "<slug>"},
			}
			for _, tc := range testCases {
				label := MatchLabel(tc.vtype)
				So(label, ShouldEqual, tc.expected)
			}
		})

		Convey("不支持的值类型应触发 panic", func() {
			So(func() {
				MatchLabel(9999)
			}, ShouldPanic)
		})

		Convey("标签格式应为尖括号包裹", func() {
			labels := []string{
				MatchLabel(models.ValueTypeInt),
				MatchLabel(models.ValueTypeString),
				MatchLabel(models.ValueTypeMD5),
				MatchLabel(models.ValueTypeDate),
			}
			for _, label := range labels {
				So(label, ShouldStartWith, "<")
				So(label, ShouldEndWith, ">")
			}
		})
	})
}

// TestSegmentVTypeRecognize 测试 SegmentVTypeRecognize 函数
// 验证各种字符串值能否被正确识别为对应的值类型
func TestSegmentVTypeRecognize(t *testing.T) {
	Convey("Test SegmentVTypeRecognize function", t, func() {
		Convey("应识别布尔值", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"true", models.ValueTypeBool},
				{"false", models.ValueTypeBool},
				{"TRUE", models.ValueTypeBool},
				{"FALSE", models.ValueTypeBool},
				{"True", models.ValueTypeBool},
				{"False", models.ValueTypeBool},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别整数值", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"0", models.ValueTypeInt},
				{"123", models.ValueTypeInt},
				{"-456", models.ValueTypeInt},
				{"9999999999", models.ValueTypeInt},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别浮点数值", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"3.14", models.ValueTypeFloat},
				{"-2.71", models.ValueTypeFloat},
				{"0.0", models.ValueTypeFloat},
				{"1e5", models.ValueTypeFloat},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别日期值", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"2023-01-01", models.ValueTypeDate},
				{"2023-12-31", models.ValueTypeDate},
				{"2020-02-29", models.ValueTypeDate},
				{"2023-01", models.ValueTypeDate},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别日期时间值", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"2023-01-01-12-30-45", models.ValueTypeDateTime},
				{"2023-01-01_12-30-45", models.ValueTypeDateTime},
				{"2023-12-31-23-59-59", models.ValueTypeDateTime},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别年份季度格式", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"2024-Q1", models.ValueTypeYearQuarter},
				{"2024-q2", models.ValueTypeYearQuarter},
				{"2023-Q4", models.ValueTypeYearQuarter},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别年份周数格式", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"2024-W01", models.ValueTypeYearWeek},
				{"2024-w53", models.ValueTypeYearWeek},
				{"2023-W26", models.ValueTypeYearWeek},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 3166-1 国家代码", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"CN", models.ValueTypeCountry},
				{"US", models.ValueTypeCountry},
				{"USA", models.ValueTypeCountry},
				{"CHN", models.ValueTypeCountry},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 639-2 语言代码", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"zh", models.ValueTypeLanguage},
				{"zho", models.ValueTypeLanguage},
				{"en", models.ValueTypeLanguage},
				{"eng", models.ValueTypeLanguage},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 4217 货币代码", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"CNY", models.ValueTypeCurrency},
				{"USD", models.ValueTypeCurrency},
				{"EUR", models.ValueTypeCurrency},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 15924 文字脚本代码", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"Hani", models.ValueTypeScript},
				{"Latn", models.ValueTypeScript},
				{"Cyrl", models.ValueTypeScript},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 RFC 1766/4646 区域设置", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"zh-CN", models.ValueTypeLocale},
				{"en-US", models.ValueTypeLocale},
				{"zh_CN", models.ValueTypeLocale},
				{"en_US", models.ValueTypeLocale},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别文件扩展名", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"json", models.ValueTypeFilenameExtension},
				{"txt", models.ValueTypeFilenameExtension},
				{"html", models.ValueTypeFilenameExtension},
				{"go", models.ValueTypeFilenameExtension},
				{"png", models.ValueTypeFilenameExtension},
				{"zip", models.ValueTypeFilenameExtension},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应根据长度区分不同哈希类型的十六进制字符串", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"d41d8cd98f00b204e9800998ecf8427e", models.ValueTypeMD5},
				{"da39a3ee5e6b4b0d3255bfef95601890afd80709", models.ValueTypeSHA1},
				{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", models.ValueTypeSHA256},
				{"1a2b3c", models.ValueTypeHex},
				{"abcdef0123456789", models.ValueTypeHex},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("UUID 格式由于含连字符会被识别为 Slug", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"550e8400-e29b-41d4-a716-446655440000", models.ValueTypeSlug},
				{"6ba7b810-9dad-11d1-80b4-00c04fd430c8", models.ValueTypeSlug},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("Base32 编码字符串由于未被显式检测将回退为其他类型", func() {
			result := SegmentVTypeRecognize("JBSWY3DPEHPK3PXP")
			So(result, ShouldNotEqual, models.ValueTypeBase32)
		})

		Convey("Base64 编码字符串由于未被显式检测将回退为其他类型", func() {
			result := SegmentVTypeRecognize("SGVsbG8gV29ybGQ=")
			So(result, ShouldNotEqual, models.ValueTypeBase64)
		})

		Convey("应识别 Slug 格式字符串", func() {
			testCases := []struct {
				input    string
				expected models.ValueType
			}{
				{"hello-world", models.ValueTypeSlug},
				{"my_post_title", models.ValueTypeSlug},
				{"test", models.ValueTypeSlug},
				{"a-b-c", models.ValueTypeSlug},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("无法识别的字符串应返回 models.ValueTypeString", func() {
			testCases := []string{
				"Hello World",
				"some random text",
				"UPPERCASE TEXT",
				"hello world foo bar",
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc)
				So(result, ShouldEqual, models.ValueTypeString)
			}
		})

		Convey("类型检测优先级：布尔值应优先于其他类型", func() {
			So(SegmentVTypeRecognize("true"), ShouldEqual, models.ValueTypeBool)
			So(SegmentVTypeRecognize("false"), ShouldEqual, models.ValueTypeBool)
		})

		Convey("类型检测优先级：整数应优先于浮点数", func() {
			So(SegmentVTypeRecognize("42"), ShouldEqual, models.ValueTypeInt)
			So(SegmentVTypeRecognize("0"), ShouldEqual, models.ValueTypeInt)
		})
	})
}

// TestVTypeMixin 测试 VTypeMixin 函数
// 验证两个值类型之间的升格（混合）关系是否正确
func TestVTypeMixin(t *testing.T) {
	Convey("Test VTypeMixin function", t, func() {
		Convey("已知升格关系应返回正确结果", func() {
			testCases := []struct {
				left     models.ValueType
				right    models.ValueType
				expected models.ValueType
				found    bool
			}{
				{models.ValueTypeMD5, models.ValueTypeHex, models.ValueTypeHex, true},
				{models.ValueTypeMD5, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeSHA1, models.ValueTypeHex, models.ValueTypeHex, true},
				{models.ValueTypeSHA256, models.ValueTypeHex, models.ValueTypeHex, true},
				{models.ValueTypeHex, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeUUID, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeBase32, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeBase64, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeDate, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeDateTime, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeYearQuarter, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeYearWeek, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeCountry, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeLanguage, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeCurrency, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeScript, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeLocale, models.ValueTypeSlug, models.ValueTypeSlug, true},
				{models.ValueTypeLocale, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeFilenameExtension, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeSlug, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeBool, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeInt, models.ValueTypeFloat, models.ValueTypeFloat, true},
				{models.ValueTypeInt, models.ValueTypeString, models.ValueTypeString, true},
				{models.ValueTypeFloat, models.ValueTypeString, models.ValueTypeString, true},
			}
			for _, tc := range testCases {
				result, found := VTypeMixin(tc.left, tc.right)
				So(found, ShouldEqual, tc.found)
				if tc.found {
					So(result, ShouldEqual, tc.expected)
				}
			}
		})

		Convey("升格关系应与参数顺序无关", func() {
			testCases := []struct {
				left  models.ValueType
				right models.ValueType
			}{
				{models.ValueTypeMD5, models.ValueTypeHex},
				{models.ValueTypeInt, models.ValueTypeFloat},
				{models.ValueTypeInt, models.ValueTypeString},
				{models.ValueTypeBool, models.ValueTypeString},
				{models.ValueTypeLocale, models.ValueTypeSlug},
			}
			for _, tc := range testCases {
				result1, found1 := VTypeMixin(tc.left, tc.right)
				result2, found2 := VTypeMixin(tc.right, tc.left)
				So(found1, ShouldBeTrue)
				So(found2, ShouldBeTrue)
				So(result1, ShouldEqual, result2)
			}
		})

		Convey("不存在的升格关系应返回 models.ValueTypeEmpty 和 false", func() {
			testCases := []struct {
				left  models.ValueType
				right models.ValueType
			}{
				{models.ValueTypeEmpty, models.ValueTypeString},
				{models.ValueTypeEmpty, models.ValueTypeUnknown},
				{models.ValueTypeBool, models.ValueTypeInt},
				{models.ValueTypeInt, models.ValueTypeBool},
				{models.ValueTypeMD5, models.ValueTypeInt},
				{models.ValueTypeFloat, models.ValueTypeBool},
			}
			for _, tc := range testCases {
				result, found := VTypeMixin(tc.left, tc.right)
				So(found, ShouldBeFalse)
				So(result, ShouldEqual, models.ValueTypeEmpty)
			}
		})

		Convey("相同类型之间的升格关系不存在（除非显式定义）", func() {
			result, found := VTypeMixin(models.ValueTypeString, models.ValueTypeString)
			So(found, ShouldBeFalse)
			So(result, ShouldEqual, models.ValueTypeEmpty)
		})
	})
}

// TestVTypeInclude 测试 VTypeInclude 函数
// 验证类型包含关系的判断逻辑是否正确
func TestVTypeInclude(t *testing.T) {
	Convey("Test VTypeInclude function", t, func() {
		Convey("相同类型应返回 true（类型自包含）", func() {
			testCases := []models.ValueType{
				models.ValueTypeString,
				models.ValueTypeInt,
				models.ValueTypeFloat,
				models.ValueTypeBool,
				models.ValueTypeMD5,
				models.ValueTypeUUID,
				models.ValueTypeDate,
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc, tc), ShouldBeTrue)
			}
		})

		Convey("宽类型应包含窄类型（可升格为宽类型）", func() {
			testCases := []struct {
				main models.ValueType
				sub  models.ValueType
			}{
				{models.ValueTypeString, models.ValueTypeInt},
				{models.ValueTypeString, models.ValueTypeFloat},
				{models.ValueTypeString, models.ValueTypeBool},
				{models.ValueTypeString, models.ValueTypeMD5},
				{models.ValueTypeString, models.ValueTypeSHA1},
				{models.ValueTypeString, models.ValueTypeSHA256},
				{models.ValueTypeString, models.ValueTypeHex},
				{models.ValueTypeString, models.ValueTypeUUID},
				{models.ValueTypeString, models.ValueTypeBase32},
				{models.ValueTypeString, models.ValueTypeBase64},
				{models.ValueTypeString, models.ValueTypeDate},
				{models.ValueTypeString, models.ValueTypeDateTime},
				{models.ValueTypeString, models.ValueTypeSlug},
				{models.ValueTypeString, models.ValueTypeLocale},
				{models.ValueTypeFloat, models.ValueTypeInt},
				{models.ValueTypeHex, models.ValueTypeMD5},
				{models.ValueTypeHex, models.ValueTypeSHA1},
				{models.ValueTypeHex, models.ValueTypeSHA256},
				{models.ValueTypeSlug, models.ValueTypeLocale},
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc.main, tc.sub), ShouldBeTrue)
			}
		})

		Convey("窄类型不应包含宽类型", func() {
			testCases := []struct {
				main models.ValueType
				sub  models.ValueType
			}{
				{models.ValueTypeInt, models.ValueTypeString},
				{models.ValueTypeFloat, models.ValueTypeString},
				{models.ValueTypeBool, models.ValueTypeString},
				{models.ValueTypeMD5, models.ValueTypeString},
				{models.ValueTypeInt, models.ValueTypeFloat},
				{models.ValueTypeMD5, models.ValueTypeHex},
				{models.ValueTypeSHA1, models.ValueTypeHex},
				{models.ValueTypeLocale, models.ValueTypeSlug},
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc.main, tc.sub), ShouldBeFalse)
			}
		})

		Convey("不兼容的类型应返回 false", func() {
			testCases := []struct {
				main models.ValueType
				sub  models.ValueType
			}{
				{models.ValueTypeInt, models.ValueTypeBool},
				{models.ValueTypeBool, models.ValueTypeInt},
				{models.ValueTypeFloat, models.ValueTypeBool},
				{models.ValueTypeBool, models.ValueTypeFloat},
				{models.ValueTypeInt, models.ValueTypeMD5},
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc.main, tc.sub), ShouldBeFalse)
			}
		})

		Convey("models.ValueTypeEmpty 不参与包含关系", func() {
			So(VTypeInclude(models.ValueTypeEmpty, models.ValueTypeString), ShouldBeFalse)
			So(VTypeInclude(models.ValueTypeString, models.ValueTypeEmpty), ShouldBeFalse)
			So(VTypeInclude(models.ValueTypeEmpty, models.ValueTypeEmpty), ShouldBeFalse)
			So(VTypeInclude(models.ValueTypeEmpty, models.ValueTypeUnknown), ShouldBeFalse)
		})
	})
}

// TestConstants 测试值类型常量的定义是否正确
// 验证常量之间的区间关系和边界值
func TestConstants(t *testing.T) {
	Convey("Test constant values", t, func() {
		Convey("BITMAP_SIZE 应为 4096", func() {
			So(BITMAP_SIZE, ShouldEqual, 4096)
		})

		Convey("特殊语义类型区间边界应正确", func() {
			So(V_SPEC_MAX, ShouldEqual, 1000)
			So(models.ValueTypeFix, ShouldEqual, 1)
			So(models.ValueTypeSlug, ShouldBeLessThan, V_SPEC_MAX)
		})

		Convey("基础类型区间边界应正确", func() {
			So(V_BASE_MAX, ShouldEqual, V_SPEC_MAX+100)
			So(models.ValueTypeUnknown, ShouldEqual, V_SPEC_MAX+99)
			So(models.ValueTypeEmpty, ShouldEqual, V_SPEC_MAX+1)
		})

		Convey("特殊语义类型值应全部小于 V_SPEC_MAX", func() {
			specTypes := []models.ValueType{
				models.ValueTypeFix, models.ValueTypeMD5, models.ValueTypeSHA1, models.ValueTypeSHA256, models.ValueTypeHex,
				models.ValueTypeUUID, models.ValueTypeBase32, models.ValueTypeBase64,
				models.ValueTypeDate, models.ValueTypeDateTime, models.ValueTypeYearQuarter, models.ValueTypeYearWeek,
				models.ValueTypeCountry, models.ValueTypeLanguage, models.ValueTypeCurrency, models.ValueTypeScript,
				models.ValueTypeLocale, models.ValueTypeFilenameExtension, models.ValueTypeSlug,
			}
			for _, vtype := range specTypes {
				So(vtype, ShouldBeGreaterThan, 0)
				So(vtype, ShouldBeLessThan, V_SPEC_MAX)
			}
		})

		Convey("基础类型值应全部在 [V_SPEC_MAX+1, V_BASE_MAX] 区间内", func() {
			baseTypes := []models.ValueType{
				models.ValueTypeEmpty, models.ValueTypeNull, models.ValueTypeBool, models.ValueTypeInt, models.ValueTypeFloat,
				models.ValueTypeString, models.ValueTypeUnknown,
			}
			for _, vtype := range baseTypes {
				So(vtype, ShouldBeGreaterThanOrEqualTo, V_SPEC_MAX+1)
				So(vtype, ShouldBeLessThanOrEqualTo, V_BASE_MAX)
			}
		})

		Convey("models.ValueTypeInt 应小于 models.ValueTypeFloat（保证升格方向正确）", func() {
			So(models.ValueTypeInt, ShouldBeLessThan, models.ValueTypeFloat)
		})

		Convey("所有特殊语义类型应按正确顺序递增", func() {
			So(models.ValueTypeFix, ShouldBeLessThan, models.ValueTypeMD5)
			So(models.ValueTypeMD5, ShouldBeLessThan, models.ValueTypeSHA1)
			So(models.ValueTypeSHA1, ShouldBeLessThan, models.ValueTypeSHA256)
			So(models.ValueTypeSHA256, ShouldBeLessThan, models.ValueTypeHex)
			So(models.ValueTypeHex, ShouldBeLessThan, models.ValueTypeUUID)
		})
	})
}

// TestVTypeUpgradeRelationshipIntegrity 测试升格关系映射的完整性
// 验证所有已定义的升格关系满足约束条件
func TestVTypeUpgradeRelationshipIntegrity(t *testing.T) {
	Convey("Test valueTypeUpgradeRelationship integrity", t, func() {
		Convey("所有升格结果应等于参与升格的两种类型之一", func() {
			for key, vtype := range valueTypeUpgradeRelationship {
				So(vtype == key[0] || vtype == key[1], ShouldBeTrue)
			}
		})

		Convey("每个 key 的左值应小于右值", func() {
			for key := range valueTypeUpgradeRelationship {
				So(key[0], ShouldBeLessThan, key[1])
			}
		})

		Convey("升格关系应保持传递性：如 models.ValueTypeMD5 -> models.ValueTypeHex -> models.ValueTypeString", func() {
			mixin1, found1 := VTypeMixin(models.ValueTypeMD5, models.ValueTypeHex)
			So(found1, ShouldBeTrue)
			So(mixin1, ShouldEqual, models.ValueTypeHex)

			mixin2, found2 := VTypeMixin(mixin1, models.ValueTypeString)
			So(found2, ShouldBeTrue)
			So(mixin2, ShouldEqual, models.ValueTypeString)
		})
	})
}
