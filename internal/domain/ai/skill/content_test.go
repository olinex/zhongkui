package skill

import (
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// TestValidateContentRejectsOverlong 校验技能正文的双阈值：空正文、rune 超限与估算 token 超限都
// 被拒绝，合法正文通过。
func TestValidateContentRejectsOverlong(t *testing.T) {
	limits := ContentLimits{MaxRunes: 10, MaxTokens: 8}
	cases := []struct {
		// name 子测试名
		name string
		// content 待校验正文
		content string
		// wantErr 是否期望被拒绝
		wantErr bool
	}{
		{"blank", "   ", true},
		{"within limits", "12345678", false},
		{"too many runes", "12345678901", true},
		{"too many tokens", strings.Repeat("中", 9), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateContent(tc.content, limits)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateContent(%q) = nil, want an error", tc.content)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateContent(%q) error = %v", tc.content, err)
			}
		})
	}
}

// TestTruncateContentConvergesToLimits 校验截断原语：rune 与估算 token 双阈值都生效，截断后追加
// 固定标记，未超限时原样返回且不标记。
func TestTruncateContentConvergesToLimits(t *testing.T) {
	limits := ContentLimits{MaxRunes: 10, MaxTokens: 6}
	content := strings.Repeat("中", 100)
	truncated, wasTruncated := TruncateContent(content, limits)
	if !wasTruncated {
		t.Fatal("TruncateContent() did not report truncation")
	}
	if !strings.HasSuffix(truncated, ContentTruncationMarker) {
		t.Fatalf("truncated content has no marker: %q", truncated)
	}
	body := strings.TrimSuffix(truncated, ContentTruncationMarker)
	if n := len([]rune(body)); n > limits.MaxRunes {
		t.Errorf("truncated runes = %d, want <= %d", n, limits.MaxRunes)
	}
	if n := llm.EstimateTokens(body); n > limits.MaxTokens {
		t.Errorf("truncated estimated tokens = %d, want <= %d", n, limits.MaxTokens)
	}

	short := "短正文"
	if got, wasTruncated := TruncateContent(short, limits); wasTruncated || got != short {
		t.Fatalf("TruncateContent(%q) = (%q, %v), want unchanged", short, got, wasTruncated)
	}
}
