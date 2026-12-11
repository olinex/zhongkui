package http

import (
	"strconv"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestApiNodeTypeEnum 守卫枚举类 apiNodeType 的取值空间与节点类型常量一致：
// key 为符号名、value 为常量的十进制字符串，条目数量也必须与常量数量相同，
// 否则前端会因为缺少符号名而回退显示裸数值。
func TestApiNodeTypeEnum(t *testing.T) {
	Convey("测试 apiNodeType 枚举类", t, func() {
		class, ok := enum.Get("apiNodeType")
		So(ok, ShouldBeTrue)

		want := map[string]NodeType{
			"root":       N_ROOT,
			"tenant":     N_TENANT,
			"endpoint":   N_ENDPOINT,
			"segment":    N_SEGMENT,
			"protocol":   N_PROTOCOL,
			"method":     N_METHOD,
			"query":      N_QUERY,
			"reqHeader":  N_REQ_HEADER,
			"statusCode": N_RSP_STATUS_CODE,
			"rspHeader":  N_RSP_HEADER,
		}
		So(len(class.Entries), ShouldEqual, len(want))
		for _, entry := range class.Entries {
			value, exists := want[entry.Key]
			So(exists, ShouldBeTrue)
			So(entry.Value, ShouldEqual, strconv.FormatInt(value, 10))
		}
	})
}

// TestApiProtocolEnum 守卫枚举类 apiProtocol 的取值空间与协议常量一致：
// key 与 value 相同，均为协议标识字符串，且 value 必须与 ProtocolHTTP1 / ProtocolHTTP2
// 逐字相同——该字符串同时是 ClickHouse protocol 列的存储值，前端按它解析协议文案，
// 两侧一旦漂移就会出现「有数据无文案」。
func TestApiProtocolEnum(t *testing.T) {
	Convey("测试 apiProtocol 枚举类", t, func() {
		// 协议标识即数据库存储值，用例把两者逐字锁定，避免常量被改名后静默破坏历史数据
		So(ProtocolHTTP1, ShouldEqual, "http1")
		So(ProtocolHTTP2, ShouldEqual, "http2")

		class, ok := enum.Get("apiProtocol")
		So(ok, ShouldBeTrue)

		want := map[string]string{
			"http1": ProtocolHTTP1,
			"http2": ProtocolHTTP2,
		}
		So(len(class.Entries), ShouldEqual, len(want))
		for _, entry := range class.Entries {
			value, exists := want[entry.Key]
			So(exists, ShouldBeTrue)
			So(entry.Value, ShouldEqual, value)
		}
	})
}

// TestApiValueTypeEnum 守卫枚举类 apiValueType 的取值空间与值类型常量一致，
// 保证前端按符号名解析出的数值与数据库列 v_type 的存储值同源。
func TestApiValueTypeEnum(t *testing.T) {
	Convey("测试 apiValueType 枚举类", t, func() {
		class, ok := enum.Get("apiValueType")
		So(ok, ShouldBeTrue)

		want := map[string]ValueType{
			"fix":               V_FIX,
			"md5":               V_MD5,
			"sha1":              V_SHA1,
			"sha256":            V_SHA256,
			"hex":               V_HEX,
			"uuid":              V_UUID,
			"base32":            V_BASE32,
			"base64":            V_BASE64,
			"date":              V_DATE,
			"datetime":          V_DATETIME,
			"yearQuarter":       V_YEAR_QUARTER,
			"yearWeek":          V_YEAR_WEEK,
			"country":           V_COUNTRY,
			"language":          V_LANGUAGE,
			"currency":          V_CURRENCY,
			"script":            V_SCRIPT,
			"locale":            V_LOCALE,
			"filenameExtension": V_FILENAME_EXTENSION,
			"slug":              V_SLUG,
			"empty":             V_EMPTY,
			"nil":               V_NULL,
			"bool":              V_BOOL,
			"int":               V_INT,
			"float":             V_FLOAT,
			"string":            V_STRING,
			"unknown":           V_UNKNOWN,
		}
		So(len(class.Entries), ShouldEqual, len(want))
		for _, entry := range class.Entries {
			value, exists := want[entry.Key]
			So(exists, ShouldBeTrue)
			So(entry.Value, ShouldEqual, strconv.FormatInt(value, 10))
		}
	})
}
