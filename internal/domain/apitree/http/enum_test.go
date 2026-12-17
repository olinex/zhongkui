package http

import (
	"strconv"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestApiNodeTypeEnum 守卫枚举类 apiNodeType 的取值空间与节点类型常量一致：
// key 为符号名、value 为常量的十进制字符串，条目数量也必须与常量数量相同，
// 否则前端会因为缺少符号名而回退显示裸数值。
func TestApiNodeTypeEnum(t *testing.T) {
	Convey("测试 apiNodeType 枚举类", t, func() {
		class, ok := enum.Get("apiNodeType")
		So(ok, ShouldBeTrue)

		want := map[string]models.NodeType{
			"root":       models.NodeTypeRoot,
			"tenant":     models.NodeTypeTenant,
			"endpoint":   models.NodeTypeEndpoint,
			"segment":    models.NodeTypeSegment,
			"protocol":   models.NodeTypeProtocol,
			"method":     models.NodeTypeMethod,
			"query":      models.NodeTypeQuery,
			"reqHeader":  models.NodeTypeRequestHeader,
			"statusCode": models.NodeTypeResponseStatusCode,
			"rspHeader":  models.NodeTypeResponseHeader,
		}
		So(len(class.Entries), ShouldEqual, len(want))
		for _, entry := range class.Entries {
			value, exists := want[entry.Key]
			So(exists, ShouldBeTrue)
			So(entry.Value, ShouldEqual, strconv.FormatInt(int64(value), 10))
		}
	})
}

// TestApiProtocolEnum 守卫枚举类 apiProtocol 的取值空间与协议常量一致：
// key 与 value 相同，均为协议标识字符串，且 value 必须与 models.ProtocolHTTP1 / models.ProtocolHTTP2
// 逐字相同——该字符串同时是 ClickHouse protocol 列的存储值，前端按它解析协议文案，
// 两侧一旦漂移就会出现「有数据无文案」。
func TestApiProtocolEnum(t *testing.T) {
	Convey("测试 apiProtocol 枚举类", t, func() {
		// 协议标识即数据库存储值，用例把两者逐字锁定，避免常量被改名后静默破坏历史数据
		So(string(models.ProtocolHTTP1), ShouldEqual, "http1")
		So(string(models.ProtocolHTTP2), ShouldEqual, "http2")

		class, ok := enum.Get("apiProtocol")
		So(ok, ShouldBeTrue)

		want := map[string]string{
			"http1": string(models.ProtocolHTTP1),
			"http2": string(models.ProtocolHTTP2),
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

		want := map[string]models.ValueType{
			"fix":               models.ValueTypeFix,
			"md5":               models.ValueTypeMD5,
			"sha1":              models.ValueTypeSHA1,
			"sha256":            models.ValueTypeSHA256,
			"hex":               models.ValueTypeHex,
			"uuid":              models.ValueTypeUUID,
			"base32":            models.ValueTypeBase32,
			"base64":            models.ValueTypeBase64,
			"date":              models.ValueTypeDate,
			"datetime":          models.ValueTypeDateTime,
			"yearQuarter":       models.ValueTypeYearQuarter,
			"yearWeek":          models.ValueTypeYearWeek,
			"country":           models.ValueTypeCountry,
			"language":          models.ValueTypeLanguage,
			"currency":          models.ValueTypeCurrency,
			"script":            models.ValueTypeScript,
			"locale":            models.ValueTypeLocale,
			"filenameExtension": models.ValueTypeFilenameExtension,
			"slug":              models.ValueTypeSlug,
			"empty":             models.ValueTypeEmpty,
			"nil":               models.ValueTypeNull,
			"bool":              models.ValueTypeBool,
			"int":               models.ValueTypeInt,
			"float":             models.ValueTypeFloat,
			"string":            models.ValueTypeString,
			"unknown":           models.ValueTypeUnknown,
		}
		So(len(class.Entries), ShouldEqual, len(want))
		for _, entry := range class.Entries {
			value, exists := want[entry.Key]
			So(exists, ShouldBeTrue)
			So(entry.Value, ShouldEqual, strconv.FormatInt(int64(value), 10))
		}
	})
}
