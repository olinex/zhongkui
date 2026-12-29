package network

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
)

// TestNewHttp2Headers 校验头/尾 JSON 为「名称 → 取值数组」对象：同名头折叠为数组且保持取值顺序，
// 且空映射不产生明文。
func TestNewHttp2Headers(t *testing.T) {
	headers := map[string][]string{
		"accept":       {"*/*"},
		"x-trace-id":   {"a", "b"},
		"content-type": {"application/grpc"},
	}
	encrypted := NewHttp2Headers(headers)
	if encrypted == nil {
		t.Fatal("NewHttp2Headers 返回 nil")
	}
	var decoded map[string][]string
	if err := json.Unmarshal(encrypted.Value(), &decoded); err != nil {
		t.Fatalf("头 JSON 反序列化失败: %v, 明文=%q", err, encrypted.Value())
	}
	if !reflect.DeepEqual(decoded, headers) {
		t.Errorf("头 JSON = %v, want %v", decoded, headers)
	}

	empty := NewHttp2Headers(nil)
	if empty == nil {
		t.Fatal("空头列表应返回非 nil 的 Crypto")
	}
	if len(empty.Value()) != 0 {
		t.Errorf("空头列表的明文 = %q, want 空", empty.Value())
	}
}

// TestNewHttp2Settings 校验 SETTINGS 摘要为 JSON 对象：键按字典序、值保留原始序列。
func TestNewHttp2Settings(t *testing.T) {
	settings := map[string][]uint32{
		"MAX_FRAME_SIZE":         {16384, 32768},
		"HEADER_TABLE_SIZE":      {4096},
		"ENABLE_PUSH":            {0},
		"MAX_CONCURRENT_STREAMS": {100},
	}
	encoded := NewHttp2Settings(settings)
	var decoded map[string][]uint32
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatalf("SETTINGS JSON 解析失败: %v, 文本=%q", err, encoded)
	}
	if !reflect.DeepEqual(decoded, settings) {
		t.Errorf("SETTINGS 摘要 = %v, want %v", decoded, settings)
	}
	// encoding/json 对 map 键按字典序输出，保证同一摘要的文本稳定可比
	if want := `{"ENABLE_PUSH":[0],"HEADER_TABLE_SIZE":[4096],"MAX_CONCURRENT_STREAMS":[100],"MAX_FRAME_SIZE":[16384,32768]}`; encoded != want {
		t.Errorf("SETTINGS JSON = %q, want %q", encoded, want)
	}
	if got := NewHttp2Settings(nil); got != "{}" {
		t.Errorf("空 SETTINGS 摘要 = %q, want {}", got)
	}
}

// TestNewHttp2Timing 校验帧级时间戳到耗时字段的推导口径与 h1 一致。
func TestNewHttp2Timing(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	reqStart := base
	reqEnd := base.Add(2 * time.Millisecond)
	rspStart := base.Add(5 * time.Millisecond)
	rspEnd := base.Add(12 * time.Millisecond)

	timing := NewHttp2Timing(reqStart, reqEnd, rspStart, rspEnd, true)
	if !timing.TimingValid {
		t.Error("TimingValid = false, want true")
	}
	if timing.ReqDurationMs != 2 {
		t.Errorf("ReqDurationMs = %v, want 2", timing.ReqDurationMs)
	}
	if timing.RspDurationMs != 7 {
		t.Errorf("RspDurationMs = %v, want 7", timing.RspDurationMs)
	}
	if timing.TTFBMs != 3 {
		t.Errorf("TTFBMs = %v, want 3", timing.TTFBMs)
	}
	if timing.DurationMs != 12 {
		t.Errorf("DurationMs = %v, want 12", timing.DurationMs)
	}
	if !timing.ReqStart.Equal(reqStart) || !timing.RspEnd.Equal(rspEnd) {
		t.Errorf("起止时间戳未被原样保留: %+v", timing)
	}

	invalid := NewHttp2Timing(reqStart, reqEnd, rspStart, rspEnd, false)
	if invalid.TimingValid {
		t.Error("TimingValid = true, want false")
	}
	if invalid.ReqDurationMs != 0 || invalid.RspDurationMs != 0 || invalid.TTFBMs != 0 || invalid.DurationMs != 0 {
		t.Errorf("不可用样本的耗时字段必须为 0: %+v", invalid)
	}

	// 双向时间戳乱序导致差值为负时按 0 处理，负值不落库
	reversed := NewHttp2Timing(rspStart, reqStart, reqStart, reqEnd, true)
	if reversed.ReqDurationMs != 0 || reversed.TTFBMs != 0 || reversed.DurationMs != 0 {
		t.Errorf("负差值必须按 0 处理: %+v", reversed)
	}
}

// http2TaggedField 描述 h2 模型上带字段级安全标签的字段。
type http2TaggedField struct {
	// model 字段所属模型实例（用于反射取标签）
	model any
	// field 字段名
	field string
	// tagKey 标签键：crypto / hash / s3crypto
	tagKey string
}

