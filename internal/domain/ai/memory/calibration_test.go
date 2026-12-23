package memory

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// TestByteRatioDefaults 校验未校准时取默认经验比。
func TestByteRatioDefaults(t *testing.T) {
	ratio := newByteRatio()
	if got := ratio.bytesPerToken(); got != approxBytesPerToken {
		t.Errorf("bytesPerToken() = %v, want the default %v", got, approxBytesPerToken)
	}
	if ratio.samples != 0 {
		t.Errorf("samples = %d, want 0 before any observation", ratio.samples)
	}
}

// TestByteRatioObserve 校验真实样本的采纳与平滑：首个样本直接采用，之后按固定权重靠拢新样本，
// 采样结果标记为采纳并给出原始比值。
func TestByteRatioObserve(t *testing.T) {
	ratio := newByteRatio()
	// 首个样本直接采用：350 字节 / 100 token = 3.5
	sample := ratio.observe(350, 100, false)
	if !sample.Adopted || sample.Reason != byteRatioResultAdopted {
		t.Fatalf("first sample = %+v, want adopted", sample)
	}
	if math.Abs(sample.Ratio-3.5) > 1e-9 {
		t.Errorf("sample ratio = %v, want 3.5", sample.Ratio)
	}
	if got := ratio.bytesPerToken(); math.Abs(got-3.5) > 1e-9 {
		t.Fatalf("bytesPerToken() = %v, want the first sample 3.5", got)
	}
	// 第二个样本 400 / 100 = 4，按 0.3 权重靠拢：3.5 + (4 − 3.5) × 0.3 = 3.65
	ratio.observe(400, 100, false)
	if got := ratio.bytesPerToken(); math.Abs(got-3.65) > 1e-9 {
		t.Errorf("bytesPerToken() = %v, want the smoothed 3.65", got)
	}
	if ratio.samples != 2 || ratio.samplesCount() != 2 {
		t.Errorf("samples = %d/%d, want 2", ratio.samples, ratio.samplesCount())
	}
}

// TestByteRatioRejectsSamplesWithReasons 校验各类无效样本都不参与校准，且返回明确原因：
// 过短、无用量、截断、低于下界与高于上界。
func TestByteRatioRejectsSamplesWithReasons(t *testing.T) {
	cases := []struct {
		name             string
		sampleBytes      int
		completionTokens int
		truncated        bool
		want             string
	}{
		{name: "truncated summary", sampleBytes: 300, completionTokens: 100, truncated: true, want: byteRatioResultTruncated},
		{name: "too short", sampleBytes: 10, completionTokens: 100, want: byteRatioResultTooShort},
		{name: "no usage", sampleBytes: 300, completionTokens: 0, want: byteRatioResultNoUsage},
		{name: "below min", sampleBytes: 50, completionTokens: 100, want: byteRatioResultBelowMin},
		{name: "above max", sampleBytes: 10000, completionTokens: 100, want: byteRatioResultAboveMax},
	}
	ratio := newByteRatio()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sample := ratio.observe(c.sampleBytes, c.completionTokens, c.truncated)
			if sample.Adopted {
				t.Fatalf("sample = %+v, want a rejection", sample)
			}
			if sample.Reason != c.want {
				t.Errorf("reason = %q, want %q", sample.Reason, c.want)
			}
		})
	}
	if got := ratio.bytesPerToken(); got != approxBytesPerToken {
		t.Errorf("bytesPerToken() = %v, want the default %v after invalid samples", got, approxBytesPerToken)
	}
	if ratio.samples != 0 {
		t.Errorf("samples = %d, want 0 after invalid samples", ratio.samples)
	}
}

// TestObserveByteRatioSkipsTruncatedSummary 校验摘要被 session.maxContextBytes 截断时不采样
// （字节数与 completion tokens 已不对应），未截断的摘要按「字节 / token」参与校准。
func TestObserveByteRatioSkipsTruncatedSummary(t *testing.T) {
	service := &Service{
		params: testParams(t, map[string]string{"session.maxContextBytes": "80"}),
		ratio:  newByteRatio(),
	}
	ctx := context.Background()
	usage := &schema.TokenUsage{CompletionTokens: 20}
	// 40 个中文字符 = 120 字节，达到上限，视为已截断
	service.observeByteRatio(ctx, strings.Repeat("中", 40), usage)
	if service.ratio.samples != 0 {
		t.Fatalf("samples = %d, want 0 for a truncated summary", service.ratio.samples)
	}
	// 20 个中文字符 = 60 字节，未截断：60 / 20 = 3
	service.observeByteRatio(ctx, strings.Repeat("中", 20), usage)
	if service.ratio.samples != 1 {
		t.Fatalf("samples = %d, want 1 for an intact summary", service.ratio.samples)
	}
	if got := service.ratio.bytesPerToken(); math.Abs(got-3) > 1e-9 {
		t.Errorf("bytesPerToken() = %v, want 3", got)
	}
	// 没有用量时同样不采样
	service.observeByteRatio(ctx, strings.Repeat("中", 20), nil)
	if service.ratio.samples != 1 {
		t.Errorf("samples = %d, want 1 after a usage-less call", service.ratio.samples)
	}
}
