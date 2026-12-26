package config

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// fixturePath 是 Agent 参数出厂值的种子文件路径（相对本包目录）。
const fixturePath = "../../../migrations/core/002_fixtures.sql"

// paramRowPattern 匹配 002_fixtures.sql 中 agent_params 的 VALUES 行：键 + 值，值既可为
// 美元引用（$$...$$，提示词正文）也可为单引号字面量。
var paramRowPattern = regexp.MustCompile(`(?s)\(\s*'([^']+)',\s*(?:\$\$(.*?)\$\$|'([^']*)')\s*\)`)

// TestAgentParamsFixtureMatchesRegistry 守卫「代码内参数声明」与「migrate fixture」不漂移：
// fixture 必须为注册表声明的每个键（且仅为这些键）种子化出厂值，且整组出厂值可经
// DecodeSettings 通过类型、封闭取值与跨键关系校验。新增参数若忘记补 fixture，启动期强校验
// 会中止服务，此测试在更早的构建阶段暴露问题。
func TestAgentParamsFixtureMatchesRegistry(t *testing.T) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s error = %v", fixturePath, err)
	}
	section := agentParamsSection(t, string(raw))
	literals := make(map[string]string)
	for _, m := range paramRowPattern.FindAllStringSubmatch(section, -1) {
		key := m[1]
		value := m[2]
		if value == "" {
			value = m[3]
		}
		if _, dup := literals[key]; dup {
			t.Errorf("fixture declares key %q more than once", key)
		}
		literals[key] = value
	}
	if len(literals) == 0 {
		t.Fatal("no agent parameter row found in the fixture")
	}
	if _, err := DecodeSettings(literals); err != nil {
		t.Errorf("fixture factory values do not pass the parameter validation: %v", err)
	}
	for _, spec := range Specs {
		value, ok := literals[spec.Key]
		if !ok {
			t.Errorf("fixture misses the parameter %q declared by the registry", spec.Key)
			continue
		}
		if value == "" {
			t.Errorf("fixture seeds the parameter %q with an empty value", spec.Key)
			continue
		}
		delete(literals, spec.Key)
	}
	for key := range literals {
		t.Errorf("fixture seeds the parameter %q which the registry does not declare", key)
	}
}

// TestPromptContractViolation 校验提示词正文的分层契约校验：解析标记、模板变量、未渲染痕迹与写死
// 的数值上限都被识别，只描述口径的业务文案通过。
func TestPromptContractViolation(t *testing.T) {
	cases := []struct {
		// name 用例名
		name string
		// value 待校验的提示词正文
		value string
		// want 期望识别出的片段（空串表示合规）
		want string
	}{
		{"clean", "仅依据上下文回答；上下文没有答案时说明不知道，不得编造事实。", ""},
		{"inline marker", "在回答末尾输出 <!--next_steps 段。", "<!--next_steps"},
		{"template action", "长度不超过 {{.MaxRunes}}。", "{{"},
		{"unrendered value", "上限为 <no value>。", "<no value>"},
		{"citation marker", "来源编号写作 [n]。", "[n]"},
		{"limit phrase", "标题不超过 24 个字符。", "不超过 24"},
		{"unit phrase", "输出 1-3 条推荐。", "3 条"},
		{"chinese numeral", "控制在二十个字符以内。", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := PromptContractViolation(c.value); got != c.want {
				t.Errorf("PromptContractViolation(%q) = %q, want %q", c.value, got, c.want)
			}
		})
	}
}

// TestFixturePromptsSatisfyPromptContract 守卫出厂提示词正文符合分层契约：默认值必须能通过参数
// 写入接口的同一校验，避免新装库自带一个再也改不回去的违规值。
func TestFixturePromptsSatisfyPromptContract(t *testing.T) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s error = %v", fixturePath, err)
	}
	section := agentParamsSection(t, string(raw))
	checked := 0
	for _, m := range paramRowPattern.FindAllStringSubmatch(section, -1) {
		spec, ok := Lookup(m[1])
		if !ok || spec.Kind != ParamKindText {
			continue
		}
		value := m[2]
		if value == "" {
			value = m[3]
		}
		checked++
		if token := PromptContractViolation(value); token != "" {
			t.Errorf("fixture prompt %s violates the prompt contract with %q", m[1], token)
		}
	}
	if checked == 0 {
		t.Fatal("no text parameter fixture found; the prompt contract guard checked nothing")
	}
}

// agentParamsSection 截取 fixture 中 agent_params 的 INSERT 段（到 ON CONFLICT 结束），
// 使行匹配不受文件其余内容影响。
func agentParamsSection(t *testing.T, raw string) string {
	t.Helper()
	start := strings.Index(raw, "INSERT INTO agent_params")
	if start < 0 {
		t.Fatalf("%s has no INSERT INTO agent_params section", fixturePath)
	}
	rest := raw[start:]
	end := strings.Index(rest, "ON CONFLICT (key) DO NOTHING")
	if end < 0 {
		t.Fatalf("%s: the agent_params INSERT has no ON CONFLICT (key) DO NOTHING clause", fixturePath)
	}
	return rest[:end]
}
