// 本文件定义 reporter Feedback 流逐消息完整性摘要的规范原文构造。
// 客户端与服务端必须使用同一份函数，避免两侧对「签什么」产生分歧。
package auth

import (
	"google.golang.org/protobuf/proto"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// FeedbackChecksumPayload 返回 FeedbackRequest 的待签名原文：先清空 checksum，再做确定性
// proto 编码。清空 checksum 是为了避免「签名包含签名自身」的递归；确定性编码保证同一消息
// 在两端的字节序列一致，不受 map 字段遍历顺序影响。
//
// 参数:
//   - msg: 待签名的 Feedback 消息
//
// 返回值:
//   - []byte: 可直接交给 HMAC-SHA256 的原文
//   - error: 消息为 nil 或编码失败时返回错误
func FeedbackChecksumPayload(msg *reporter_v1.FeedbackRequest) ([]byte, error) {
	if msg == nil {
		return nil, errors.New("auth: feedback request is nil")
	}
	clone, ok := proto.Clone(msg).(*reporter_v1.FeedbackRequest)
	if !ok {
		return nil, errors.New("auth: feedback request clone failed")
	}
	clone.Checksum = nil
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(clone)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return data, nil
}
