// 本文件是结构化裁剪的不变量测试：任何输入与预算下输出都必须是合法 JSON，超预算时带 truncated
// 标记，数组按元素丢弃且不出现被切断的字符串。

package budget

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// TestTrimJSONKeepsParseable 校验随机大对象裁剪后仍是合法 JSON，并带 truncated 标记。
func TestTrimJSONKeepsParseable(t *testing.T) {
	random := rand.New(rand.NewSource(7))
	for i := 0; i < 50; i++ {
		payload := map[string]any{
			"items": make([]map[string]any, 40),
			"note":  strings.Repeat("x", random.Intn(4000)),
		}
		items := payload["items"].([]map[string]any)
		for j := range items {
			items[j] = map[string]any{"id": j, "text": strings.Repeat("值", random.Intn(50))}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		budget := 200 + random.Intn(2000)
		trimmed := TrimJSON(string(raw), budget)
		if !json.Valid([]byte(trimmed)) {
			t.Fatalf("裁剪结果不是合法 JSON（budget=%d）: %s", budget, trimmed)
		}
		if len(trimmed) > budget {
			t.Fatalf("裁剪结果 %d 字节超过预算 %d: %s", len(trimmed), budget, trimmed)
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
			t.Fatalf("decode trimmed: %v", err)
		}
		if truncated, ok := decoded["truncated"].(bool); !ok || !truncated {
			t.Fatalf("裁剪结果缺少 truncated 标记: %s", trimmed)
		}
	}
}

// TestTrimJSONDropsArrayElements 校验数组根按元素丢弃：包装为 items 后仍可解析，元素数减少。
func TestTrimJSONDropsArrayElements(t *testing.T) {
	items := make([]any, 100)
	for i := range items {
		items[i] = strings.Repeat(fmt.Sprintf("item-%d ", i), 10)
	}
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatalf("marshal items: %v", err)
	}
	trimmed := TrimJSON(string(raw), len(raw)/4)
	var decoded struct {
		Truncated bool  `json:"truncated"`
		Items     []any `json:"items"`
	}
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		t.Fatalf("decode trimmed: %v", err)
	}
	if !decoded.Truncated {
		t.Fatalf("缺少 truncated 标记: %s", trimmed)
	}
	if len(decoded.Items) >= len(items) {
		t.Fatalf("数组元素数 = %d, want 少于原始 %d", len(decoded.Items), len(items))
	}
}

// TestTrimJSONFallsBackForInvalidJSON 校验非 JSON 输入退化为带 head 的占位对象，不产生非法 JSON。
func TestTrimJSONFallsBackForInvalidJSON(t *testing.T) {
	raw := strings.Repeat("not-json", 100)
	trimmed := TrimJSON(raw, 600)
	if !json.Valid([]byte(trimmed)) {
		t.Fatalf("占位不是合法 JSON: %s", trimmed)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		t.Fatalf("decode placeholder: %v", err)
	}
	if decoded["truncated"] != true {
		t.Fatalf("占位缺少 truncated 标记: %s", trimmed)
	}
	if decoded["head"] == nil {
		t.Fatalf("占位缺少 head: %s", trimmed)
	}
}

// TestTrimJSONKeepsSmallPayload 校验未超预算时原样返回，预算非正数视为不裁剪。
func TestTrimJSONKeepsSmallPayload(t *testing.T) {
	raw := `{"ok":true}`
	if got := TrimJSON(raw, len(raw)); got != raw {
		t.Fatalf("TrimJSON = %q, want 原样返回", got)
	}
	if got := TrimJSON(raw, 0); got != raw {
		t.Fatalf("预算 0 时 TrimJSON = %q, want 原样返回", got)
	}
}

// TestTrimJSONMinimalBudget 校验预算极小时仍返回合法 JSON。
func TestTrimJSONMinimalBudget(t *testing.T) {
	raw := `{"items":[1,2,3],"note":"` + strings.Repeat("x", 500) + `"}`
	trimmed := TrimJSON(raw, 1)
	if !json.Valid([]byte(trimmed)) {
		t.Fatalf("极小预算结果不是合法 JSON: %s", trimmed)
	}
	if trimmed != `{"truncated":true}` {
		t.Fatalf("极小预算结果 = %s, want 最小占位", trimmed)
	}
}
