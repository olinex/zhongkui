// 本文件覆盖工具租户黑名单的视图层行为：入参结构校验与「整体替换 / 清空」落库语义。
package llm

import (
	"strings"
	"testing"

	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/models"
	aimodel "zhongkuisec.com/zhongkui/internal/models/ai"
	pkgvalidator "zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// TestLlmToolBlacklistSetInValidation 校验黑名单入参的字段级规则：空清单合法，重复项、空项、
// 首尾空白与超过 100 条均被结构体校验拒绝，处理层无需再裁剪或去重。
func TestLlmToolBlacklistSetInValidation(t *testing.T) {
	cases := []struct {
		name    string
		names   []string
		wantErr bool
	}{
		{name: "empty list", names: nil},
		{name: "valid names", names: []string{"ns-a", "ns-b"}},
		{name: "duplicate", names: []string{"ns-a", "ns-a"}, wantErr: true},
		{name: "empty item", names: []string{"ns-a", ""}, wantErr: true},
		{name: "untrimmed item", names: []string{" ns-a"}, wantErr: true},
		{name: "too many items", names: tooManyTenantNames(), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := pkgvalidator.Validate.Struct(LlmToolBlacklistSetIn{TenantNames: tc.names})
			if tc.wantErr && err == nil {
				t.Fatalf("validation error = nil, want a rejection for %v", tc.names)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validation error = %v, want the request accepted", err)
			}
		})
	}
}

// tooManyTenantNames 构造超过单次上限（100）的租户名清单。
func tooManyTenantNames() []string {
	names := make([]string, 101)
	for i := range names {
		names[i] = "ns-" + strings.Repeat("x", i)
	}
	return names
}

// TestReplaceToolTenantBlacklist 校验整体替换语义：旧行被清掉、新清单落库，空清单等价于清空。
func TestReplaceToolTenantBlacklist(t *testing.T) {
	db := newSyncTestDB(t)
	tool := seedSyncTool(t, db, "tool-a", models.ToolSourceBuiltin, nil, "", "", true)
	if err := replaceToolTenantBlacklist(db, tool.ID, []string{"ns-a", "ns-b"}); err != nil {
		t.Fatalf("replace blacklist error = %v", err)
	}
	if names := blacklistedTenantNamesOf(t, db, tool.ID); len(names) != 2 || names[0] != "ns-a" || names[1] != "ns-b" {
		t.Fatalf("blacklisted tenants = %v, want ns-a and ns-b in order", names)
	}

	if err := replaceToolTenantBlacklist(db, tool.ID, []string{"ns-c"}); err != nil {
		t.Fatalf("replace blacklist again error = %v", err)
	}
	if names := blacklistedTenantNamesOf(t, db, tool.ID); len(names) != 1 || names[0] != "ns-c" {
		t.Fatalf("blacklisted tenants = %v, want only ns-c after replacement", names)
	}

	if err := replaceToolTenantBlacklist(db, tool.ID, nil); err != nil {
		t.Fatalf("clear blacklist error = %v", err)
	}
	if names := blacklistedTenantNamesOf(t, db, tool.ID); len(names) != 0 {
		t.Fatalf("blacklisted tenants = %v, want the blacklist cleared", names)
	}
}

// blacklistedTenantNamesOf 按工具 ID 查回黑名单租户名（升序），供断言替换结果。
func blacklistedTenantNamesOf(t *testing.T, db *gorm.DB, toolID uint) []string {
	t.Helper()
	var rows []aimodel.LlmToolTenantBlacklist
	if err := db.Where("tool_id = ?", toolID).Order("tenant_name").Find(&rows).Error; err != nil {
		t.Fatalf("query blacklist error = %v", err)
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.TenantName)
	}
	return names
}
