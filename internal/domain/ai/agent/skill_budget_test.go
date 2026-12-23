package agent

import (
	"context"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/skill"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// newSkillTestExecutor 构造只用于技能预算与截断断言的执行器：注入参数、容量回调与空的开销校准器。
func newSkillTestExecutor(t *testing.T, overrides map[string]string) *Executor {
	t.Helper()
	return &Executor{
		params:   testParams(overrides),
		overhead: newPromptOverhead(0),
		deps: Deps{SlotContextLimit: func(models.Slot) int {
			return 100000
		}},
	}
}

// TestTruncateSkillContentConvergesToLimits 校验组装处的技能正文截断：超出 rune / 估算 token 阈值
// 时截断到阈值内并追加标记，未超限时原样返回。
func TestTruncateSkillContentConvergesToLimits(t *testing.T) {
	exec := newSkillTestExecutor(t, map[string]string{
		"skill.maxContentRunes":    "100",
		"agent.skillReserveTokens": "60",
	})
	long := strings.Repeat("技能正文", 200)
	got := exec.truncateSkillContent(context.Background(), long)
	if !strings.HasSuffix(got, skill.ContentTruncationMarker) {
		t.Fatalf("truncated content has no marker: %q", got)
	}
	body := strings.TrimSuffix(got, skill.ContentTruncationMarker)
	if n := len([]rune(body)); n > 100 {
		t.Errorf("truncated runes = %d, want <= 100", n)
	}
	if n := llm.EstimateTokens(body); n > 60 {
		t.Errorf("truncated estimated tokens = %d, want <= 60", n)
	}

	short := "简短技能正文"
	if got := exec.truncateSkillContent(context.Background(), short); got != short {
		t.Fatalf("truncateSkillContent(short) = %q, want unchanged", got)
	}
}

// TestBudgetLimitsForAccountsSkillReserve 校验预算规划计入技能段：技能正文的估算 token 增加到固定
// 开销，并以 agent.skillReserveTokens 封顶（超长技能不会挤占历史预算）。
func TestBudgetLimitsForAccountsSkillReserve(t *testing.T) {
	exec := newSkillTestExecutor(t, map[string]string{
		"skill.maxContentRunes":    "20000",
		"agent.skillReserveTokens": "100",
	})
	base := exec.BudgetLimits(models.SlotStandard)
	withSkill := exec.BudgetLimitsFor(models.SlotStandard, "短技能")
	if withSkill.Overhead <= base.Overhead {
		t.Fatalf("overhead with skill = %d, want > %d", withSkill.Overhead, base.Overhead)
	}

	// 超长正文按预留上限封顶：固定开销最多增加 agent.skillReserveTokens。
	huge := strings.Repeat("中", 5000)
	capped := exec.BudgetLimitsFor(models.SlotStandard, huge)
	if got := capped.Overhead - base.Overhead; got != 100 {
		t.Fatalf("skill overhead = %d, want the reserve cap 100", got)
	}
	if capped.Budget() >= base.Budget() {
		t.Fatalf("budget with an oversized skill = %d, want less than %d", capped.Budget(), base.Budget())
	}
}
