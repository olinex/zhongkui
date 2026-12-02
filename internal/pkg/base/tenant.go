package base

// TenantScope 返回一次跨租户操作应覆盖的租户集合：调用方限定的租户（如非空）
// 加上内置系统租户（承载由代码声明的公开共享数据，对所有租户可见）。
//
// 租户为空时不追加系统作用域，保持既有「空租户不命中任何数据」的语义；租户本身
// 为系统租户时不重复。结果按「调用方租户在前、系统租户在后」排列，可直接用于
// SQL 的 `IN` 条件（如 `tenant_name IN ?`）。
//
// 注意与视图层「用户可访问租户」的区别：后者（user.go 的 UserSelfAuthorizationInfoGet）
// 按用户 g 行推导，仅持有 "*" 关系时才返回全部租户（含 system），与本函数方向不同。
func TenantScope(tenantName string) []string {
	names := []string{tenantName}
	if tenantName != "" && tenantName != SystemTenant {
		names = append(names, SystemTenant)
	}
	return names
}
