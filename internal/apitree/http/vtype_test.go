package http

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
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
				vtype    ValueType
				expected string
			}{
				{V_EMPTY, "<empty>"},
				{V_NULL, "<nil>"},
				{V_BOOL, "<bool>"},
				{V_INT, "<int>"},
				{V_FLOAT, "<float>"},
				{V_STRING, "<str>"},
				{V_UNKNOWN, "<unknown>"},
				{V_FIX, "<fix>"},
			}
			for _, tc := range testCases {
				label := MatchLabel(tc.vtype)
				So(label, ShouldEqual, tc.expected)
			}
		})

		Convey("特殊语义类型应返回正确的标签", func() {
			testCases := []struct {
				vtype    ValueType
				expected string
			}{
				{V_MD5, "<md5>"},
				{V_SHA1, "<sha1>"},
				{V_SHA256, "<sha256>"},
				{V_HEX, "<hex>"},
				{V_UUID, "<uuid>"},
				{V_BASE32, "<base32>"},
				{V_BASE64, "<base64>"},
				{V_DATE, "<date>"},
				{V_DATETIME, "<datetime>"},
				{V_YEAR_QUARTER, "<year_quarter>"},
				{V_YEAR_WEEK, "<year_week>"},
				{V_COUNTRY, "<country>"},
				{V_LANGUAGE, "<language>"},
				{V_CURRENCY, "<currency>"},
				{V_SCRIPT, "<script>"},
				{V_LOCALE, "<locale>"},
				{V_FILENAME_EXTENSION, "<filename_extension>"},
				{V_SLUG, "<slug>"},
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
				MatchLabel(V_INT),
				MatchLabel(V_STRING),
				MatchLabel(V_MD5),
				MatchLabel(V_DATE),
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
				expected ValueType
			}{
				{"true", V_BOOL},
				{"false", V_BOOL},
				{"TRUE", V_BOOL},
				{"FALSE", V_BOOL},
				{"True", V_BOOL},
				{"False", V_BOOL},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别整数值", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"0", V_INT},
				{"123", V_INT},
				{"-456", V_INT},
				{"9999999999", V_INT},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别浮点数值", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"3.14", V_FLOAT},
				{"-2.71", V_FLOAT},
				{"0.0", V_FLOAT},
				{"1e5", V_FLOAT},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别日期值", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"2023-01-01", V_DATE},
				{"2023-12-31", V_DATE},
				{"2020-02-29", V_DATE},
				{"2023-01", V_DATE},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别日期时间值", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"2023-01-01-12-30-45", V_DATETIME},
				{"2023-01-01_12-30-45", V_DATETIME},
				{"2023-12-31-23-59-59", V_DATETIME},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别年份季度格式", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"2024-Q1", V_YEAR_QUARTER},
				{"2024-q2", V_YEAR_QUARTER},
				{"2023-Q4", V_YEAR_QUARTER},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别年份周数格式", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"2024-W01", V_YEAR_WEEK},
				{"2024-w53", V_YEAR_WEEK},
				{"2023-W26", V_YEAR_WEEK},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 3166-1 国家代码", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"CN", V_COUNTRY},
				{"US", V_COUNTRY},
				{"USA", V_COUNTRY},
				{"CHN", V_COUNTRY},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 639-2 语言代码", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"zh", V_LANGUAGE},
				{"zho", V_LANGUAGE},
				{"en", V_LANGUAGE},
				{"eng", V_LANGUAGE},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 4217 货币代码", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"CNY", V_CURRENCY},
				{"USD", V_CURRENCY},
				{"EUR", V_CURRENCY},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 ISO 15924 文字脚本代码", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"Hani", V_SCRIPT},
				{"Latn", V_SCRIPT},
				{"Cyrl", V_SCRIPT},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别 RFC 1766/4646 区域设置", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"zh-CN", V_LOCALE},
				{"en-US", V_LOCALE},
				{"zh_CN", V_LOCALE},
				{"en_US", V_LOCALE},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应识别文件扩展名", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"json", V_FILENAME_EXTENSION},
				{"txt", V_FILENAME_EXTENSION},
				{"html", V_FILENAME_EXTENSION},
				{"go", V_FILENAME_EXTENSION},
				{"png", V_FILENAME_EXTENSION},
				{"zip", V_FILENAME_EXTENSION},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("应根据长度区分不同哈希类型的十六进制字符串", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"d41d8cd98f00b204e9800998ecf8427e", V_MD5},
				{"da39a3ee5e6b4b0d3255bfef95601890afd80709", V_SHA1},
				{"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", V_SHA256},
				{"1a2b3c", V_HEX},
				{"abcdef0123456789", V_HEX},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("UUID 格式由于含连字符会被识别为 Slug", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"550e8400-e29b-41d4-a716-446655440000", V_SLUG},
				{"6ba7b810-9dad-11d1-80b4-00c04fd430c8", V_SLUG},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("Base32 编码字符串由于未被显式检测将回退为其他类型", func() {
			result := SegmentVTypeRecognize("JBSWY3DPEHPK3PXP")
			So(result, ShouldNotEqual, V_BASE32)
		})

		Convey("Base64 编码字符串由于未被显式检测将回退为其他类型", func() {
			result := SegmentVTypeRecognize("SGVsbG8gV29ybGQ=")
			So(result, ShouldNotEqual, V_BASE64)
		})

		Convey("应识别 Slug 格式字符串", func() {
			testCases := []struct {
				input    string
				expected ValueType
			}{
				{"hello-world", V_SLUG},
				{"my_post_title", V_SLUG},
				{"test", V_SLUG},
				{"a-b-c", V_SLUG},
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc.input)
				So(result, ShouldEqual, tc.expected)
			}
		})

		Convey("无法识别的字符串应返回 V_STRING", func() {
			testCases := []string{
				"Hello World",
				"some random text",
				"UPPERCASE TEXT",
				"hello world foo bar",
			}
			for _, tc := range testCases {
				result := SegmentVTypeRecognize(tc)
				So(result, ShouldEqual, V_STRING)
			}
		})

		Convey("类型检测优先级：布尔值应优先于其他类型", func() {
			So(SegmentVTypeRecognize("true"), ShouldEqual, V_BOOL)
			So(SegmentVTypeRecognize("false"), ShouldEqual, V_BOOL)
		})

		Convey("类型检测优先级：整数应优先于浮点数", func() {
			So(SegmentVTypeRecognize("42"), ShouldEqual, V_INT)
			So(SegmentVTypeRecognize("0"), ShouldEqual, V_INT)
		})
	})
}

