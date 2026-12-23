// 本文件是动作枚举与续跑目标映射的守卫测试：动作常量集合必须被 mapActionTargets 全覆盖，
// 新增动作却漏补映射时，管理器构造期（validateActionRegistry）与本测试同时失败。

package turns

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestActionRegistryMapCoversEveryAction 校验每个已登记助手动作都被续跑目标映射显式处理（映射或
// 显式拒绝），未登记取值才允许落到 errActionUnmapped。
func TestActionRegistryMapCoversEveryAction(t *testing.T) {
	if err := validateActionRegistry(); err != nil {
		t.Fatalf("validateActionRegistry() = %v", err)
	}
	for _, action := range models.AllAgentActions() {
		if _, err := mapActionTargets(contract.ActionRequest{Action: action}, nil); errors.Is(err, errActionUnmapped) {
			t.Fatalf("动作 %q 未被 mapActionTargets 覆盖", action)
		}
	}
}

// TestActionRegistryRejectsUnknownAction 校验未登记取值落到 errActionUnmapped（而不是被静默当作
// 无续跑目标），启动期校验据此发现漏映射。
func TestActionRegistryRejectsUnknownAction(t *testing.T) {
	_, err := mapActionTargets(contract.ActionRequest{Action: models.AgentAction("unknown.action")}, nil)
	if !errors.Is(err, errActionUnmapped) {
		t.Fatalf("未知动作错误 = %v, want errActionUnmapped", err)
	}
}
