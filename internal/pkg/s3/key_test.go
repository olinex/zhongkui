package s3_test

import (
	"testing"

	"github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/pkg/s3"
)

// TestObjectKeyNamespace 覆盖对象键末段的命名空间解析：
// 这是对象级授权的唯一判定依据，解析必须严格——不符合「{namespace}.{...}」约定的键一律返回 false。
func TestObjectKeyNamespace(t *testing.T) {
	convey.Convey("解析对象键内的命名空间", t, func() {
		cases := map[string]string{
			"body/request/acme.9f86d081.zkc":                    "acme",
			"body/response/acme-1.9f86d081.zkc":                 "acme-1",
			"sample/http-transport/3f25/globex.reqBody.zkcn":    "globex",
			"sample/http-transport/3f25/tenant_01.rspBody.zkcn": "tenant_01",
		}
		for key, expected := range cases {
			namespace, ok := s3.ObjectKeyNamespace(key)
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(namespace, convey.ShouldEqual, expected)
		}

		convey.Convey("不符合约定的键返回 false", func() {
			for _, key := range []string{
				"",
				"body/request/",
				"body/request/noext",
				"body/request/.hidden.zkc",
				"body/request/acme.",
			} {
				_, ok := s3.ObjectKeyNamespace(key)
				convey.So(ok, convey.ShouldBeFalse)
			}
		})
	})
}

// TestObjectKeyField 覆盖样例副本键内的字段解析（body 键不含字段段，不应依赖本函数）。
func TestObjectKeyField(t *testing.T) {
	convey.Convey("解析样例对象键内的字段名", t, func() {
		field, ok := s3.ObjectKeyField("sample/http-transport/3f25/acme.reqBody.zkcn")
		convey.So(ok, convey.ShouldBeTrue)
		convey.So(field, convey.ShouldEqual, "reqBody")

		field, ok = s3.ObjectKeyField("sample/http-transport/3f25/acme.rspBody.zkcn")
		convey.So(ok, convey.ShouldBeTrue)
		convey.So(field, convey.ShouldEqual, "rspBody")

		_, ok = s3.ObjectKeyField("sample/http-transport/3f25/acme.zkcn")
		convey.So(ok, convey.ShouldBeFalse)
	})
}

// TestTrafficBodyField 覆盖「键 → 字段」解析与键形态校验：
// 授权侧依赖它做字段绑定，非法形态必须一律返回 false（默认拒绝）。
func TestTrafficBodyField(t *testing.T) {
	convey.Convey("解析流量正文对象键的字段", t, func() {
		convey.Convey("正文前缀决定字段方向", func() {
			field, ok := s3.TrafficBodyField("body/request/acme.9f86d081.zkc")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field, convey.ShouldEqual, s3.BodyRequestField)

			field, ok = s3.TrafficBodyField("body/response/acme.9f86d081.zkc")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field, convey.ShouldEqual, s3.BodyResponseField)
		})

		convey.Convey("样例键取键内字段段", func() {
			field, ok := s3.TrafficBodyField("sample/http-transport/3f25/acme.reqBody.zkcn")
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(field, convey.ShouldEqual, s3.BodyRequestField)
		})

		convey.Convey("非法形态与非法字段一律拒绝", func() {
			for _, key := range []string{
				"",
				"/body/request/acme.9f86d081.zkc",
				"body/request/../../acme.9f86d081.zkc",
				"pcap/4444.pcap",
				"body/request/acme.zkc", // 末段无合法命名空间段
				"body/request/noext",    // 末段无分隔符
				"sample/http-transport/3f25/acme.reqHdrCookie.zkcn", // 样例键只承载正文字段
				"sample/http-transport/3f25/acme.zkcn",              // 样例键缺字段段
				"sample/http-transport/3f25/",                       // 末段为空
				"body/request/",                                     // 末段为空
			} {
				_, ok := s3.TrafficBodyField(key)
				convey.So(ok, convey.ShouldBeFalse)
			}
		})
	})
}

// TestObjectKeyInNamespace 覆盖命名空间一致性判定（明文接口与 dry-run 共用）。
func TestObjectKeyInNamespace(t *testing.T) {
	convey.Convey("对象键命名空间一致性", t, func() {
		convey.So(s3.ObjectKeyInNamespace("body/request/acme.aaa.zkc", "acme"), convey.ShouldBeTrue)
		convey.So(s3.ObjectKeyInNamespace("body/request/acme.aaa.zkc", "globex"), convey.ShouldBeFalse)
		// 旧式无命名空间段的键：解析出的段位是摘要本身，不可能等于任何命名空间名
		// （命名空间名限定字母数字与 _-、最长 32 字符；摘要为 64 位十六进制），故一律不一致
		convey.So(s3.ObjectKeyInNamespace("body/request/legacyhash.zkc", "acme"), convey.ShouldBeFalse)
		convey.So(s3.ObjectKeyInNamespace("", "acme"), convey.ShouldBeFalse)
	})
}
