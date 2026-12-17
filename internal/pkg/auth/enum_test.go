package auth

import (
	// 标准库
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestAllDomainsMatchEnumClass 守卫访问密钥领域的具名类型清单与 accessKeyDomain 枚举类一致：
// 领域常量与 AllDomains 必须同源，避免视图层 / 模型层字段的取值空间与注册表漂移。
func TestAllDomainsMatchEnumClass(t *testing.T) {
	values := AllDomains()
	class, ok := enum.Get("accessKeyDomain")
	if !ok {
		t.Fatal("枚举类 accessKeyDomain 未注册")
	}
	if len(values) != len(class.Entries) {
		t.Fatalf("AllDomains 有 %d 个取值，枚举类有 %d 个条目", len(values), len(class.Entries))
	}
	for i, value := range values {
		if class.Entries[i].Value != string(value) {
			t.Errorf("第 %d 个取值 %q 与枚举条目 %q 不一致", i, value, class.Entries[i].Value)
		}
	}
}
