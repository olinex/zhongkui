package raw

import (
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"

	"zhongkuisec.com/zhongkui/internal/models/network"
)

// http2OrderByColumns 是 http2_transports 排序键的完整契约：
// 与 http_transports 保持一致，前两列固定为 timestamp、tenant 且不得扩展更多列。
var http2OrderByColumns = []string{
	"timestamp",
	"tenant",
	"client_port",
	"server_port",
	"ip_version",
	"client_ip",
	"server_ip",
}

// http2BloomColumns 是 http2_transports 需要 bloom_filter 索引的高基数列。
var http2BloomColumns = []string{"id", "client_ip", "server_ip", "authority", "path", "tcp_stream_id"}

// http2SetColumns 是 http2_transports 需要 set(N) 索引的低基数列。
var http2SetColumns = []string{"method", "rsp_status_code"}

// hasSetIndex 判断建表语句中是否存在指定列的 set(N) 索引。
func hasSetIndex(body, column string) bool {
	pattern := regexp.MustCompile(`(?mi)^\s*INDEX\s+\S+\s+` + regexp.QuoteMeta(column) + `\s+TYPE\s+set\(\d+\)`)
	return pattern.MatchString(body)
}

// http2TableBody 返回 http2_transports 的完整建表语句。
func http2TableBody(t *testing.T) string {
	t.Helper()
	tables := parseCreateTables(t)
	body, ok := tables["http2_transports"]
	if !ok {
		t.Fatal("缺少建表语句: http2_transports")
	}
	return body
}

// http2TableColumns 从建表语句中解析列名（列定义位于 CREATE TABLE 起、) ENGINE 止），
// 并追加后续迁移通过 ALTER TABLE ADD COLUMN 新增的列：建表语句是首版结构，
// 补列由更高版本迁移承载，两者合并后才是真实结构。
func http2TableColumns(t *testing.T) []string {
	t.Helper()
	var columns []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(http2TableBody(t), "\n") {
		trimmed := strings.TrimSpace(line)
		// 列定义到此结束，其后的 ORDER BY / PARTITION BY / TTL 不属于列清单
		if strings.HasPrefix(trimmed, ") ENGINE") {
			break
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "CREATE TABLE") || strings.HasPrefix(trimmed, "INDEX ") ||
			strings.HasPrefix(trimmed, "CONSTRAINT ") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		column := strings.TrimSuffix(fields[0], ",")
		if _, ok := seen[column]; ok {
			continue
		}
		seen[column] = struct{}{}
		columns = append(columns, column)
	}
	if len(columns) == 0 {
		t.Fatal("未从 http2_transports 建表语句解析到任何列")
	}
	for _, column := range alterAddedColumns(t)["http2_transports"] {
		if _, ok := seen[column]; ok {
			continue
		}
		seen[column] = struct{}{}
		columns = append(columns, column)
	}
	return columns
}

// alterAddedColumnsPattern 匹配后续迁移里新增列的 ALTER 语句，捕获「表名 + 新列名」。
var alterAddedColumnsPattern = regexp.MustCompile(`(?mi)^ALTER TABLE(?: IF EXISTS)?\s+(\w+)\s+ADD COLUMN IF NOT EXISTS\s+(\w+)`)

// alterAddedColumns 汇总全部 raw 迁移 Up 段中通过 ALTER TABLE ADD COLUMN 追加的列。
// 只看 Up 段：Down 段的 DROP COLUMN 是对 Up 的撤销，不代表最终结构。
func alterAddedColumns(t *testing.T) map[string][]string {
	t.Helper()
	entries, err := Migrations.ReadDir(".")
	if err != nil {
		t.Fatalf("读取 raw 迁移目录失败: %v", err)
	}
	added := make(map[string][]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		script, err := Migrations.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", entry.Name(), err)
		}
		content := string(script)
		if idx := strings.Index(content, "-- +goose Down"); idx >= 0 {
			content = content[:idx]
		}
		for _, match := range alterAddedColumnsPattern.FindAllStringSubmatch(content, -1) {
			added[match[1]] = append(added[match[1]], match[2])
		}
	}
	return added
}

