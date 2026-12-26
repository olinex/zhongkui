package skill

import (
	"regexp"
	"strings"
	"testing"
)

// builtinPlaceholderRE 匹配内置技能正文中的模板变量 {{...}}。
var builtinPlaceholderRE = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// builtinContentRunesVariable 是内置技能正文支持的唯一模板变量（正文 rune 上限）。
const builtinContentRunesVariable = "{{.MaxContentRunes}}"

// TestBuiltinContentPlaceholders 校验内置正文里的模板变量都在已知集合内：未知变量渲染时会报错，
// 属作者侧缺陷。
func TestBuiltinContentPlaceholders(t *testing.T) {
	for _, spec := range BuiltinSkills {
		for _, token := range builtinPlaceholderRE.FindAllString(spec.Content, -1) {
			if token != builtinContentRunesVariable {
				t.Errorf("builtin skill %q carries an unknown template variable %q", spec.Name, token)
			}
		}
	}
}

// TestBuiltinSkillsRender 校验全部内置正文都能按生效参数渲染，且渲染结果仍满足正文双阈值：
// 渲染是内置正文进入系统提示前的唯一模板步骤，模板语法错误或超长都须在 CI 拦截。
func TestBuiltinSkillsRender(t *testing.T) {
	for _, spec := range BuiltinSkills {
		rendered, err := RenderBuiltinContent(spec.Content, builtinContentGuardLimits.MaxRunes)
		if err != nil {
			t.Fatalf("builtin skill %q: render error = %v", spec.Name, err)
		}
		if strings.Contains(rendered, "{{") {
			t.Errorf("builtin skill %q: rendered content still carries a template action", spec.Name)
		}
		if err := ValidateContent(rendered, builtinContentGuardLimits); err != nil {
			t.Errorf("builtin skill %q: %v", spec.Name, err)
		}
	}
}

// builtinContentGuardLimits 是内置技能正文的编译期守卫阈值：内置正文随代码发布、读不到库内参数，
// 故在测试期以固定阈值拦截「内置正文过长」。取值与出厂参数（skill.maxContentRunes = 20000、
// agent.skillReserveTokens = 8192）一致，调整出厂值时须同步本处。
var builtinContentGuardLimits = ContentLimits{MaxRunes: 20000, MaxTokens: 8192}

// TestBuiltinSkillsWithinContentLimits 校验全部内置技能正文都在 rune 与估算 token 双阈值内：
// 超出意味着内置技能会在组装处被截断（内容不完整），属须在 CI 拦截的作者侧缺陷。
func TestBuiltinSkillsWithinContentLimits(t *testing.T) {
	for _, spec := range BuiltinSkills {
		if err := ValidateContent(spec.Content, builtinContentGuardLimits); err != nil {
			t.Errorf("builtin skill %q: %v", spec.Name, err)
		}
	}
}
