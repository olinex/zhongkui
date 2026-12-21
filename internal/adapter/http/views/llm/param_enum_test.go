package llm

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	// 标准库
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestParamSpecsEnumTypesRegistered 守卫参数注册表的枚举类引用不漂移：声明了 EnumType 的参数，
// 其枚举类必须已在枚举注册表登记，且封闭取值清单内的每个字面量都是该类条目的 value。
// 否则前端会按一个不存在的枚举类取 label，或对清单内的取值取不到 label 而裸显字面量。
func TestParamSpecsEnumTypesRegistered(t *testing.T) {
	for _, spec := range config.Specs {
		if spec.EnumType == "" {
			continue
		}
		class, ok := enum.Get(spec.EnumType)
		if !ok {
			t.Errorf("parameter %q references the unregistered enum class %q", spec.Key, spec.EnumType)
			continue
		}
		for _, option := range spec.Options {
			if _, ok := class.EntryByValue(option); !ok {
				t.Errorf("parameter %q lists option %q which is not a value of the enum class %q",
					spec.Key, option, spec.EnumType)
			}
		}
	}
}

// TestLlmSlotEnumMatchesSlotCatalog 守卫档位枚举类与档位清单不漂移：枚举类 llmSlot 的条目
// 除首位的 none（「未指定档位」）外，必须与 models.AllSlots 一一对应（value 相同、顺序一致）。
// 二者分别声明在 search.toml 与 pkgllm 中，而参数 agent.defaultSlot 的取值清单取自后者、
// 展示 label 取自前者，任一侧新增档位而未同步另一侧，都会让该档位在下拉里丢掉本地化文案。
func TestLlmSlotEnumMatchesSlotCatalog(t *testing.T) {
	class, ok := enum.Get("llmSlot")
	if !ok {
		t.Fatal("the llmSlot enum class is not registered")
	}
	if len(class.Entries) != len(models.AllSlots)+1 {
		t.Fatalf("the llmSlot enum class has %d entries, want %d (none plus models.AllSlots)",
			len(class.Entries), len(models.AllSlots)+1)
	}
	if class.Entries[0].Value != string(models.SlotNone) {
		t.Errorf("llmSlot entry #0 is %q, want the none slot %q", class.Entries[0].Value, models.SlotNone)
	}
	for i, slot := range models.AllSlots {
		if class.Entries[i+1].Value != string(slot) {
			t.Errorf("llmSlot entry #%d is %q, models.AllSlots #%d is %q",
				i+1, class.Entries[i+1].Value, i, slot)
		}
	}
}
