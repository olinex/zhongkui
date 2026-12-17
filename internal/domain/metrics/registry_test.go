package metrics

import (
	// 标准库
	"regexp"
	"strings"
	"testing"
	"unicode"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// missingMetricSpecKeySentinel 是必定未注册的 i18n 键，用于验证「未命中返回键本身」
// 这一判定前提成立，避免双语守卫测试因判定方式失效而空转。
const missingMetricSpecKeySentinel = "metricSpec.__missingMetricKey__.title"

// formulaNumberRe 提取公式中的数字字面量：带小数时整体取出，避免把 "2.5" 拆成 "2" 与 "5"。
var formulaNumberRe = regexp.MustCompile(`\d+(\.\d+)?`)

// formulaSymbolRe 提取公式中的变量与函数记号：允许字母、下划线与求和符号 Σ。
var formulaSymbolRe = regexp.MustCompile(`[A-Za-z_Σ][A-Za-z0-9_]*`)

// TestMetricSpecsComplete 守卫注册表自身的完整性：指标键非空且唯一，分层 / 统计方式 /
// 阈值来源取值合法，单位非空，适用域只含合法识别域，且 L1 分布指标必须给出直方图分桶。
// 注册表是目录接口与看板的唯一口径来源，任何缺字段都会让前端拿到无法解释的条目。
func TestMetricSpecsComplete(t *testing.T) {
	specs := Specs()
	if len(specs) == 0 {
		t.Fatal("识别指标注册表为空：registry.go 未登记任何条目")
	}

	layers := map[Layer]bool{LayerBase: true, LayerTrend: true, LayerQualitative: true}
	stats := map[Stat]bool{
		StatCounter: true, StatGauge: true, StatRatio: true,
		StatQuantile: true, StatScore: true, StatIndex: true,
	}
	thresholds := map[ThresholdSource]bool{
		ThresholdNone: true, ThresholdSystemParam: true,
		ThresholdUserConfig: true, ThresholdStatistical: true,
	}
	domains := map[models.IdentificationDomain]bool{
		models.IdentificationDomainTag:  true,
		models.IdentificationDomainRisk: true,
		models.IdentificationDomainAPI:  true,
	}
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if spec.Key == "" {
			t.Errorf("存在指标键为空的注册条目（层 %q）", spec.Layer)
			continue
		}
		if seen[string(spec.Key)] {
			t.Errorf("指标键重复登记：%s", spec.Key)
		}
		seen[string(spec.Key)] = true

		if !layers[spec.Layer] {
			t.Errorf("指标 %s 的分层取值非法：%q", spec.Key, spec.Layer)
		}
		if !stats[spec.Stat] {
			t.Errorf("指标 %s 的统计方式取值非法：%q", spec.Key, spec.Stat)
		}
		if !thresholds[spec.ThresholdSource] {
			t.Errorf("指标 %s 的阈值来源取值非法：%q", spec.Key, spec.ThresholdSource)
		}
		if spec.Unit == "" {
			t.Errorf("指标 %s 缺少展示单位", spec.Key)
		}

		domainSeen := make(map[models.IdentificationDomain]bool, len(spec.Domains))
		for _, domain := range spec.Domains {
			if !domains[domain] {
				t.Errorf("指标 %s 的适用域取值非法：%q", spec.Key, domain)
			}
			if domainSeen[domain] {
				t.Errorf("指标 %s 的适用域重复：%q", spec.Key, domain)
			}
			domainSeen[domain] = true
		}

		// L1 分布指标必须给出分桶边界，否则前端无法还原分位口径
		if spec.Layer == LayerBase && spec.Stat == StatQuantile && spec.Resolution == "" {
			t.Errorf("L1 分布指标 %s 缺少直方图分桶边界", spec.Key)
		}
	}
}

