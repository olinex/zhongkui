package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
)

// TestApiInvokeParamsPassThrough 校验 api_invoke 不对列表接口的过滤字段做任何按接口的补齐或改写：
// 过滤字段契约由各接口自身声明，工具层只负责 JSON 对象与字节上限校验。
func TestApiInvokeParamsPassThrough(t *testing.T) {
	raw := json.RawMessage(`{"filterBy":{` +
		`"timestampFrom":{"action":"gte","value":"2026-08-20T00:00:00Z"},` +
		`"timestampTo":{"action":"lte","value":"2026-08-20T23:59:59Z"},` +
		`"tenant":{"action":"eq","value":"default"}}}`)
	got, err := apiInvokeParams(raw)
	if err != nil {
		t.Fatalf("apiInvokeParams() error = %v", err)
	}
	if string(got) != string(raw) {
		t.Fatalf("params = %s, want the original filterBy unchanged", got)
	}
}

// TestApiInvokeAllowsWriteCapability 校验 api_invoke 的可调用判定只看 Invokable：标记为可调用的
// 写入能力同样放行（由客户端工具挂起、用户审批后执行），未标记可调用的能力一律拒绝。
func TestApiInvokeAllowsWriteCapability(t *testing.T) {
	capabilities := []capability.Capability{
		{
			ID:        "ai.skill.create",
			Method:    "POST",
			Path:      "/api/v1/ai/skill/create",
			Access:    capability.AccessWrite,
			Invokable: true,
		},
		{
			ID:        "review.only",
			Method:    "POST",
			Path:      "/api/v1/review/only",
			Access:    capability.AccessRead,
			Invokable: false,
		},
	}
	canonical, err := prepareApiInvokeCall(`{"capability":"ai.skill.create","params":{"name":"monthly_report"}}`, capabilities)
	if err != nil {
		t.Fatalf("prepareApiInvokeCall(write) error = %v", err)
	}
	if !strings.Contains(canonical, `"method":"POST"`) ||
		!strings.Contains(canonical, `"path":"/api/v1/ai/skill/create"`) {
		t.Fatalf("canonical arguments = %q", canonical)
	}

	if _, err := prepareApiInvokeCall(`{"capability":"review.only"}`, capabilities); err == nil ||
		!strings.Contains(err.Error(), "not an invokable capability") {
		t.Fatalf("prepareApiInvokeCall(non-invokable) error = %v", err)
	}
}

// TestApiInvokeRejectsUnknownCapability 校验未登记的能力 ID 被拒绝并回灌错误文本。
func TestApiInvokeRejectsUnknownCapability(t *testing.T) {
	toolImpl := &apiInvokeTool{capabilities: func() []capability.Capability { return nil }}
	text, err := toolImpl.InvokableRun(context.Background(), `{"capability":"nope"}`)
	if err != nil {
		t.Fatalf("InvokableRun() error = %v", err)
	}
	if !strings.Contains(text, "is not registered") {
		t.Fatalf("error text = %q", text)
	}
}

// TestAskUserRejectsTooManyOptions 校验候选答案上限按契约常量校验：恰好上限时通过，超过上限时
// 返回带实测值与上限的错误，而不是挂起问卷。
func TestAskUserRejectsTooManyOptions(t *testing.T) {
	build := func(count int) string {
		options := make([]string, 0, count)
		for i := 0; i < count; i++ {
			options = append(options, fmt.Sprintf(`{"text":"选项 %d"}`, i+1))
		}
		return `{"questions":[{"id":"q1","question":"选一个","options":[` + strings.Join(options, ",") + `]}]}`
	}
	if _, err := parseQuestionnaireArgs(build(contract.MaxQuestionnaireOptions)); err != nil {
		t.Fatalf("parseQuestionnaireArgs(at the limit) error = %v", err)
	}
	_, err := parseQuestionnaireArgs(build(contract.MaxQuestionnaireOptions + 1))
	if err == nil || !strings.Contains(err.Error(), "more than the limit") {
		t.Fatalf("parseQuestionnaireArgs(over the limit) error = %v, want the limit error", err)
	}
}