// http2TaggedFields 是 http2_transports 上全部带字段级密钥的字段清单：
// 头/尾为整块加密（h2 无法把涉敏头拆成独立列），两侧正文为 S3 对象键与摘要。
var http2TaggedFields = []http2TaggedField{
	{model: &Http2Request{}, field: "ReqHeaders", tagKey: crypto.CryptoTagKey},
	{model: &Http2Request{}, field: "ReqTrailers", tagKey: crypto.CryptoTagKey},
	{model: &Http2Response{}, field: "RspHeaders", tagKey: crypto.CryptoTagKey},
	{model: &Http2Response{}, field: "RspTrailers", tagKey: crypto.CryptoTagKey},
	{model: &Http2RequestBody{}, field: "ReqBody", tagKey: crypto.S3CryptoTagKey},
	{model: &Http2RequestBody{}, field: "ReqBodyHash", tagKey: crypto.HashTagKey},
	{model: &Http2ResponseBody{}, field: "RspBody", tagKey: crypto.S3CryptoTagKey},
	{model: &Http2ResponseBody{}, field: "RspBodyHash", tagKey: crypto.HashTagKey},
}

// http2TagOffset 解析字段上指定标签的密钥派生参数，返回偏移与长度。
func http2TagOffset(t *testing.T, item http2TaggedField) (offset, length int) {
	t.Helper()
	modelType := reflect.TypeOf(item.model)
	for modelType.Kind() == reflect.Pointer {
		modelType = modelType.Elem()
	}
	field, ok := modelType.FieldByName(item.field)
	if !ok {
		t.Fatalf("%T 上不存在字段 %s", item.model, item.field)
	}
	raw, ok := field.Tag.Lookup(item.tagKey)
	if !ok {
		t.Fatalf("%T.%s 缺少 %s 标签", item.model, item.field, item.tagKey)
	}
	switch item.tagKey {
	case crypto.CryptoTagKey:
		tag, err := crypto.ParseCryptoTag(raw)
		if err != nil {
			t.Fatalf("%T.%s 的 crypto 标签非法: %v", item.model, item.field, err)
		}
		return tag.Offset, tag.Length
	case crypto.HashTagKey:
		tag, err := crypto.ParseHashTag(raw)
		if err != nil {
			t.Fatalf("%T.%s 的 hash 标签非法: %v", item.model, item.field, err)
		}
		return tag.Offset, tag.Length
	default:
		tag, err := crypto.ParseS3CryptoTag(raw)
		if err != nil {
			t.Fatalf("%T.%s 的 s3crypto 标签非法: %v", item.model, item.field, err)
		}
		return tag.Offset, tag.Length
	}
}

// TestHttp2TransportKeyTags 校验 h2 模型的字段级密钥标签：
// offset 在模型内不重复、不超出密码本长度（与 internal/pkg/crypto 的全局守卫同一不变量）。
func TestHttp2TransportKeyTags(t *testing.T) {
	owners := make(map[int]string, len(http2TaggedFields))
	for _, item := range http2TaggedFields {
		offset, length := http2TagOffset(t, item)
		where := reflect.TypeOf(item.model).String() + "." + item.field
		span := offset + max(key.MinKeyLength, length)
		if span > key.PasswordBookSize {
			t.Errorf("%s 的 offset %d 加密钥长度 %d 超出密码本长度 %d",
				where, offset, max(key.MinKeyLength, length), key.PasswordBookSize)
		}
		if prev, dup := owners[offset]; dup {
			t.Errorf("%s 与 %s 复用了同一个 offset %d", where, prev, offset)
			continue
		}
		owners[offset] = where
	}
}

// TestHttp2BodySkipped 校验正文落库在跳过与截断场景下只保留真实长度：
// S3 客户端缺失时不报错也不产生对象键与摘要；正文超限截断时保留真实长度并标记 truncated。
func TestHttp2BodySkipped(t *testing.T) {
	ctx := context.Background()

	req, err := NewHttp2RequestBody(ctx, nil, []byte("abcdef"), 6, false, "default")
	if err != nil {
		t.Fatalf("NewHttp2RequestBody 返回错误: %v", err)
	}
	if !req.ReqBodySkipped {
		t.Error("S3 客户端缺失时 ReqBodySkipped 必须为 true")
	}
	if req.ReqBodyTruncated {
		t.Error("未截断时 ReqBodyTruncated 必须为 false")
	}
	if req.ReqBodyLength != 6 {
		t.Errorf("ReqBodyLength = %d, want 6", req.ReqBodyLength)
	}
	if req.ReqBody.Key() != "" || req.ReqBodyHash.Digest() != "" {
		t.Errorf("跳过上传时不应产生对象键与摘要: key=%q hash=%q", req.ReqBody.Key(), req.ReqBodyHash.Digest())
	}

	rsp, err := NewHttp2ResponseBody(ctx, nil, []byte("prefix"), 9<<20, true, "default")
	if err != nil {
		t.Fatalf("NewHttp2ResponseBody 返回错误: %v", err)
	}
	if !rsp.RspBodyTruncated {
		t.Error("正文超限时 RspBodyTruncated 必须为 true")
	}
	if !rsp.RspBodySkipped {
		t.Error("S3 客户端缺失时 RspBodySkipped 必须为 true")
	}
	if rsp.RspBodyLength != 9<<20 {
		t.Errorf("RspBodyLength = %d, want %d", rsp.RspBodyLength, 9<<20)
	}
	if rsp.RspBody.Key() != "" {
		t.Errorf("跳过上传时不应产生对象键: %q", rsp.RspBody.Key())
	}
}
