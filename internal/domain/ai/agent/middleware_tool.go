// 本文件实现最内层工具调用包装：按下发 schema 的必填字段做执行前校验，按配置裁剪工具结果字节数
// （结构化裁剪，保持可解析），把非中断错误转成可读的工具结果文本供模型自行纠错。
package agent

import (
	"context"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// toolExecMiddleware 是所有工具最内层的行为包装：执行前按 schema 的 required 校验必填参数（缺参
// 直接回灌结构化错误，不进入挂起 / 执行），结果按 context.toolResultTrimBytes 做结构化裁剪，
// 非中断错误转成可读的工具结果文本（让模型自行纠错而不是中断整条流），中断错误原样透传。阶段事件
// 由 turns 的事件投影根据事件流产出，本中间件不产生展示事件。
type toolExecMiddleware[M adk.MessageType] struct {
	*adk.TypedBaseChatModelAgentMiddleware[M]
	// trimBytes 工具结果注入模型前的字节上限；非正数表示不裁剪
	trimBytes int
	// infos 本次装配下发给模型的工具 schema 索引（按工具名）
	infos map[string]*schema.ToolInfo
}

// newToolExecMiddleware 构造工具结果包装中间件。
func newToolExecMiddleware[M adk.MessageType](trimBytes int, infos map[string]*schema.ToolInfo) adk.TypedChatModelAgentMiddleware[M] {
	return &toolExecMiddleware[M]{
		TypedBaseChatModelAgentMiddleware: &adk.TypedBaseChatModelAgentMiddleware[M]{},
		trimBytes:                         trimBytes,
		infos:                             infos,
	}
}

// WrapInvokableToolCall 包装同步工具调用：先按 schema 的必填字段校验入参，再执行并裁剪结果。
func (m *toolExecMiddleware[M]) WrapInvokableToolCall(_ context.Context, endpoint adk.InvokableToolCallEndpoint, tCtx *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	name := ""
	if tCtx != nil {
		name = tCtx.Name
	}
	return func(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
		if info := m.infos[name]; info != nil {
			if err := tools.ValidateRequired(info, argumentsInJSON); err != nil {
				// 缺参 / 半截参数作为工具失败文本回灌，让模型补齐后重试，不进入挂起或执行。
				return err.Error(), nil
			}
		}
		result, err := endpoint(ctx, argumentsInJSON, opts...)
		if err != nil {
			if _, ok := compose.IsInterruptRerunError(err); ok {
				return "", errors.WithStack(err)
			}
			return "tool execution failed: " + err.Error(), nil
		}
		return budget.TrimJSON(result, m.trimBytes), nil
	}, nil
}
