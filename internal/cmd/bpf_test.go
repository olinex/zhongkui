package cmd

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// TestExpressionCapabilityRows 验证表达式矩阵按后端逐行给出支持状态：
// 语法编译与 afpacket / libpcap 恒为支持，xdp 行随翻译结果切换状态与说明。
func TestExpressionCapabilityRows(t *testing.T) {
	ok := expressionCapabilityRows(wire.FilterReport{
		Expression:       "tcp port 443",
		CBpfInstructions: 12,
		XdpSupported:     true,
		XdpInstructions:  40,
	})
	if len(ok) != 4 {
		t.Fatalf("rows = %d, want 4", len(ok))
	}
	for _, row := range ok[:3] {
		if row.supported != "cli.bpf.supported-yes" {
			t.Fatalf("%s supported = %q, want yes", row.capability, row.supported)
		}
	}
	if ok[0].detailArgs["Count"] != 12 {
		t.Fatalf("syntax detail count = %v, want 12", ok[0].detailArgs["Count"])
	}
	xdp := ok[3]
	if xdp.capability != "cli.bpf.cap-xdp" || xdp.supported != "cli.bpf.supported-yes" {
		t.Fatalf("xdp row = %+v, want supported", xdp)
	}
	if xdp.detailArgs["Count"] != 40 {
		t.Fatalf("xdp detail count = %v, want 40", xdp.detailArgs["Count"])
	}

	bad := expressionCapabilityRows(wire.FilterReport{
		Expression:       "tcp port 443",
		CBpfInstructions: 20,
		Detail:           "xdp is only available on linux",
	})
	xdp = bad[3]
	if xdp.supported != "cli.bpf.supported-no" {
		t.Fatalf("xdp supported = %q, want no", xdp.supported)
	}
	if xdp.detailArgs["Detail"] != "xdp is only available on linux" {
		t.Fatalf("xdp detail = %v, want the translation reason", xdp.detailArgs["Detail"])
	}
}

// TestUsageCapabilityRowsCoverBothStates 验证能力边界矩阵同时给出支持与不支持两类状态。
func TestUsageCapabilityRowsCoverBothStates(t *testing.T) {
	seen := map[string]bool{}
	for _, row := range usageCapabilityRows() {
		seen[row.supported] = true
	}
	for _, want := range []string{"cli.bpf.supported-yes", "cli.bpf.supported-no"} {
		if !seen[want] {
			t.Fatalf("usage rows missing state %q", want)
		}
	}
}

// TestFilterCapabilityKeysResolve 验证矩阵引用的全部 i18n 键在 zh-Hans 下已登记，
// 避免新增行时漏配文案导致表格里出现裸键名。
func TestFilterCapabilityKeysResolve(t *testing.T) {
	zh := base.MustParseLanguage("zh-Hans")
	keys := []string{
		"cli.bpf.col-capability",
		"cli.bpf.col-supported",
		"cli.bpf.col-detail",
		"cli.bpf.expr-title",
	}
	for _, row := range append(usageCapabilityRows(), expressionCapabilityRows(wire.FilterReport{})...) {
		keys = append(keys, row.capability, row.supported, row.detail)
	}
	for _, key := range keys {
		if got := translate.L(zh, key, nil); got == key {
			t.Errorf("missing locale key: %s", key)
		}
	}
}
