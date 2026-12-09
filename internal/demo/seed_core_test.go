package demo

import (
	"strings"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/models/core"
)

// TestCapturerEtcdEntriesOnlyConfig 验证采集器只写入配置键（cfg），不写运行状态键（sts）：
// 演示环境没有采集器在运行，伪造在线状态会让「系统状态 - 采集器」页显示不存在的会话。
func TestCapturerEtcdEntriesOnlyConfig(t *testing.T) {
	plan := &Plan{
		Tenant: "demo-status",
		Capturers: []CapturerPlan{{
			Name:      "dmz-sensor-01",
			Version:   "v1.8.3",
			Device:    "eth0",
			SnapLen:   1600,
			Promisc:   true,
			BPF:       "tcp port 443",
			Timeout:   5 * time.Second,
			SessionID: "1f8f9e0a-3c1d-4a5b-8f2e-6d7c8b9a0e1f",
		}},
	}

	entries, err := capturerEtcdEntries(plan)
	if err != nil {
		t.Fatalf("构造采集器 etcd 条目失败：%v", err)
	}
	if len(entries) != len(plan.Capturers) {
		t.Fatalf("条目数 %d 与采集器数 %d 不一致", len(entries), len(plan.Capturers))
	}
	for _, entry := range entries {
		if strings.Contains(entry.key, "/sts") {
			t.Fatalf("不应写入运行状态键：%q", entry.key)
		}
		if !strings.HasSuffix(entry.key, "/cfg") {
			t.Fatalf("采集器键应以 /cfg 结尾，实际为 %q", entry.key)
		}
		config, err := core.UnmarshalAsReporterConfig(entry.value)
		if err != nil {
			t.Fatalf("配置值无法反序列化：%v", err)
		}
		if config.GetDevice() != "eth0" || config.GetTimeout() != 5 || !config.GetEnabled() {
			t.Fatalf("配置内容不正确：%+v", config)
		}
	}
}
