package core

import (
	"regexp"
	"strings"
	"testing"
)

// configChangeEventTablePattern 匹配 config_change_events 的完整建表语句。
var configChangeEventTablePattern = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS config_change_events \(.*?\n\);`)

// configChangeEventDropPattern 匹配 Down 段中 config_change_events 的删除语句。
var configChangeEventDropPattern = regexp.MustCompile(`(?mi)^DROP TABLE IF EXISTS config_change_events;`)

// TestConfigChangeEventTable 守卫配置变更审计表的结构声明。
// 「配置同步」面板的事件时间线与 24 小时变更计数直接查询本表，审计写入
// （internal/domain/configsync）也按本表列名落库；缺列会让面板统计静默失真或写入失败，
// 故在此静态锁定列与索引，防止后续重构误删或改窄字段。
func TestConfigChangeEventTable(t *testing.T) {
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	content := string(script)

	statement := configChangeEventTablePattern.FindString(content)
	if statement == "" {
		t.Fatal("未找到 config_change_events 建表语句：配置变更审计与面板事件时间线依赖该表")
	}
	requiredColumns := []struct {
		column  string
		pattern string
		reason  string
	}{
		{"scope", `(?mi)^\s*scope\s+VARCHAR\(64\)\s+NOT NULL`, "配置域是事件的主过滤维度，面板按 scope 聚合与筛选"},
		{"tenant_name", `(?mi)^\s*tenant_name\s+VARCHAR\(32\)\s+NOT NULL`, "事件必须携带租户归属，空串表示平台级变更，面板按该列过滤"},
		{"change_key", `(?mi)^\s*change_key\s+VARCHAR\(256\)\s+NOT NULL`, "精准收敛键是事件时间线的展示字段，空串表示全量信号"},
		{"revision", `(?mi)^\s*revision\s+BIGINT\s+NOT NULL`, "revision 用于排查事件与权威数据的对应关系"},
		{"source", `(?mi)^\s*source\s+VARCHAR\(128\)\s+NOT NULL`, "来源实例用于定位是哪个进程发布的变更"},
		{"role", `(?mi)^\s*role\s+VARCHAR\(32\)\s+NOT NULL`, "进程角色用于区分 web / worker / cli 发布方"},
		{"reason", `(?mi)^\s*reason\s+VARCHAR\(128\)\s+NOT NULL`, "变更原因用于审计与排障，空串表示未提供"},
		{"occurred_at", `(?mi)^\s*occurred_at\s+TIMESTAMPTZ\s+NOT NULL`, "发生时间决定 24 小时变更计数与 30 天保留期清理"},
		{"updated_at", `(?mi)^\s*updated_at\s+TIMESTAMPTZ\s+NOT NULL`, "updated_at 由 gorm BaseModel 维护，缺列会使审计写入失败"},
	}
	for _, want := range requiredColumns {
		if !regexp.MustCompile(want.pattern).MatchString(statement) {
			t.Errorf("config_change_events 缺少列 %s：%s", want.column, want.reason)
		}
	}

	indices := make(map[string]struct {
		table   string
		columns string
	})
	for _, match := range indexDefinitionPattern.FindAllStringSubmatch(content, -1) {
		indices[match[1]] = struct {
			table   string
			columns string
		}{
			table:   match[2],
			columns: strings.Join(strings.Fields(match[3]), " "),
		}
	}

	index, ok := indices["idx_config_change_events_scope_time"]
	if !ok {
		t.Fatal("缺少索引 idx_config_change_events_scope_time：面板按「scope 等值 + 时间倒序」分页查询事件，缺索引会退化为全表扫描")
	}
	if index.table != "config_change_events" {
		t.Errorf("索引 idx_config_change_events_scope_time 建在错误表 %s 上，期望 config_change_events", index.table)
	}
	if index.columns != "scope, occurred_at DESC" {
		t.Errorf("索引 idx_config_change_events_scope_time 的列为 %q，期望 %q", index.columns, "scope, occurred_at DESC")
	}

	tenantIndex, ok := indices["idx_config_change_events_tenant_time"]
	if !ok {
		t.Fatal("缺少索引 idx_config_change_events_tenant_time：面板按「tenant_name 等值 + 时间倒序」分页查询事件，缺索引会退化为全表扫描")
	}
	if tenantIndex.table != "config_change_events" {
		t.Errorf("索引 idx_config_change_events_tenant_time 建在错误表 %s 上，期望 config_change_events", tenantIndex.table)
	}
	if tenantIndex.columns != "tenant_name, occurred_at DESC" {
		t.Errorf("索引 idx_config_change_events_tenant_time 的列为 %q，期望 %q", tenantIndex.columns, "tenant_name, occurred_at DESC")
	}

	if !configChangeEventDropPattern.MatchString(content) {
		t.Error("缺少 DROP TABLE IF EXISTS config_change_events;：迁移不可回滚会残留审计表")
	}
}
