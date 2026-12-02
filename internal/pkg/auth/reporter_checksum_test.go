package auth

import (
	"bytes"
	"testing"

	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// TestFeedbackChecksumPayloadDeterministic 验证待签名原文的构造规则：
// 同一消息多次编码结果一致，且签名内容不包含 checksum 字段本身。
func TestFeedbackChecksumPayloadDeterministic(t *testing.T) {
	msg := &reporter_v1.FeedbackRequest{
		Timestamp: 100,
		Resource: &reporter_v1.Resource{
			Tenant:  "default",
			Name:    "capturer",
			Version: "v1",
		},
		SessionId:      "session-1",
		TimeoutSeconds: 20,
		Uploaded:       true,
		SecretKey:      "secret",
	}
	first, err := FeedbackChecksumPayload(msg)
	if err != nil {
		t.Fatalf("first payload: %v", err)
	}
	second, err := FeedbackChecksumPayload(msg)
	if err != nil {
		t.Fatalf("second payload: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("payload is not deterministic")
	}

	msg.Checksum = []byte("hmac-sha256:ignored")
	third, err := FeedbackChecksumPayload(msg)
	if err != nil {
		t.Fatalf("third payload: %v", err)
	}
	if !bytes.Equal(first, third) {
		t.Fatal("checksum field must be excluded from the signed payload")
	}

	if _, err := FeedbackChecksumPayload(nil); err == nil {
		t.Fatal("nil message must return an error")
	}
}
