package tagengine

import (
	"context"
	"testing"
)

// TestCompiledGroupEmptyGroupNoPanic 校验空组（无规则、组级查询为 nil）的求值入口安全降级：
// 标签识别、身份识别与逐规则详情都返回空结果而不是 nil 解引用，
// 保证「该租户在该模型下无启用规则」这一常见场景不会让流水线崩溃。
func TestCompiledGroupEmptyGroupNoPanic(t *testing.T) {
	group, err := CompileGroup(context.Background(), nil)
	if err != nil {
		t.Fatalf("CompileGroup(nil) error = %v", err)
	}

	tags, err := group.Recognize(context.Background())
	if err != nil {
		t.Fatalf("Recognize on empty group error = %v", err)
	}
	if len(tags) != 0 {
		t.Fatalf("Recognize on empty group = %v, want empty", tags)
	}

	identity, err := group.RecognizeIdentity(context.Background())
	if err != nil {
		t.Fatalf("RecognizeIdentity on empty group error = %v", err)
	}
	if identity != "" {
		t.Fatalf("RecognizeIdentity on empty group = %q, want empty", identity)
	}

	detail := group.RecognizeWithDetail(context.Background())
	if detail == nil || detail.Error != nil || len(detail.Tags) != 0 || len(detail.Rules) != 0 {
		t.Fatalf("RecognizeWithDetail on empty group = %+v, want empty detail without error", detail)
	}
}
