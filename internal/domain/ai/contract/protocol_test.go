// 本文件是协议注册表的守卫测试：以显式常量清单为基准，校验事件 / 内容块注册表、生成用枚举取值
// 与注册项一一对应。新增协议类型却漏登记时，这里会先于生成物漂移检查失败。

package contract

import "testing"

// allEventTypes 是事件类型常量的完整清单：新增 EventType 常量时必须同步此清单，从而让注册表
// 漏登记在测试期暴露，而不是等到前端渲染时才发现。
var allEventTypes = []EventType{
	EventTypeSnapshotBegin,
	EventTypeSnapshotMessage,
	EventTypeSnapshotEnd,
	EventTypeResumeBegin,
	EventTypeResumeReset,
	EventTypeStreamGap,
	EventTypeRunIdle,
	EventTypeTurnStarted,
	EventTypeTurnPreempted,
	EventTypeMessageStarted,
	EventTypeMessagePersisted,
	EventTypeBlockCreated,
	EventTypeBlockDelta,
	EventTypeBlockUpdated,
	EventTypeToolCallUpdated,
	EventTypeMessageCitations,
	EventTypeMessageCompress,
	EventTypeInteractionWaiting,
	EventTypeInteractionResumed,
	EventTypeTurnCompleted,
	EventTypeTurnError,
}

// allBlockKinds 是内容块类型常量的完整清单。
var allBlockKinds = []BlockKind{
	BlockKindReasoning,
	BlockKindContent,
	BlockKindToolCalls,
	BlockKindApproval,
	BlockKindQuestionnaire,
	BlockKindNextSteps,
}

// TestProtocolEventsCoverEveryEventType 校验事件注册表覆盖全部事件类型常量且无重复、无多余项。
func TestProtocolEventsCoverEveryEventType(t *testing.T) {
	registered := make(map[EventType]ProtocolEvent, len(ProtocolEvents))
	for _, item := range ProtocolEvents {
		if item.Type == "" {
			t.Fatalf("事件注册项缺少类型: %+v", item)
		}
		if _, dup := registered[item.Type]; dup {
			t.Fatalf("事件类型重复登记: %q", item.Type)
		}
		if item.Payload == nil {
			t.Fatalf("事件 %q 缺少载荷零值", item.Type)
		}
		if item.TSName == "" {
			t.Fatalf("事件 %q 缺少 TS 名", item.Type)
		}
		registered[item.Type] = item
	}
	if len(registered) != len(allEventTypes) {
		t.Fatalf("事件注册项 = %d, 事件类型常量 = %d", len(registered), len(allEventTypes))
	}
	for _, eventType := range allEventTypes {
		if _, ok := registered[eventType]; !ok {
			t.Fatalf("事件类型 %q 未登记到 ProtocolEvents", eventType)
		}
	}
}

// TestProtocolBlocksCoverEveryBlockKind 校验内容块注册表覆盖全部块类型常量且无重复、无多余项。
func TestProtocolBlocksCoverEveryBlockKind(t *testing.T) {
	registered := make(map[BlockKind]ProtocolBlock, len(ProtocolBlocks))
	for _, item := range ProtocolBlocks {
		if item.Kind == "" {
			t.Fatalf("内容块注册项缺少类型: %+v", item)
		}
		if _, dup := registered[item.Kind]; dup {
			t.Fatalf("内容块类型重复登记: %q", item.Kind)
		}
		if item.Payload == nil {
			t.Fatalf("内容块 %q 缺少载荷零值", item.Kind)
		}
		if item.TSName == "" {
			t.Fatalf("内容块 %q 缺少 TS 名", item.Kind)
		}
		registered[item.Kind] = item
	}
	if len(registered) != len(allBlockKinds) {
		t.Fatalf("内容块注册项 = %d, 内容块类型常量 = %d", len(registered), len(allBlockKinds))
	}
	for _, kind := range allBlockKinds {
		if _, ok := registered[kind]; !ok {
			t.Fatalf("内容块类型 %q 未登记到 ProtocolBlocks", kind)
		}
	}
}

// TestProtocolEnumValuesMatchRegistry 校验生成用枚举取值与注册表一致：事件类型联合与载荷映射同源，
// 内容块类型联合与块联合同源，避免生成物出现「有类型无载荷」或反之。
func TestProtocolEnumValuesMatchRegistry(t *testing.T) {
	enumValues := make(map[string][]string, len(ProtocolEnums))
	for _, item := range ProtocolEnums {
		if item.TSName == "" {
			t.Fatalf("枚举缺少 TS 名: %+v", item)
		}
		if len(item.Values) == 0 {
			t.Fatalf("枚举 %q 缺少取值", item.TSName)
		}
		enumValues[item.TSName] = item.Values
	}

	registered := make([]string, 0, len(ProtocolEvents))
	for _, item := range ProtocolEvents {
		registered = append(registered, string(item.Type))
	}
	assertSameValues(t, "AssistantEventType", enumValues["AssistantEventType"], registered)

	blockValues := make([]string, 0, len(ProtocolBlocks))
	for _, item := range ProtocolBlocks {
		blockValues = append(blockValues, string(item.Kind))
	}
	assertSameValues(t, "AssistantBlockKind", enumValues["AssistantBlockKind"], blockValues)
}

// TestProtocolTSNamesUnique 校验注册表里的前端类型名不重复：重名会让生成物出现重复声明。
func TestProtocolTSNamesUnique(t *testing.T) {
	seen := make(map[string]string)
	for _, item := range ProtocolEvents {
		if prev, dup := seen[item.TSName]; dup {
			t.Fatalf("TS 名 %q 重复：%s 与事件 %q", item.TSName, prev, item.Type)
		}
		seen[item.TSName] = "事件 " + string(item.Type)
	}
	for _, item := range ProtocolBlocks {
		if prev, dup := seen[item.TSName]; dup {
			t.Fatalf("TS 名 %q 重复：%s 与内容块 %q", item.TSName, prev, item.Kind)
		}
		seen[item.TSName] = "内容块 " + string(item.Kind)
	}
	for _, item := range ProtocolTypes {
		if item.TSName == "" || item.Value == nil {
			t.Fatalf("辅助类型注册项不完整: %+v", item)
		}
		if prev, dup := seen[item.TSName]; dup {
			t.Fatalf("TS 名 %q 重复：%s 与辅助类型", item.TSName, prev)
		}
		seen[item.TSName] = "辅助类型"
	}
}

// assertSameValues 比较两个字符串集合：元素相同且顺序一致。
func assertSameValues(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s 取值数 = %d, want %d", name, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s 第 %d 项 = %q, want %q", name, i, got[i], want[i])
		}
	}
}