// TestVTypeMixin 测试 VTypeMixin 函数
// 验证两个值类型之间的升格（混合）关系是否正确
func TestVTypeMixin(t *testing.T) {
	Convey("Test VTypeMixin function", t, func() {
		Convey("已知升格关系应返回正确结果", func() {
			testCases := []struct {
				left     ValueType
				right    ValueType
				expected ValueType
				found    bool
			}{
				{V_MD5, V_HEX, V_HEX, true},
				{V_MD5, V_STRING, V_STRING, true},
				{V_SHA1, V_HEX, V_HEX, true},
				{V_SHA256, V_HEX, V_HEX, true},
				{V_HEX, V_STRING, V_STRING, true},
				{V_UUID, V_STRING, V_STRING, true},
				{V_BASE32, V_STRING, V_STRING, true},
				{V_BASE64, V_STRING, V_STRING, true},
				{V_DATE, V_STRING, V_STRING, true},
				{V_DATETIME, V_STRING, V_STRING, true},
				{V_YEAR_QUARTER, V_STRING, V_STRING, true},
				{V_YEAR_WEEK, V_STRING, V_STRING, true},
				{V_COUNTRY, V_STRING, V_STRING, true},
				{V_LANGUAGE, V_STRING, V_STRING, true},
				{V_CURRENCY, V_STRING, V_STRING, true},
				{V_SCRIPT, V_STRING, V_STRING, true},
				{V_LOCALE, V_SLUG, V_SLUG, true},
				{V_LOCALE, V_STRING, V_STRING, true},
				{V_FILENAME_EXTENSION, V_STRING, V_STRING, true},
				{V_SLUG, V_STRING, V_STRING, true},
				{V_BOOL, V_STRING, V_STRING, true},
				{V_INT, V_FLOAT, V_FLOAT, true},
				{V_INT, V_STRING, V_STRING, true},
				{V_FLOAT, V_STRING, V_STRING, true},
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
				left  ValueType
				right ValueType
			}{
				{V_MD5, V_HEX},
				{V_INT, V_FLOAT},
				{V_INT, V_STRING},
				{V_BOOL, V_STRING},
				{V_LOCALE, V_SLUG},
			}
			for _, tc := range testCases {
				result1, found1 := VTypeMixin(tc.left, tc.right)
				result2, found2 := VTypeMixin(tc.right, tc.left)
				So(found1, ShouldBeTrue)
				So(found2, ShouldBeTrue)
				So(result1, ShouldEqual, result2)
			}
		})

		Convey("不存在的升格关系应返回 V_EMPTY 和 false", func() {
			testCases := []struct {
				left  ValueType
				right ValueType
			}{
				{V_EMPTY, V_STRING},
				{V_EMPTY, V_UNKNOWN},
				{V_BOOL, V_INT},
				{V_INT, V_BOOL},
				{V_MD5, V_INT},
				{V_FLOAT, V_BOOL},
			}
			for _, tc := range testCases {
				result, found := VTypeMixin(tc.left, tc.right)
				So(found, ShouldBeFalse)
				So(result, ShouldEqual, V_EMPTY)
			}
		})

		Convey("相同类型之间的升格关系不存在（除非显式定义）", func() {
			result, found := VTypeMixin(V_STRING, V_STRING)
			So(found, ShouldBeFalse)
			So(result, ShouldEqual, V_EMPTY)
		})
	})
}

