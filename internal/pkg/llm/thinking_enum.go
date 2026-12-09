package llm

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

const (
	// ThinkingModeOn 表示请求模型开启思考过程。
	ThinkingModeOn = "on"
	// ThinkingModeOff 表示请求模型关闭思考过程。
	ThinkingModeOff = "off"
)

// thinkingModeValues 是 thinkingMode 枚举类的取值空间。
var thinkingModeValues = []string{ThinkingModeOn, ThinkingModeOff}

// init 注册对话思考开关枚举类。
func init() {
	enum.Register(enum.Type{Name: "thinkingMode", Entries: enum.EntriesOf(thinkingModeValues)})
}
