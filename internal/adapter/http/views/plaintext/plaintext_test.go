package plaintext

import (
	"reflect"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// TestCryptoFieldTagPayload 验证 PacketIPv4TCP / PacketIPv6TCP 内嵌的基础包结构
// （PacketIPv4 / PacketIPv6）与自身均声明 Payload 字段时的字段解析（crypto.FieldTag）：
//   - 单段路径 "payload" 必须解析到最外层（直接声明）字段（offset=38278 / 50359）；
//   - 多段路径（如 "PacketIPv6.Payload"）必须按显式路径解析到内层嵌入字段（offset=31496）。
func TestCryptoFieldTagPayload(t *testing.T) {
	cases := []struct {
		name   string
		model  any
		path   string
		offset int
	}{
		{"ipv4-tcp outer", &network.PacketIPv4TCP{}, "payload", 38278},
		{"ipv4-tcp inner", &network.PacketIPv4TCP{}, "PacketIPv4.Payload", 16429},
		{"ipv6-tcp outer", &network.PacketIPv6TCP{}, "payload", 50359},
		{"ipv6-tcp inner", &network.PacketIPv6TCP{}, "PacketIPv6.Payload", 31496},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := crypto.CryptoFieldTag(tc.model, tc.path, "json")
			if err != nil {
				t.Fatalf("crypto.CryptoFieldTag(%q) failed: %v", tc.path, err)
			}
			if spec.Offset != tc.offset {
				t.Fatalf("%s offset mismatch: got %d, want %d", tc.path, spec.Offset, tc.offset)
			}
		})
	}
}

// TestPlaintextModelsSecureFieldsResolvableByJSONName 校验所有已注册明文模型的不变量：
// 每个可见的加密字段（crypto tag）都必须带 json 名，且该 json 名能被 crypto.CryptoFieldTag
// 解析回同一字段（比对 offset）。明文接口按 json 名解析字段（见 CryptoPlaintextGet），
// 缺少 json 标签的字段会在运行时才暴露（reflection: field %q not found），故在此静态拦截。
// 注意：仅校验可见字段；内嵌结构中被外层同名遮蔽的字段不参与单段路径解析（见 crypto.CryptoFieldTag）。
func TestPlaintextModelsSecureFieldsResolvableByJSONName(t *testing.T) {
	for name, model := range plaintextModels {
		for _, f := range reflect.VisibleFields(derefStructType(model, t)) {
			secure := f.Tag.Get(crypto.CryptoTagKey)
			if secure == "" {
				continue
			}
			jsonName := strings.Split(f.Tag.Get("json"), ",")[0]
			if jsonName == "" {
				t.Errorf("%s: crypto field %s has no json name (must be resolvable by the json name the plaintext API receives)", name, f.Name)
				continue
			}
			spec, err := crypto.CryptoFieldTag(model, jsonName, "json")
			if err != nil {
				t.Errorf("%s: crypto field %s (json %q) is not resolvable: %v", name, f.Name, jsonName, err)
				continue
			}
			want, err := crypto.ParseCryptoTag(secure)
			if err != nil {
				t.Errorf("%s: crypto tag of %s is malformed: %v", name, f.Name, err)
				continue
			}
			if spec.Offset != want.Offset {
				t.Errorf("%s: json name %q resolved to offset %d, want %d (%s)", name, jsonName, spec.Offset, want.Offset, f.Name)
			}
		}
	}
}

// TestFieldPermissionObject 校验按 tagengine 类型键 + 字段 json 名反查明文查看权限点：
// s3 字段（reqBody）与 crypto 字段（reqHdrCookie）落在正确的 subtype 上，
// 未注册模型 / 不可判定字段返回 ok=false（dry-run 侧据此 fail-closed 拒绝 crypto.reveal）。
func TestFieldPermissionObject(t *testing.T) {
	httpTransportKey := models.ModelKey(utils.MustTypeKey(&network.HttpTransport{}))
	http2TransportKey := models.ModelKey(utils.MustTypeKey(&network.Http2Transport{}))
	cases := []struct {
		name    string
		typeKey models.ModelKey
		field   string
		want    string
		wantOK  bool
	}{
		{"s3 字段 reqBody", httpTransportKey, "reqBody", "plaintext:s3:http-transport:reqBody", true},
		{"s3 字段 rspBody", httpTransportKey, "rspBody", "plaintext:s3:http-transport:rspBody", true},
		{"crypto 字段 reqHdrCookie", httpTransportKey, "reqHdrCookie", "plaintext:crypto:http-transport:reqHdrCookie", true},
		{"crypto 字段 reqHdrAuthorization", httpTransportKey, "reqHdrAuthorization", "plaintext:crypto:http-transport:reqHdrAuthorization", true},
		{"h2 crypto 字段 reqHeaders", http2TransportKey, "reqHeaders", "plaintext:crypto:http2-transport:reqHeaders", true},
		{"h2 crypto 字段 rspTrailers", http2TransportKey, "rspTrailers", "plaintext:crypto:http2-transport:rspTrailers", true},
		{"h2 s3 字段 reqBody", http2TransportKey, "reqBody", "plaintext:s3:http2-transport:reqBody", true},
		{"未注册模型类型键", "zhongkuisec.com/zhongkui/internal/models/unknown.Foo", "reqBody", "", false},
		{"注册名不是类型键", "http-transport", "reqBody", "", false},
		{"普通字段不可判定", httpTransportKey, "method", "", false},
		{"不存在字段", httpTransportKey, "noSuchField", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			object, ok := FieldPermissionObject(tc.typeKey, tc.field)
			if ok != tc.wantOK {
				t.Fatalf("FieldPermissionObject(%q, %q) ok = %v, want %v", tc.typeKey, tc.field, ok, tc.wantOK)
			}
			if object != tc.want {
				t.Fatalf("FieldPermissionObject(%q, %q) = %q, want %q", tc.typeKey, tc.field, object, tc.want)
			}
		})
	}
}

// TestModelKeyOf 校验明文查看注册名到模型键的解析：已注册模型返回其类型键，未知注册名返回 false。
func TestModelKeyOf(t *testing.T) {
	key, ok := ModelKeyOf("http-transport")
	if !ok {
		t.Fatal("http-transport 应解析为模型键")
	}
	if want := models.ModelKey(utils.MustTypeKey(&network.HttpTransport{})); key != want {
		t.Fatalf("ModelKeyOf = %q，期望 %q", key, want)
	}
	if _, ok := ModelKeyOf("unknown-model"); ok {
		t.Fatal("未注册注册名不应解析成功")
	}
}

// derefStructType 返回模型（结构体或其指针）的结构体反射类型，非结构体直接失败
func derefStructType(model any, t *testing.T) reflect.Type {
	t.Helper()
	rt := reflect.TypeOf(model)
	for rt != nil && rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt == nil || rt.Kind() != reflect.Struct {
		t.Fatalf("model %T is not a struct", model)
	}
	return rt
}
