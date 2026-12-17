package tagengine

import (
	"errors"
	"testing"
)

// TestRuleHitShare 校验标签域规则命中占比的口径：命中规则数占组内规则数的比例，上限为 1，无规则时为 0。
func TestRuleHitShare(t *testing.T) {
	cases := []struct {
		matched int
		total   int
		want    float64
	}{
		{0, 0, 0},
		{0, 3, 0},
		{1, 4, 0.25},
		{3, 3, 1},
		// 组级标签数可能多于规则数，占比按 1 截断。
		{5, 4, 1},
	}
	for _, c := range cases {
		if got := ruleHitShare(c.matched, c.total); got != c.want {
			t.Errorf("命中 %d / 规则 %d 的占比为 %v，期望 %v", c.matched, c.total, got, c.want)
		}
	}
}

// TestCountMatchedRules 校验逐规则统计只计入有标签且未出错的规则。
func TestCountMatchedRules(t *testing.T) {
	rules := map[string]*RuleDetailResult{
		"hit":      {Tags: []string{"a"}},
		"multi":    {Tags: []string{"b", "c"}},
		"miss":     {Tags: nil},
		"failed":   {Tags: []string{"d"}, Error: errors.New("eval failed")},
		"emptyHit": {Tags: []string{}},
	}
	if got := countMatchedRules(rules); got != 2 {
		t.Errorf("命中规则数为 %d，期望 2", got)
	}
	if got := countMatchedRules(nil); got != 0 {
		t.Errorf("无规则时命中规则数为 %d，期望 0", got)
	}
}
