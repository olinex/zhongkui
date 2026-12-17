package ai

import (
	// 标准库
	"strings"
	"testing"
	"zhongkuisec.com/zhongkui/internal/models"
)

// TestParseChatSlot 测试对话档位解析：flash/standard/advanced 合法（容忍空白与大小写），
// embedding 与未知取值非法。
func TestParseChatSlot(t *testing.T) {
	cases := []struct {
		value models.Slot
		want  models.Slot
		ok    bool
	}{
		{"flash", models.SlotFlash, true},
		{" standard ", models.SlotStandard, true},
		{"ADVANCED", models.SlotAdvanced, true},
		{"embedding", "", false},
		{"", "", false},
		{"huge", "", false},
	}
	for _, c := range cases {
		slot, ok := models.ParseChatSlot(c.value)
		if ok != c.ok || slot != c.want {
			t.Errorf("ParseChatSlot(%q) = (%q, %v), want (%q, %v)", c.value, slot, ok, c.want, c.ok)
		}
	}
}

// TestResolveSlot 测试档位优先级解析：显式优先于调用点声明，声明优先于默认；
// 非法取值与全空输入均返回英文错误。
func TestResolveSlot(t *testing.T) {
	slot, err := models.ResolveSlot(models.SlotAdvanced, models.SlotFlash, models.SlotStandard)
	if err != nil || slot != models.SlotAdvanced {
		t.Errorf("ResolveSlot(explicit) = (%q, %v), want (%q, nil)", slot, err, models.SlotAdvanced)
	}
	slot, err = models.ResolveSlot("", models.SlotFlash, models.SlotStandard)
	if err != nil || slot != models.SlotFlash {
		t.Errorf("ResolveSlot(declared) = (%q, %v), want (%q, nil)", slot, err, models.SlotFlash)
	}
	slot, err = models.ResolveSlot("", "", models.SlotStandard)
	if err != nil || slot != models.SlotStandard {
		t.Errorf("ResolveSlot(fallback) = (%q, %v), want (%q, nil)", slot, err, models.SlotStandard)
	}
	if _, err = models.ResolveSlot(models.SlotEmbedding, "", models.SlotStandard); err == nil || !strings.Contains(err.Error(), "invalid chat slot") {
		t.Errorf("ResolveSlot(embedding) error = %v, want invalid-chat-slot error", err)
	}
	if _, err = models.ResolveSlot("", "", ""); err == nil || !strings.Contains(err.Error(), "invalid default chat slot") {
		t.Errorf("ResolveSlot(empty) error = %v, want invalid-default-slot error", err)
	}
}
