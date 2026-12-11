package core

import (
	"regexp"
	"strings"
	"testing"
)

// apiNodeHeadTablePattern 匹配 http_api_nodes_head 的完整建表语句。
var apiNodeHeadTablePattern = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS http_api_nodes_head \(.*?\n\);`)

// apiMetaHeadTablePattern 匹配 http_api_meta_head 的完整建表语句（staging 由 LIKE 继承，不在此列）。
var apiMetaHeadTablePattern = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS http_api_meta_head \(.*?\n\);`)

// indexDefinitionPattern 匹配 001_init.sql 中的 CREATE [UNIQUE] INDEX 语句，
// 捕获索引名、表名与括号内的列清单。
var indexDefinitionPattern = regexp.MustCompile(`(?mi)^CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF NOT EXISTS\s+)?(\w+)\s+ON\s+(\w+)\s*\(([^)]*)\)`)

// TestApiNodeHeadReadIndexes 守卫 API 树 head 快照的读取列与索引。
// API 聚合页的树懒加载依赖 tenant 等值过滤与行内 childs_count；
// 缺失这些列或以下索引会让查询退化为全表扫描或额外的回填查询（深层路径下尤其明显），
// 故在此静态锁定迁移声明，防止后续重构误删。
func TestApiNodeHeadReadIndexes(t *testing.T) {
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	content := string(script)

	statement := apiNodeHeadTablePattern.FindString(content)
	if statement == "" {
		t.Fatal("未找到 http_api_nodes_head 建表语句")
	}
	tenantColumn := regexp.MustCompile(`(?mi)^\s*tenant\s+VARCHAR\(64\)\s+NOT NULL`)
	if !tenantColumn.MatchString(statement) {
		t.Error("http_api_nodes_head 缺少 tenant VARCHAR(64) NOT NULL 列：树查询依赖该列做租户隔离")
	}
	childsCountColumn := regexp.MustCompile(`(?mi)^\s*childs_count\s+BIGINT\s+NOT NULL`)
	if !childsCountColumn.MatchString(statement) {
		t.Error("http_api_nodes_head 缺少 childs_count BIGINT NOT NULL 列：子节点查询依赖该列直接返回子节点数量")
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

	required := []struct {
		name    string
		columns string
	}{
		{"idx_http_api_nodes_head_tenant_parent_sequence", "tenant, parent, sequence"},
		{"idx_http_api_nodes_head_type_key", "n_type, key"},
	}
	for _, want := range required {
		got, ok := indices[want.name]
		if !ok {
			t.Errorf("缺少索引 %s：API 树子节点查询依赖该索引避免全表扫描", want.name)
			continue
		}
		if got.table != "http_api_nodes_head" {
			t.Errorf("索引 %s 建在错误表 %s 上，期望 http_api_nodes_head", want.name, got.table)
		}
		if got.columns != want.columns {
			t.Errorf("索引 %s 的列为 %q，期望 %q", want.name, got.columns, want.columns)
		}
	}
}

// TestApiMetaHeadProtocolColumn 守卫 API 元信息 head 快照的协议隔离声明：
// 协议是 API 身份的一部分，同一路径模板在两种协议下各占一行；
// 唯一索引必须含 protocol，使「租户 + 协议 + id」点查走索引前缀。
func TestApiMetaHeadProtocolColumn(t *testing.T) {
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	content := string(script)

	statement := apiMetaHeadTablePattern.FindString(content)
	if statement == "" {
		t.Fatal("未找到 http_api_meta_head 建表语句")
	}
	protocolColumn := regexp.MustCompile(`(?mi)^\s*protocol\s+VARCHAR\(16\)\s+NOT NULL`)
	if !protocolColumn.MatchString(statement) {
		t.Error("http_api_meta_head 缺少 protocol VARCHAR(16) NOT NULL 列：协议是 API 身份的一部分")
	}

	var unique *struct {
		table   string
		columns string
	}
	for _, match := range indexDefinitionPattern.FindAllStringSubmatch(content, -1) {
		if match[1] != "uq_http_api_meta_head_tenant_protocol_id" {
			continue
		}
		unique = &struct {
			table   string
			columns string
		}{
			table:   match[2],
			columns: strings.Join(strings.Fields(match[3]), " "),
		}
	}
	if unique == nil {
		t.Fatal("缺少唯一索引 uq_http_api_meta_head_tenant_protocol_id：元信息点查依赖该索引")
	}
	if unique.table != "http_api_meta_head" {
		t.Errorf("唯一索引建在错误表 %s 上，期望 http_api_meta_head", unique.table)
	}
	if unique.columns != "tenant, protocol, id" {
		t.Errorf("唯一索引的列为 %q，期望 %q", unique.columns, "tenant, protocol, id")
	}

	// staging 用 LIKE ... INCLUDING ALL 继承列与索引，交换表名后读路径仍可用
	staging := regexp.MustCompile(`(?mi)^CREATE TABLE IF NOT EXISTS http_api_meta_head_staging \(LIKE http_api_meta_head INCLUDING ALL\);`)
	if !staging.MatchString(content) {
		t.Error("http_api_meta_head_staging 必须以 LIKE http_api_meta_head INCLUDING ALL 创建，才能继承 protocol 列与唯一索引")
	}
}