// http2ModelColumns 返回 Http2Transport 经 gorm 解析出的全部落库列名。
func http2ModelColumns(t *testing.T) []string {
	t.Helper()
	parsed, err := schema.Parse(&network.Http2Transport{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("解析 Http2Transport 的 gorm 列失败: %v", err)
	}
	columns := make([]string, 0, len(parsed.Fields))
	for _, field := range parsed.Fields {
		if field.DBName == "" {
			continue
		}
		columns = append(columns, field.DBName)
	}
	if len(columns) == 0 {
		t.Fatal("未从 Http2Transport 解析到任何 gorm 列")
	}
	return columns
}

// TestHttp2TransportsTableName 校验模型与表名映射。
func TestHttp2TransportsTableName(t *testing.T) {
	if got := (&network.Http2Transport{}).TableName(); got != "http2_transports" {
		t.Errorf("Http2Transport.TableName() = %q, want %q", got, "http2_transports")
	}
}

// TestHttp2TransportsColumnsMatchModel 双向校验建表列与 Http2Transport 的 gorm 列：
// 模型的每个 gorm 列都必须在建表中存在，建表的每一列也必须在模型中存在（防止列漂移）。
func TestHttp2TransportsColumnsMatchModel(t *testing.T) {
	tableColumns := http2TableColumns(t)
	modelColumns := http2ModelColumns(t)

	inTable := make(map[string]struct{}, len(tableColumns))
	for _, column := range tableColumns {
		inTable[column] = struct{}{}
	}
	inModel := make(map[string]struct{}, len(modelColumns))
	for _, column := range modelColumns {
		inModel[column] = struct{}{}
	}
	for _, column := range modelColumns {
		if _, ok := inTable[column]; !ok {
			t.Errorf("Http2Transport 的列 %s 在建表语句中缺失", column)
		}
	}
	for _, column := range tableColumns {
		if _, ok := inModel[column]; !ok {
			t.Errorf("建表语句的列 %s 在 Http2Transport 中缺失", column)
		}
	}
	if len(tableColumns) != len(modelColumns) {
		t.Errorf("建表列数 %d 与模型列数 %d 不一致: table=%v model=%v",
			len(tableColumns), len(modelColumns), tableColumns, modelColumns)
	}
}

// TestHttp2TransportsOrderByContract 校验 ORDER BY 与 h1 表一致：
// 前两列为 timestamp, tenant 且不扩展（列与顺序都必须完全相同）。
func TestHttp2TransportsOrderByContract(t *testing.T) {
	columns := orderByColumns(http2TableBody(t))
	if len(columns) < 2 {
		t.Fatalf("http2_transports 的 ORDER BY 列不足: %v", columns)
	}
	if columns[0] != "timestamp" || columns[1] != "tenant" {
		t.Errorf("http2_transports 的 ORDER BY 应以 timestamp, tenant 开头，实际为 %v", columns)
	}
	if !reflect.DeepEqual(columns, http2OrderByColumns) {
		t.Errorf("http2_transports 的 ORDER BY = %v, want %v", columns, http2OrderByColumns)
	}
}

// TestHttp2TransportsIndexes 校验高基数列建 bloom_filter 索引、低基数列建 set(N) 索引。
func TestHttp2TransportsIndexes(t *testing.T) {
	body := http2TableBody(t)
	for _, column := range http2BloomColumns {
		if !hasBloomIndex(body, column) {
			t.Errorf("http2_transports 的 %s 缺少 bloom_filter 索引", column)
		}
	}
	for _, column := range http2SetColumns {
		if !hasSetIndex(body, column) {
			t.Errorf("http2_transports 的 %s 缺少 set(N) 索引", column)
		}
	}
}

// TestHttp2TransportsPartitionAndTTL 校验分区与保留期与 h1 表一致。
func TestHttp2TransportsPartitionAndTTL(t *testing.T) {
	body := http2TableBody(t)
	for _, want := range []string{
		"PARTITION BY toStartOfHour(created_at)",
		"TTL toDateTime(created_at) + INTERVAL 180 DAY DELETE",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("http2_transports 缺少 %q", want)
		}
	}
}

// TestHttp2TransportsDropOnDown 校验 Down 段落包含 http2_transports 的 DROP。
func TestHttp2TransportsDropOnDown(t *testing.T) {
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	content := string(script)
	idx := strings.Index(content, "-- +goose Down")
	if idx < 0 {
		t.Fatal("001_init.sql 缺少 +goose Down 段")
	}
	if !strings.Contains(content[idx:], "DROP TABLE IF EXISTS http2_transports;") {
		t.Error("+goose Down 段缺少 DROP TABLE IF EXISTS http2_transports;")
	}
}

