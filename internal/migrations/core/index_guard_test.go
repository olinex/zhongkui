package core

import (
	"regexp"
	"strings"
	"testing"
)

// apiNodeHeadTablePattern 匹配 http_api_nodes_head 的完整建表语句。
var apiNodeHeadTablePattern = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS http_api_nodes_head \(.*?\n\);`)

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
