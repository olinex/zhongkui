package tagengine

import (
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

var (
	// ErrInvalidRego 规则源码不符合标签识别契约时返回
	ErrInvalidRego = errors.Newf("invalid rego rule, contract: package %s with a tags rule", base.GlobalPrefix)
	// ErrUnsupportedTarget 目标类型不支持（空类型或非结构体）时返回
	ErrUnsupportedTarget = errors.New("tagengine: unsupported target type")
)

// RecognizeResult 标签识别结果。
type RecognizeResult struct {
	// Tags 命中的标签，去重排序后的标签数组
	Tags []string
	// Matched 命中的规则名（RecognizeWithDetail 填充，Recognize 不填充）
	Matched []string
}

// RecognizeDetailResult 标签识别详细结果。
type RecognizeDetailResult struct {
	RecognizeResult
	// Error 识别过程中遇到的错误（RecognizeWithDetail 填充，Recognize 不填充）
	Error map[string]error
	// Duration 识别耗时
	Duration serializer.DurationNS
}

// IdentityValues 身份规则识别结果：两类标识的提取值。
// 未命中（无规则、identity 未定义、空串或非字符串）时对应字段为空串，
// 由调用方按匿名标识兜底，不视为错误。
type IdentityValues struct {
	// ClientID 客户端标识值（kind=client_identity 规则产出）
	ClientID string
	// UserID 用户标识值（kind=user_identity 规则产出）
	UserID string
}

// Inputer 输入文档提供者接口。
// 目标模型可实现该接口自定义规则可见的输入文档（如字段投影、脱敏），
// 未实现时引擎默认将结构体 JSON 序列化作为输入文档。
type Inputer interface {
	// TagRecogInput 返回标签识别计算的输入文档
	TagRecogInput() (map[string]any, error)
}