// createMaterializedViewPattern 匹配 001_init.sql 中单条 CREATE MATERIALIZED VIEW 语句的视图名与完整语句。
var createMaterializedViewPattern = regexp.MustCompile(`(?s)CREATE MATERIALIZED VIEW IF NOT EXISTS (\w+).*?;`)

// materializedViewBody 读取 001_init.sql 并返回指定物化视图的完整建视图语句。
func materializedViewBody(t *testing.T, name string) string {
	t.Helper()
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	for _, match := range createMaterializedViewPattern.FindAllStringSubmatch(string(script), -1) {
		if match[1] == name {
			return match[0]
		}
	}
	t.Fatalf("缺少物化视图: %s", name)
	return ""
}

// TestHttp2TagSummingsMVExists 校验 h2 标签聚合物化视图存在、写入 tag_summings 且以 http2_transports 为来源。
func TestHttp2TagSummingsMVExists(t *testing.T) {
	body := materializedViewBody(t, "http2_transports_2_tag_summings_mv")
	for _, want := range []string{
		"TO tag_summings",
		"FROM http2_transports",
		"toStartOfMinute(timestamp) AS minute",
		"arraySort(arrayDistinct(tags)) AS tags",
		"WHERE length(tags) > 0",
		"GROUP BY tenant, minute, model, dimension, item, client_id, user_id, tags",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("http2_transports_2_tag_summings_mv 缺少 %q", want)
		}
	}
}

// TestHttp2TagSummingsMVModel 校验 model 字面量为 h2 模型类型键，保证 h1 / h2 聚合落在不同模型分组。
func TestHttp2TagSummingsMVModel(t *testing.T) {
	body := materializedViewBody(t, "http2_transports_2_tag_summings_mv")
	want := "'zhongkuisec.com/zhongkui/internal/models/network.Http2Transport' AS model"
	if !strings.Contains(body, want) {
		t.Errorf("http2_transports_2_tag_summings_mv 的 model 字面量应为 %q", want)
	}
	if strings.Contains(body, "network.HttpTransport' AS model") {
		t.Error("http2_transports_2_tag_summings_mv 的 model 不应混入 h1 模型键")
	}
}

// TestHttp2TagSummingsMVDimensions 校验维度展开与 h1 视图一致：两个指纹签名维度、API 维度（方法 + 空格 + 模板）
// 与两个标识维度（clientId / userId，取值即流量上的标识列）。
func TestHttp2TagSummingsMVDimensions(t *testing.T) {
	body := materializedViewBody(t, "http2_transports_2_tag_summings_mv")
	for _, want := range []string{
		"ARRAY JOIN arrayFilter(x -> x.2 != '', [",
		"('fpTcpClientSig', fp_tcp_client_sig)",
		"('fpTcpServerSig', fp_tcp_server_sig)",
		"('api', if(api = '', '', concat(method, ' ', api)))",
		"('clientId', client_id)",
		"('userId', user_id)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("http2_transports_2_tag_summings_mv 缺少维度展开 %q", want)
		}
	}
}

// TestHttp2TagSummingsMVDropOnDown 校验 Down 段落包含 h2 标签聚合物化视图的 DROP。
func TestHttp2TagSummingsMVDropOnDown(t *testing.T) {
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	content := string(script)
	idx := strings.Index(content, "-- +goose Down")
	if idx < 0 {
		t.Fatal("001_init.sql 缺少 +goose Down 段")
	}
	down := content[idx:]
	if !strings.Contains(down, "DROP VIEW IF EXISTS http2_transports_2_tag_summings_mv;") {
		t.Error("+goose Down 段缺少 DROP VIEW IF EXISTS http2_transports_2_tag_summings_mv;")
	}
	// 与既有 DROP 顺序一致：h1 视图先于 h2 视图，且都先于 tag_summings 表
	h1Idx := strings.Index(down, "DROP VIEW IF EXISTS http_transports_2_tag_summings_mv;")
	h2Idx := strings.Index(down, "DROP VIEW IF EXISTS http2_transports_2_tag_summings_mv;")
	tableIdx := strings.Index(down, "DROP TABLE IF EXISTS tag_summings;")
	if h1Idx < 0 || h2Idx < 0 || tableIdx < 0 || !(h1Idx < h2Idx && h2Idx < tableIdx) {
		t.Error("+goose Down 段的 DROP 顺序应为 h1 视图 → h2 视图 → tag_summings 表")
	}
}
