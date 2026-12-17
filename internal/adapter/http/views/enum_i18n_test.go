package views

import (
	// 标准库
	"strconv"
	"testing"

	// internal — 枚举归属包：blank import 触发各包 init() 的注册/条目派生，保证 enum.List()
	// 覆盖全量枚举类；若某个归属包被移出本清单，其类会静默缺失，由下方空注册表断言拦截
	_ "zhongkuisec.com/zhongkui/internal/adapter/http/config"
	_ "zhongkuisec.com/zhongkui/internal/adapter/worker"
	_ "zhongkuisec.com/zhongkui/internal/domain/ai"
	_ "zhongkuisec.com/zhongkui/internal/domain/ai/tools/mcp"
	_ "zhongkuisec.com/zhongkui/internal/domain/metrics"
	_ "zhongkuisec.com/zhongkui/internal/domain/notify"
	_ "zhongkuisec.com/zhongkui/internal/domain/tagengine"
	_ "zhongkuisec.com/zhongkui/internal/models/ai"
	_ "zhongkuisec.com/zhongkui/internal/models/core"
	_ "zhongkuisec.com/zhongkui/internal/models/network"
	_ "zhongkuisec.com/zhongkui/internal/models/tag"
	_ "zhongkuisec.com/zhongkui/internal/pkg/auth"
	_ "zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
	_ "zhongkuisec.com/zhongkui/internal/pkg/docconv"
	_ "zhongkuisec.com/zhongkui/internal/pkg/llm"
	_ "zhongkuisec.com/zhongkui/internal/pkg/message"
	_ "zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	_ "zhongkuisec.com/zhongkui/internal/pkg/redis"
	_ "zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"

	// internal — 被测依赖
	// apitree/http 同时是 apiNodeType / apiValueType 的归属包（import 即触发其 init 注册），
	// 其 MatchLabel 是 apiValueType 文案口径的单一来源。
	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// missingEnumKeySentinel 是必定未注册的 i18n 键，用于验证「未命中返回键本身」这一判定前提
// 成立，避免守卫测试因判定方式失效而空转（与 param_i18n_test.go 的哨兵用法一致）。
const missingEnumKeySentinel = "enum.__missingEnumClass__.__missingEntry__"

// TestEnumClassesHaveBilingualLabels 守卫「枚举注册表」与「双语 label 文案」不漂移：
// 注册表每个枚举类、每个条目的 label 键 enum.<类名>.<key> 在每种支持语言下都必须能解析，
// 否则 /admin/enum/list 会把裸 i18n 键返给前端。注册表内无文案副本，缺翻译无处回退，故新增
// 枚举类/条目忘记补语言文件时由本测试在构建阶段暴露。测试同时断言注册表非空（blank import
// 的归属包 init 确实执行）且每个类至少一条目（RegisterSource 类不空转）。
func TestEnumClassesHaveBilingualLabels(t *testing.T) {
	if got := translate.L(base.DefaultLanguage, missingEnumKeySentinel, nil); got != missingEnumKeySentinel {
		t.Fatalf("translate.L(%q) = %q, want the key itself; the miss check of this test is unsound", missingEnumKeySentinel, got)
	}
	classes := enum.List()
	if len(classes) == 0 {
		t.Fatal("enum registry is empty: the blank-imported owner packages did not run their registration")
	}
	for _, class := range classes {
		if len(class.Entries) == 0 {
			t.Errorf("enum class %q has no entries; its label guard runs vacuously", class.Name)
			continue
		}
		for _, entry := range class.Entries {
			key := class.LabelKey(entry.Key)
			for _, lang := range base.SupportLanguages {
				if got := translate.L(&lang, key, nil); got == key {
					t.Errorf("translate[%s] misses %q declared by enum class %q", lang.String(), key, class.Name)
				}
			}
		}
	}
}

// TestApiValueTypeLabelsFollowMatchLabel 守卫枚举类 apiValueType 的 label 与后端
// MatchLabel 的标签输出逐字一致：前端展示的 "<int>" 必须与 API 路径模板串里的
// "<int>" 同一种写法，否则同一棵树上的值类型会出现两套文案。
func TestApiValueTypeLabelsFollowMatchLabel(t *testing.T) {
	class, ok := enum.Get("apiValueType")
	if !ok {
		t.Fatal("枚举类 apiValueType 未注册")
	}
	if len(class.Entries) == 0 {
		t.Fatal("枚举类 apiValueType 没有条目")
	}
	for _, entry := range class.Entries {
		vtype, err := strconv.ParseInt(entry.Value, 10, 64)
		if err != nil {
			t.Errorf("枚举条目 %s 的 value %q 不是十进制数值: %v", entry.Key, entry.Value, err)
			continue
		}
		want := apithttp.MatchLabel(models.ValueType(vtype))
		key := class.LabelKey(entry.Key)
		for _, lang := range base.SupportLanguages {
			if got := translate.L(&lang, key, nil); got != want {
				t.Errorf("translate[%s] of %q = %q, want %q (backend MatchLabel)", lang.String(), key, got, want)
			}
		}
	}
}
