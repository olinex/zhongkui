package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

func TestToolExecMiddlewareConvertsErrorsAndTruncates(t *testing.T) {
	middleware := newToolExecMiddleware[*schema.Message](40, nil)
	wrapped, err := middleware.WrapInvokableToolCall(context.Background(),
		func(_ context.Context, _ string, _ ...tool.Option) (string, error) {
			return `{"items":[1,2,3,4,5,6,7,8,9,10],"note":"abcdefghijklmnop"}`, nil
		}, nil)
	if err != nil {
		t.Fatalf("wrap error = %v", err)
	}
	result, err := wrapped(context.Background(), "{}")
	if err != nil {
		t.Fatalf("wrapped call error = %v", err)
	}
	if len(result) > 40 {
		t.Fatalf("trimmed result length = %d, want <= 40", len(result))
	}
	if !json.Valid([]byte(result)) {
		t.Fatalf("trimmed result is not valid JSON: %q", result)
	}
	if !strings.Contains(result, `"truncated":true`) {
		t.Fatalf("trimmed result has no truncated marker: %q", result)
	}

	failing, err := middleware.WrapInvokableToolCall(context.Background(),
		func(_ context.Context, _ string, _ ...tool.Option) (string, error) {
			return "", errors.New("boom")
		}, nil)
	if err != nil {
		t.Fatalf("wrap error = %v", err)
	}
	result, err = failing(context.Background(), "{}")
	if err != nil {
		t.Fatalf("error should be converted to text, got %v", err)
	}
	if result != "tool execution failed: boom" {
		t.Fatalf("error text = %q", result)
	}
}

func TestToolExecMiddlewarePassesInterruptThrough(t *testing.T) {
	middleware := newToolExecMiddleware[*schema.Message](0, nil)
	wrapped, err := middleware.WrapInvokableToolCall(context.Background(),
		func(ctx context.Context, _ string, _ ...tool.Option) (string, error) {
			return "", tool.StatefulInterrupt(ctx, "needs approval", "state")
		}, nil)
	if err != nil {
		t.Fatalf("wrap error = %v", err)
	}
	_, err = wrapped(context.Background(), "{}")
	if err == nil {
		t.Fatal("interrupt must not be converted into a text result")
	}
	if _, ok := compose.IsInterruptRerunError(err); !ok {
		t.Fatalf("error is not an interrupt: %v", err)
	}
}

// TestToolExecMiddlewareRejectsMissingRequiredArguments 校验必填参数在执行前被拒绝：缺参调用不进入
// 执行器，直接把结构化错误作为工具结果回灌，供模型补齐后重试。
func TestToolExecMiddlewareRejectsMissingRequiredArguments(t *testing.T) {
	spec, ok := tools.LookupSpec(contract.ApiInvokeToolName)
	if !ok || spec.Schema == nil {
		t.Fatalf("api_invoke is not registered with a schema")
	}
	middleware := newToolExecMiddleware[*schema.Message](0, map[string]*schema.ToolInfo{spec.Name: spec.Schema})
	executed := false
	wrapped, err := middleware.WrapInvokableToolCall(context.Background(),
		func(_ context.Context, _ string, _ ...tool.Option) (string, error) {
			executed = true
			return `{}`, nil
		}, &adk.ToolContext{Name: spec.Name, CallID: "call_missing"})
	if err != nil {
		t.Fatalf("wrap error = %v", err)
	}
	result, err := wrapped(context.Background(), `{"params":{"limit":10}}`)
	if err != nil {
		t.Fatalf("wrapped call error = %v", err)
	}
	if executed {
		t.Fatal("the tool must not be executed when a required argument is missing")
	}
	if !strings.Contains(result, "missing required arguments: capability") {
		t.Fatalf("result = %q, want the missing-argument error", result)
	}

	if _, err := wrapped(context.Background(), `{"capability":"traffic.list"}`); err != nil {
		t.Fatalf("wrapped call with full arguments error = %v", err)
	}
	if !executed {
		t.Fatal("the tool must be executed when every required argument is present")
	}
}

// loopingChat 始终返回一次工具调用，用于验证 RunOptions 的工具轮数上界。
type loopingChat struct{}

// Generate 是 loopingChat 的测试桩，始终返回一次工具调用。
func (loopingChat) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return loopingMessage(), nil
}

// Stream 是 loopingChat 的测试桩，以单元素流返回同一工具调用。
func (loopingChat) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{loopingMessage()}), nil
}

func loopingMessage() *schema.Message {
	return &schema.Message{
		Role: schema.Assistant,
		ToolCalls: []schema.ToolCall{{
			ID:       "loop",
			Function: schema.FunctionCall{Name: "add", Arguments: `{"a":1,"b":2}`},
		}},
	}
}

// levelChat 是审核评估用模型：始终把调用判为 none，使 MaxIterations 测试不被审批中断。
type levelChat struct{}

// Generate 是 levelChat 的测试桩，始终返回 none 级审核结果。
func (levelChat) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return &schema.Message{Role: schema.Assistant, Content: `{"levels":[{"callID":"loop","level":"none"}]}`}, nil
}

// Stream 是 levelChat 的测试桩，以单元素流返回同一审核结果。
func (levelChat) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{mustLevelMessage()}), nil
}

func mustLevelMessage() *schema.Message {
	return &schema.Message{Role: schema.Assistant, Content: `{"levels":[{"callID":"loop","level":"none"}]}`}
}

func TestRuntimeEnforcesMaxToolRounds(t *testing.T) {
	rt, err := New(context.Background(), Deps{
		Models: ModelSet{
			Chat: map[models.Slot]model.BaseModel[*schema.Message]{
				models.SlotStandard: loopingChat{},
			},
			Kinds: map[models.Slot]llm.APIMode{
				models.SlotStandard: llm.APIModeChat,
			},
		},
		Params:       testParams(map[string]string{"agent.maxToolRounds": "1"}),
		Tools:        []tool.BaseTool{addTool{}},
		ChatResolver: func(models.Slot) (model.BaseChatModel, error) { return levelChat{}, nil },
		Checkpoints:  newMemCheckpointStore(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	handle, ok := rt.ChatHandle(models.SlotStandard)
	if !ok {
		t.Fatal("standard chat handle is missing")
	}
	iterator := handle.Runner.Run(context.Background(), []*schema.Message{schema.UserMessage("loop")}, rt.RunOptions()...)
	var runErr error
	for {
		event, ok := iterator.Next()
		if !ok {
			break
		}
		if event.Err != nil {
			runErr = event.Err
		}
	}
	if !errors.Is(runErr, adk.ErrExceedMaxIterations) {
		t.Fatalf("run error = %v, want ErrExceedMaxIterations", runErr)
	}
}
