package skill

import "testing"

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