// TestVTypeInclude 测试 VTypeInclude 函数
// 验证类型包含关系的判断逻辑是否正确
func TestVTypeInclude(t *testing.T) {
	Convey("Test VTypeInclude function", t, func() {
		Convey("相同类型应返回 true（类型自包含）", func() {
			testCases := []ValueType{
				V_STRING,
				V_INT,
				V_FLOAT,
				V_BOOL,
				V_MD5,
				V_UUID,
				V_DATE,
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc, tc), ShouldBeTrue)
			}
		})

		Convey("宽类型应包含窄类型（可升格为宽类型）", func() {
			testCases := []struct {
				main ValueType
				sub  ValueType
			}{
				{V_STRING, V_INT},
				{V_STRING, V_FLOAT},
				{V_STRING, V_BOOL},
				{V_STRING, V_MD5},
				{V_STRING, V_SHA1},
				{V_STRING, V_SHA256},
				{V_STRING, V_HEX},
				{V_STRING, V_UUID},
				{V_STRING, V_BASE32},
				{V_STRING, V_BASE64},
				{V_STRING, V_DATE},
				{V_STRING, V_DATETIME},
				{V_STRING, V_SLUG},
				{V_STRING, V_LOCALE},
				{V_FLOAT, V_INT},
				{V_HEX, V_MD5},
				{V_HEX, V_SHA1},
				{V_HEX, V_SHA256},
				{V_SLUG, V_LOCALE},
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc.main, tc.sub), ShouldBeTrue)
			}
		})

		Convey("窄类型不应包含宽类型", func() {
			testCases := []struct {
				main ValueType
				sub  ValueType
			}{
				{V_INT, V_STRING},
				{V_FLOAT, V_STRING},
				{V_BOOL, V_STRING},
				{V_MD5, V_STRING},
				{V_INT, V_FLOAT},
				{V_MD5, V_HEX},
				{V_SHA1, V_HEX},
				{V_LOCALE, V_SLUG},
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc.main, tc.sub), ShouldBeFalse)
			}
		})

		Convey("不兼容的类型应返回 false", func() {
			testCases := []struct {
				main ValueType
				sub  ValueType
			}{
				{V_INT, V_BOOL},
				{V_BOOL, V_INT},
				{V_FLOAT, V_BOOL},
				{V_BOOL, V_FLOAT},
				{V_INT, V_MD5},
			}
			for _, tc := range testCases {
				So(VTypeInclude(tc.main, tc.sub), ShouldBeFalse)
			}
		})

		Convey("V_EMPTY 不参与包含关系", func() {
			So(VTypeInclude(V_EMPTY, V_STRING), ShouldBeFalse)
			So(VTypeInclude(V_STRING, V_EMPTY), ShouldBeFalse)
			So(VTypeInclude(V_EMPTY, V_EMPTY), ShouldBeFalse)
			So(VTypeInclude(V_EMPTY, V_UNKNOWN), ShouldBeFalse)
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
			So(V_FIX, ShouldEqual, 1)
			So(V_SLUG, ShouldBeLessThan, V_SPEC_MAX)
		})

		Convey("基础类型区间边界应正确", func() {
			So(V_BASE_MAX, ShouldEqual, V_SPEC_MAX+100)
			So(V_UNKNOWN, ShouldEqual, V_SPEC_MAX+99)
			So(V_EMPTY, ShouldEqual, V_SPEC_MAX+1)
		})

		Convey("特殊语义类型值应全部小于 V_SPEC_MAX", func() {
			specTypes := []ValueType{
				V_FIX, V_MD5, V_SHA1, V_SHA256, V_HEX,
				V_UUID, V_BASE32, V_BASE64,
				V_DATE, V_DATETIME, V_YEAR_QUARTER, V_YEAR_WEEK,
				V_COUNTRY, V_LANGUAGE, V_CURRENCY, V_SCRIPT,
				V_LOCALE, V_FILENAME_EXTENSION, V_SLUG,
			}
			for _, vtype := range specTypes {
				So(vtype, ShouldBeGreaterThan, 0)
				So(vtype, ShouldBeLessThan, V_SPEC_MAX)
			}
		})

		Convey("基础类型值应全部在 [V_SPEC_MAX+1, V_BASE_MAX] 区间内", func() {
			baseTypes := []ValueType{
				V_EMPTY, V_NULL, V_BOOL, V_INT, V_FLOAT,
				V_STRING, V_UNKNOWN,
			}
			for _, vtype := range baseTypes {
				So(vtype, ShouldBeGreaterThanOrEqualTo, V_SPEC_MAX+1)
				So(vtype, ShouldBeLessThanOrEqualTo, V_BASE_MAX)
			}
		})

		Convey("V_INT 应小于 V_FLOAT（保证升格方向正确）", func() {
			So(V_INT, ShouldBeLessThan, V_FLOAT)
		})

		Convey("所有特殊语义类型应按正确顺序递增", func() {
			So(V_FIX, ShouldBeLessThan, V_MD5)
			So(V_MD5, ShouldBeLessThan, V_SHA1)
			So(V_SHA1, ShouldBeLessThan, V_SHA256)
			So(V_SHA256, ShouldBeLessThan, V_HEX)
			So(V_HEX, ShouldBeLessThan, V_UUID)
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

		Convey("升格关系应保持传递性：如 V_MD5 -> V_HEX -> V_STRING", func() {
			mixin1, found1 := VTypeMixin(V_MD5, V_HEX)
			So(found1, ShouldBeTrue)
			So(mixin1, ShouldEqual, V_HEX)

			mixin2, found2 := VTypeMixin(mixin1, V_STRING)
			So(found2, ShouldBeTrue)
			So(mixin2, ShouldEqual, V_STRING)
		})
	})
}
