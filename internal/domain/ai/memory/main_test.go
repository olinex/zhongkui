package memory

import (
	// 标准库
	"os"
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/aitest"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// testUserUnionID 是测试使用的属主用户 UnionID。
var testUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000001")

// testOtherUserUnionID 是跨用户隔离用例的另一个属主用户 UnionID。
var testOtherUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000002")

// TestMain 初始化记忆包测试的前置条件：正文摘要使用 HMAC 密钥，故先初始化全局密钥派生。
func TestMain(m *testing.M) {
	aitest.InitKeys()
	os.Exit(m.Run())
}

// testParams 构造测试用参数读取器（实现见 aitest.Params）。
func testParams(t *testing.T, overrides map[string]string) *config.Params {
	t.Helper()
	return aitest.Params(t, overrides)
}