// TestAskUserUnattendedReturnsNotice 校验无人值守时 ask_user 不校验参数、不挂起，直接返回固定降级提示。
func TestAskUserUnattendedReturnsNotice(t *testing.T) {
	text, err := (&askUserTool{}).InvokableRun(
		WithAutomation(context.Background(), &Automation{}), `{"questions":[]}`)
	if err != nil {
		t.Fatalf("InvokableRun() error = %v, want nil (no interrupt)", err)
	}
	if text != AskUserUnattendedNotice {
		t.Fatalf("text = %q, want the unattended notice", text)
	}
}

// TestApiInvokeUnattendedInvokesCallback 校验无人值守时 api_invoke 按规范入参调用服务端回调并把结果
// 回灌给模型，不产生挂起。
func TestApiInvokeUnattendedInvokesCallback(t *testing.T) {
	capabilities := []capability.Capability{{
		ID:        "traffic.list",
		Method:    "GET",
		Path:      "/api/v1/traffic",
		Access:    capability.AccessRead,
		Invokable: true,
	}}
	toolImpl := &apiInvokeTool{capabilities: func() []capability.Capability { return capabilities }}
	var (
		gotMethod string
		gotPath   string
		gotParams json.RawMessage
	)
	automation := &Automation{InvokeAPI: func(_ context.Context, method, path string, params json.RawMessage) (string, error) {
		gotMethod, gotPath, gotParams = method, path, params
		return `{"items":[]}`, nil
	}}
	text, err := toolImpl.InvokableRun(
		WithAutomation(context.Background(), automation),
		`{"capability":"traffic.list","params":{"limit":10}}`)
	if err != nil {
		t.Fatalf("InvokableRun() error = %v, want nil (no interrupt)", err)
	}
	if text != `{"items":[]}` {
		t.Fatalf("text = %q, want the callback result", text)
	}
	if gotMethod != "GET" || gotPath != "/api/v1/traffic" {
		t.Fatalf("callback got method=%q path=%q", gotMethod, gotPath)
	}
	if !strings.Contains(string(gotParams), `"limit":10`) {
		t.Fatalf("callback params = %s, want the canonical params", gotParams)
	}
}

// TestApiInvokeUnattendedCallbackError 校验回调失败时只把错误文本回灌给模型，返回 nil error、不中断。
func TestApiInvokeUnattendedCallbackError(t *testing.T) {
	capabilities := []capability.Capability{{
		ID:        "traffic.list",
		Method:    "GET",
		Path:      "/api/v1/traffic",
		Access:    capability.AccessRead,
		Invokable: true,
	}}
	toolImpl := &apiInvokeTool{capabilities: func() []capability.Capability { return capabilities }}
	automation := &Automation{InvokeAPI: func(_ context.Context, _, _ string, _ json.RawMessage) (string, error) {
		return "", errors.New("boom")
	}}
	text, err := toolImpl.InvokableRun(
		WithAutomation(context.Background(), automation),
		`{"capability":"traffic.list"}`)
	if err != nil {
		t.Fatalf("InvokableRun() error = %v, want nil (no interrupt)", err)
	}
	if text != ApiInvokeFailedPrefix+"boom" {
		t.Fatalf("text = %q, want the failure text", text)
	}
}

// TestApiInvokeUnattendedWithoutInvoker 校验未配置服务端调用器时回灌固定的「不可用」文本。
func TestApiInvokeUnattendedWithoutInvoker(t *testing.T) {
	capabilities := []capability.Capability{{
		ID:        "traffic.list",
		Method:    "GET",
		Path:      "/api/v1/traffic",
		Access:    capability.AccessRead,
		Invokable: true,
	}}
	toolImpl := &apiInvokeTool{capabilities: func() []capability.Capability { return capabilities }}
	text, err := toolImpl.InvokableRun(
		WithAutomation(context.Background(), &Automation{}),
		`{"capability":"traffic.list"}`)
	if err != nil {
		t.Fatalf("InvokableRun() error = %v, want nil (no interrupt)", err)
	}
	if text != ApiInvokeUnavailableNotice {
		t.Fatalf("text = %q, want the unavailable notice", text)
	}
}
