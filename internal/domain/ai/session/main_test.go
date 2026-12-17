package session

import (
	// 标准库
	"os"
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/aitest"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TestMain 初始化会话包测试的前置条件：消息正文与摘要使用字段级加密与 HMAC 摘要，
// 故先初始化全局密钥派生。
func TestMain(m *testing.M) {
	aitest.InitKeys()
	os.Exit(m.Run())
}

var (
	// testUserUnionID 是会话测试使用的属主用户 UnionID。
	testUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000001")

	// testOtherUserUnionID 是跨用户隔离用例的另一个属主用户 UnionID。
	testOtherUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000002")
)
