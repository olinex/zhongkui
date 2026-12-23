package agent

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// TestClientToolsGateRemovesExecutor 校验 client 工具执行器随 llm_tools 行停用而消失：门控集合里
// 没有的工具不挂载，避免模型在不可用工具上产生调用或恢复现场执行已停用工具。
func TestClientToolsGateRemovesExecutor(t *testing.T) {
	cases := []struct {
		// name 子测试名
		name string
		// gate 已启用的 client 工具名集合
		gate map[string]bool
		// wantAsk ask_user 是否应挂载
		wantAsk bool
		// wantAPI api_invoke 是否应挂载
		wantAPI bool
	}{
		{"both enabled", map[string]bool{contract.AskUserToolName: true, contract.ApiInvokeToolName: true}, true, true},
		{"ask_user disabled", map[string]bool{contract.ApiInvokeToolName: true}, false, true},
		{"both disabled", map[string]bool{}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, err := New(context.Background(), Deps{
				Models: ModelSet{
					Chat:  map[models.Slot]model.BaseModel[*schema.Message]{models.SlotStandard: &fakeChat{}},
					Kinds: map[models.Slot]llm.APIMode{models.SlotStandard: llm.APIModeChat},
				},
				Params:      testParams(nil),
				ClientTools: tc.gate,
				Checkpoints: newMemCheckpointStore(),
			})
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			mounted := make(map[string]bool, len(rt.tools))
			for _, built := range rt.tools {
				info, err := built.Info(context.Background())
				if err != nil {
					t.Fatalf("tool Info error = %v", err)
				}
				mounted[info.Name] = true
			}
			if mounted[contract.AskUserToolName] != tc.wantAsk {
				t.Errorf("ask_user mounted = %v, want %v", mounted[contract.AskUserToolName], tc.wantAsk)
			}
			if mounted[contract.ApiInvokeToolName] != tc.wantAPI {
				t.Errorf("api_invoke mounted = %v, want %v", mounted[contract.ApiInvokeToolName], tc.wantAPI)
			}
		})
	}
}

// newClientTool 按工具注册表构建 client 工具执行器：测试与生产装配同源，避免另写一份实现。
func newClientTool(t *testing.T, name string, capabilities []capability.Capability) tool.BaseTool {
	t.Helper()
	built, err := tools.Build(context.Background(), name, tools.Deps{
		Capabilities: func() []capability.Capability { return capabilities },
	})
	if err != nil {
		t.Fatalf("build client tool %q: %v", name, err)
	}
	return built
}

func TestAskUserInterruptAndResume(t *testing.T) {
	arguments := `{"questions":[{"id":"q1","question":"Which plan?","options":[{"text":"A"},{"text":"B"}]}]}`
	chat := &fakeChat{script: []*schema.Message{
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID:       "call_q",
			Function: schema.FunctionCall{Name: contract.AskUserToolName, Arguments: arguments},
		}}},
		{Role: schema.Assistant, Content: "answered"},
	}}
	store := newMemCheckpointStore()
	agent := newChatAgent(t, chat, newClientTool(t, contract.AskUserToolName, nil))
	runner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent: agent, EnableStreaming: true, CheckPointStore: store,
	})

	iter := runner.Run(context.Background(), []*schema.Message{schema.UserMessage("ask me")}, adk.WithCheckPointID("ask-user"))
	_, _, interruptID, info := drainChatEventsWithInterrupt(t, iter)
	if interruptID == "" {
		t.Fatal("expected an interrupt id")
	}
	request, ok := info.(*contract.QuestionnaireRequest)
	if !ok {
		t.Fatalf("interrupt info = %T, want *contract.QuestionnaireRequest", info)
	}
	if request.CallID != "call_q" || len(request.Questions) != 1 || request.Questions[0].ID != "q1" {
		t.Fatalf("questionnaire request = %+v", request)
	}

	resumeAgent := newChatAgent(t, chat, newClientTool(t, contract.AskUserToolName, nil))
	resumeRunner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent: resumeAgent, EnableStreaming: true, CheckPointStore: store,
	})
	answer := `{"answers":[{"questionID":"q1","answered":true,"answer":"A"}]}`
	resumeIter, err := resumeRunner.ResumeWithParams(context.Background(), "ask-user", &adk.ResumeParams{
		Targets: map[string]any{interruptID: &contract.ToolResumeResult{CallID: "call_q", Approved: true, Result: answer}},
	})
	if err != nil {
		t.Fatalf("resume error = %v", err)
	}
	text, results, _ := drainChatEvents(t, resumeIter)
	if text != "answered" {
		t.Fatalf("final text = %q", text)
	}
	if len(results) != 1 || results[0] != answer {
		t.Fatalf("tool results = %v", results)
	}
}

