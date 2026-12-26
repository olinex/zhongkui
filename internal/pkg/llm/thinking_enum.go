package llm

import (
	"github.com/cloudwego/eino/components/model"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// ThinkingMode 是对话思考开关的取值类型（thinkingMode 枚举类）。
type ThinkingMode string

const (
	// ThinkingModeOn 表示请求模型开启思考过程。
	ThinkingModeOn ThinkingMode = "on"
	// ThinkingModeOff 表示请求模型关闭思考过程。
	ThinkingModeOff ThinkingMode = "off"
)

// thinkingModeValues 是 thinkingMode 枚举类的取值空间。
var thinkingModeValues = []ThinkingMode{ThinkingModeOn, ThinkingModeOff}

// thinkingSwitcher 是可按思考模式构造请求选项的对话客户端（*ChatClient / *AgenticClient 实现）。
type thinkingSwitcher interface {
	RequestOptions(thinking ThinkingMode) []model.Option
}

// NoThinkingOptions 返回关闭思考的模型选项：客户端支持思考开关时注入关闭取值，否则返回空切片。
// 只有最终答案生成按请求的思考模式注入开关；精排、查询改写、摘要、会话主题、记忆抽取、审核分级、
// 语义切片、评测与判因等辅助调用一律使用本函数，避免推理文本放大 token 与延迟。
func NoThinkingOptions(client any) []model.Option {
	if switcher, ok := client.(thinkingSwitcher); ok {
		return switcher.RequestOptions(ThinkingModeOff)
	}
	return nil
}

// init 注册对话思考开关枚举类。
func init() {
	enum.Register(enum.Type{Name: "thinkingMode", Entries: enum.EntriesOf(thinkingModeValues)})
}