// TestMetricSpecNoUnjustifiedConstant 守卫公式不夹带未声明的常量：指标阈值来源为 none 时，
// 公式中不允许出现数字字面量——否则口径里隐含了一个既非系统参数、也非用户配置、
// 更非统计推断的判定阈值，看板无法解释该数字从何而来。
// 统计类与参数类来源指标（分位插值、阈值比较）允许出现数字。
func TestMetricSpecNoUnjustifiedConstant(t *testing.T) {
	for _, spec := range Specs() {
		numbers := formulaNumberRe.FindAllString(spec.Formula, -1)
		if len(numbers) == 0 {
			continue
		}
		if spec.ThresholdSource == ThresholdNone {
			t.Errorf("指标 %s 的公式 %q 含数字 %v，但阈值来源为 none：请改用符号表达或声明阈值来源",
				spec.Key, spec.Formula, numbers)
		}
	}
}

// TestMetricSpecsBilingual 守卫注册表与双语文案不漂移：每个登记指标的 title 与 definition
// 键 metricSpec.<key>.title / .definition 在每种支持语言下都必须能解析，否则目录接口会把
// 裸 i18n 键返给前端。注册表内不存文案副本，缺翻译无处回退，故新增条目忘记补语言文件时
// 由本测试暴露。
func TestMetricSpecsBilingual(t *testing.T) {
	// 先确认判定前提成立：未登记的键原样返回，否则「等于键本身」无法识别缺翻译
	if got := translate.L(base.DefaultLanguage, missingMetricSpecKeySentinel, nil); got != missingMetricSpecKeySentinel {
		t.Fatalf("translate.L(%q) = %q, want the key itself; the miss check of this test is unsound",
			missingMetricSpecKeySentinel, got)
	}

	specs := Specs()
	if len(specs) == 0 {
		t.Fatal("识别指标注册表为空：registry.go 未登记任何条目")
	}
	for _, spec := range specs {
		titleKey := TitleKey(string(spec.Key))
		definitionKey := DefinitionKey(string(spec.Key))
		for i := range base.SupportLanguages {
			lang := base.SupportLanguages[i]
			if got := translate.L(&lang, titleKey, nil); got == titleKey {
				t.Errorf("translate[%s] 缺少指标展示名文案 %q", lang.String(), titleKey)
			}
			if got := translate.L(&lang, definitionKey, nil); got == definitionKey {
				t.Errorf("translate[%s] 缺少指标定义文案 %q", lang.String(), definitionKey)
			}
		}
	}
}

// TestMetricSpecFormulaSymbolic 守卫公式必须是纯符号表达式：
// 不得出现中文散文，且每个记号都必须在 formulaVariables 字典中登记。
func TestMetricSpecFormulaSymbolic(t *testing.T) {
	for _, spec := range Specs() {
		for _, r := range spec.Formula {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("指标 %s 的公式 %q 含中文字符 %q：自然语言说明应写入 definition 文案",
					spec.Key, spec.Formula, string(r))
				break
			}
		}
		for _, symbol := range formulaSymbolRe.FindAllString(spec.Formula, -1) {
			if _, ok := FormulaVariableLabelKey(symbol); !ok {
				t.Errorf("指标 %s 的公式 %q 使用了未登记记号 %q：请在 formulaVariables 补充字典条目",
					spec.Key, spec.Formula, symbol)
			}
		}
	}
}

// TestFormulaVariablesBilingual 守卫公式字典的本地化完整性：每个记号的说明在每种支持语言下
// 都必须能解析，否则目录接口会把裸 i18n 键返给前端。
func TestFormulaVariablesBilingual(t *testing.T) {
	variables := FormulaVariables()
	if len(variables) == 0 {
		t.Fatal("公式字典为空：未登记任何变量或函数")
	}
	seen := make(map[string]struct{}, len(variables))
	for _, variable := range variables {
		if strings.TrimSpace(variable.Symbol) == "" {
			t.Error("公式字典存在空记号")
			continue
		}
		if _, ok := seen[variable.Symbol]; ok {
			t.Errorf("公式字典重复登记记号 %q", variable.Symbol)
		}
		seen[variable.Symbol] = struct{}{}
		for i := range base.SupportLanguages {
			lang := base.SupportLanguages[i]
			if got := translate.L(&lang, variable.LabelKey, nil); got == variable.LabelKey {
				t.Errorf("translate[%s] 缺少公式记号 %q 的说明文案 %q", lang.String(), variable.Symbol, variable.LabelKey)
			}
		}
	}
}