func TestAskUserDeclinedResume(t *testing.T) {
	arguments := `{"questions":[{"id":"q1","question":"Which plan?","options":[{"text":"A"}]}]}`
	chat := &fakeChat{script: []*schema.Message{
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID:       "call_q",
			Function: schema.FunctionCall{Name: contract.AskUserToolName, Arguments: arguments},
		}}},
		{Role: schema.Assistant, Content: "done"},
	}}
	store := newMemCheckpointStore()
	runner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent: newChatAgent(t, chat, newClientTool(t, contract.AskUserToolName, nil)), EnableStreaming: true, CheckPointStore: store,
	})
	iter := runner.Run(context.Background(), []*schema.Message{schema.UserMessage("ask")}, adk.WithCheckPointID("ask-user-declined"))
	_, _, interruptID, _ := drainChatEventsWithInterrupt(t, iter)

	resumeRunner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent: newChatAgent(t, chat, newClientTool(t, contract.AskUserToolName, nil)), EnableStreaming: true, CheckPointStore: store,
	})
	resumeIter, err := resumeRunner.ResumeWithParams(context.Background(), "ask-user-declined", &adk.ResumeParams{
		Targets: map[string]any{interruptID: &contract.ToolResumeResult{CallID: "call_q", Approved: false}},
	})
	if err != nil {
		t.Fatalf("resume error = %v", err)
	}
	_, results, _ := drainChatEvents(t, resumeIter)
	if len(results) != 1 || results[0] != tools.DeclinedToolCallText {
		t.Fatalf("tool results = %v, want declined text", results)
	}
}

func TestApiInvokeInterruptAndResume(t *testing.T) {
	capabilities := []capability.Capability{{
		ID:        "traffic.list",
		Method:    "GET",
		Path:      "/api/v1/traffic",
		Access:    capability.AccessRead,
		Invokable: true,
	}}
	arguments := `{"capability":"traffic.list","params":{"limit":10}}`
	chat := &fakeChat{script: []*schema.Message{
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID:       "call_api",
			Function: schema.FunctionCall{Name: contract.ApiInvokeToolName, Arguments: arguments},
		}}},
		{Role: schema.Assistant, Content: "wire done"},
	}}
	store := newMemCheckpointStore()
	runner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent: newChatAgent(t, chat, newClientTool(t, contract.ApiInvokeToolName, capabilities)), EnableStreaming: true, CheckPointStore: store,
	})
	iter := runner.Run(context.Background(), []*schema.Message{schema.UserMessage("list traffic")}, adk.WithCheckPointID("api-invoke"))
	_, _, interruptID, info := drainChatEventsWithInterrupt(t, iter)
	if interruptID == "" {
		t.Fatal("expected an interrupt id")
	}
	request, ok := info.(*contract.ApprovalRequest)
	if !ok {
		t.Fatalf("interrupt info = %T, want *contract.ApprovalRequest", info)
	}
	if request.CallID != "call_api" || request.ToolName != contract.ApiInvokeToolName ||
		request.ExecOwner != contract.ToolExecOwnerClient {
		t.Fatalf("approval request = %+v", request)
	}
	if !strings.Contains(request.Arguments, `"method":"GET"`) ||
		!strings.Contains(request.Arguments, `"path":"/api/v1/traffic"`) {
		t.Fatalf("canonical arguments = %q", request.Arguments)
	}

	resumeRunner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent: newChatAgent(t, chat, newClientTool(t, contract.ApiInvokeToolName, capabilities)), EnableStreaming: true, CheckPointStore: store,
	})
	resumeIter, err := resumeRunner.ResumeWithParams(context.Background(), "api-invoke", &adk.ResumeParams{
		Targets: map[string]any{interruptID: &contract.ToolResumeResult{CallID: "call_api", Approved: true, Result: `{"items":[]}`}},
	})
	if err != nil {
		t.Fatalf("resume error = %v", err)
	}
	text, results, _ := drainChatEvents(t, resumeIter)
	if text != "wire done" {
		t.Fatalf("final text = %q", text)
	}
	if len(results) != 1 || results[0] != `{"items":[]}` {
		t.Fatalf("tool results = %v", results)
	}
}

// drainChatEventsWithInterrupt 解析 chat 事件流，额外返回根因中断的 Info 载荷。
func drainChatEventsWithInterrupt(t *testing.T, iter *adk.AsyncIterator[*adk.TypedAgentEvent[*schema.Message]]) (string, []string, string, any) {
	t.Helper()
	var text strings.Builder
	var toolResults []string
	var interruptID string
	var info any
	for {
		event, ok := iter.Next()
		if !ok {
			break
		}
		if event.Err != nil {
			t.Fatalf("agent event error: %v", event.Err)
		}
		if event.Action != nil && event.Action.Interrupted != nil {
			for _, context := range event.Action.Interrupted.InterruptContexts {
				if context.IsRootCause {
					interruptID = context.ID
					info = context.Info
					break
				}
			}
			continue
		}
		if event.Output == nil || event.Output.MessageOutput == nil {
			continue
		}
		variant := event.Output.MessageOutput
		if variant.Role == schema.Tool {
			message, err := variant.GetMessage()
			if err != nil {
				t.Fatalf("read tool result: %v", err)
			}
			toolResults = append(toolResults, message.Content)
			continue
		}
		if variant.IsStreaming && variant.MessageStream != nil {
			for {
				chunk, err := variant.MessageStream.Recv()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("read stream: %v", err)
				}
				text.WriteString(chunk.Content)
			}
			continue
		}
		if variant.Message != nil {
			text.WriteString(variant.Message.Content)
		}
	}
	return text.String(), toolResults, interruptID, info
}
