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
