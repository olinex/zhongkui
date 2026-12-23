// 本文件是固定开销校准的单元测试：首个样本直接采用、后续样本按指数平滑收敛，异常样本被丢弃，
// 无样本档位回退静态上界。

package agent

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/models"
)

// TestPromptOverheadConvergesToRealValue 校验连续两次真实用量后开销估计向真实值收敛：首个样本
// 直接采用，其后按 0.3 权重平滑。
func TestPromptOverheadConvergesToRealValue(t *testing.T) {
	overhead := newPromptOverhead(500)
	slot := models.SlotStandard
	if got := overhead.estimate(slot); got != 500 {
		t.Fatalf("首轮无样本估计 = %d, want 静态上界 500", got)
	}
	// 真实 prompt 2000、消息估算 1000 → 固定开销样本 1000。
	overhead.observe(slot, 2000, 1000, 100000)
	if got := overhead.estimate(slot); got != 1000 {
		t.Fatalf("首个样本估计 = %d, want 1000", got)
	}
	// 第二个样本仍为 1000：1000 + (1000−1000)×0.3 = 1000。
	overhead.observe(slot, 2500, 1500, 100000)
	if got := overhead.estimate(slot); got != 1000 {
		t.Fatalf("第二个样本估计 = %d, want 1000", got)
	}
	// 第三个样本为 2000：1000 + (2000−1000)×0.3 = 1300。
	overhead.observe(slot, 3000, 1000, 100000)
	if got := overhead.estimate(slot); got != 1300 {
		t.Fatalf("收敛后估计 = %d, want 1300", got)
	}
}

// TestPromptOverheadDropsInvalidSamples 校验负样本与超过容量的异常样本被丢弃，估计保持原值。
func TestPromptOverheadDropsInvalidSamples(t *testing.T) {
	overhead := newPromptOverhead(400)
	slot := models.SlotStandard
	// 估算偏大（样本为负）不采纳。
	overhead.observe(slot, 100, 1000, 100000)
	if got := overhead.estimate(slot); got != 400 {
		t.Fatalf("负样本后估计 = %d, want 静态上界 400", got)
	}
	// 样本超过容量不采纳。
	overhead.observe(slot, 200000, 0, 1000)
	if got := overhead.estimate(slot); got != 400 {
		t.Fatalf("超容量样本后估计 = %d, want 静态上界 400", got)
	}
	// 未携带用量（0）不采纳。
	overhead.observe(slot, 0, 0, 1000)
	if got := overhead.estimate(slot); got != 400 {
		t.Fatalf("零用量后估计 = %d, want 静态上界 400", got)
	}
}

// TestPromptOverheadKeepsSlotsIndependent 校验校准按档位隔离：一个档位的样本不影响另一个档位。
func TestPromptOverheadKeepsSlotsIndependent(t *testing.T) {
	overhead := newPromptOverhead(300)
	overhead.observe(models.SlotStandard, 1300, 300, 100000)
	if got := overhead.estimate(models.SlotStandard); got != 1000 {
		t.Fatalf("standard 估计 = %d, want 1000", got)
	}
	if got := overhead.estimate(models.SlotAdvanced); got != 300 {
		t.Fatalf("advanced 估计 = %d, want 静态上界 300", got)
	}
}
