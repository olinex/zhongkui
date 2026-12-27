package raw

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// createTablePattern 匹配 001_init.sql 中单条 CREATE TABLE 语句的表名与完整语句
var createTablePattern = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS (\w+) \(.*?\n\).*?;`)

// upperPacketTables 是链路无关的上层逐包表，不允许保留 eth_* 列
var upperPacketTables = []string{
	"packet_ipv4",
	"packet_ipv6",
	"packet_ipv4_tcps",
	"packet_ipv6_tcps",
	"packet_ipv4_udps",
	"packet_ipv6_udps",
}

// tcpPacketTables 是 TCP 列表依赖 bloom 索引过滤的表
var tcpPacketTables = []string{"packet_ipv4_tcps", "packet_ipv6_tcps"}

// udpPacketTables 是 UDP 逐包表，ORDER BY 契约与 TCP 表一致
var udpPacketTables = []string{"packet_ipv4_udps", "packet_ipv6_udps"}

// parseCreateTables 读取内嵌迁移脚本并按表名返回完整建表语句
func parseCreateTables(t *testing.T) map[string]string {
	t.Helper()

	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}

	tables := make(map[string]string)
	for _, match := range createTablePattern.FindAllStringSubmatch(string(script), -1) {
		tables[match[1]] = match[0]
	}
	if len(tables) == 0 {
		t.Fatal("未从 001_init.sql 解析到任何 CREATE TABLE 语句")
	}
	return tables
}

// hasColumn 判断建表语句中是否声明了指定列（忽略大小写与前导空白）
func hasColumn(body, column string) bool {
	pattern := regexp.MustCompile(`(?mi)^\s*` + regexp.QuoteMeta(column) + `\s+\w+`)
	return pattern.MatchString(body)
}

// hasBloomIndex 判断建表语句中是否存在指定列的 bloom_filter 索引
func hasBloomIndex(body, column string) bool {
	pattern := regexp.MustCompile(`(?mi)^\s*INDEX\s+\S+\s+` + regexp.QuoteMeta(column) + `\s+TYPE\s+bloom_filter`)
	return pattern.MatchString(body)
}

// hasAnyIndex 判断建表语句中是否存在引用指定列的索引
func hasAnyIndex(body, column string) bool {
	pattern := regexp.MustCompile(`(?mi)^\s*INDEX\s+\S+\s+` + regexp.QuoteMeta(column) + `\s+TYPE\s+\w+`)
	return pattern.MatchString(body)
}

// orderByColumns 提取建表语句 ORDER BY 括号内的排序列
func orderByColumns(body string) []string {
	const marker = "ORDER BY ("
	idx := strings.Index(body, marker)
	if idx < 0 {
		return nil
	}
	rest := body[idx+len(marker):]
	end := strings.Index(rest, ")")
	if end < 0 {
		return nil
	}

	var columns []string
	for _, line := range strings.Split(rest[:end], "\n") {
		column := strings.TrimSuffix(strings.TrimSpace(line), ",")
		if column != "" {
			columns = append(columns, column)
		}
	}
	return columns
}

// TestNoTLSColumns 守卫断言：001_init.sql 中不存在 tls_ 前缀的列。
// 后端不生成 TLS 版本/套件/证书/SNI 等握手元数据字段，到达后端的未解密 TLS 流按策略丢弃，
// 因此建表脚本不应出现任何 tls_ 列。
func TestNoTLSColumns(t *testing.T) {
	script, err := Migrations.ReadFile("001_init.sql")
	if err != nil {
		t.Fatalf("读取 001_init.sql 失败: %v", err)
	}
	if strings.Contains(strings.ToLower(string(script)), "tls_") {
		t.Error("001_init.sql 不应包含 tls_ 前缀的列")
	}
}

// TestUpperPacketTablesLinkColumns 校验上层 6 张表不含 eth_*，并完整声明 link_type 与 link_1～link_16
func TestUpperPacketTablesLinkColumns(t *testing.T) {
	tables := parseCreateTables(t)

	for _, table := range upperPacketTables {
		body, ok := tables[table]
		if !ok {
			t.Errorf("缺少建表语句: %s", table)
			continue
		}
		if strings.Contains(body, "eth_") {
			t.Errorf("%s 仍包含 eth_* 列或表达式", table)
		}
		if !hasColumn(body, "link_type") {
			t.Errorf("%s 缺少 link_type 列", table)
		}
		for slot := 1; slot <= 16; slot++ {
			column := "link_" + strconv.Itoa(slot)
			if !hasColumn(body, column) {
				t.Errorf("%s 缺少 %s 列", table, column)
			}
		}
	}
}

// TestUpperPacketTablesSlotIndexes 校验 link_1～link_6 建 bloom 索引、link_7～link_16 不建索引
func TestUpperPacketTablesSlotIndexes(t *testing.T) {
	tables := parseCreateTables(t)

	for _, table := range upperPacketTables {
		body, ok := tables[table]
		if !ok {
			t.Errorf("缺少建表语句: %s", table)
			continue
		}
		for slot := 1; slot <= 6; slot++ {
			column := "link_" + strconv.Itoa(slot)
			if !hasBloomIndex(body, column) {
				t.Errorf("%s 的 %s 缺少 bloom_filter 索引", table, column)
			}
		}
		for slot := 7; slot <= 16; slot++ {
			column := "link_" + strconv.Itoa(slot)
			if hasAnyIndex(body, column) {
				t.Errorf("%s 的 %s 不应建索引", table, column)
			}
		}
	}
}

// TestTcpPacketTablesKeepBloomIndexes 校验 TCP 表保留 session_id、IP 源/目的与 TCP 端口的 bloom 索引
func TestTcpPacketTablesKeepBloomIndexes(t *testing.T) {
	tables := parseCreateTables(t)

	expected := map[string][]string{
		"packet_ipv4_tcps": {"session_id", "ipv4_src", "ipv4_dst", "tcp_src_port", "tcp_dst_port"},
		"packet_ipv6_tcps": {"session_id", "ipv6_src", "ipv6_dst", "tcp_src_port", "tcp_dst_port"},
	}
	for _, table := range tcpPacketTables {
		body, ok := tables[table]
		if !ok {
			t.Errorf("缺少建表语句: %s", table)
			continue
		}
		for _, column := range expected[table] {
			if !hasBloomIndex(body, column) {
				t.Errorf("%s 的 %s 缺少既有 bloom_filter 索引", table, column)
			}
		}
	}
}

// TestPacketListTablesOrderBy 校验 TCP/UDP 表 ORDER BY 以 timestamp, tenant 开头并包含 link_type
func TestPacketListTablesOrderBy(t *testing.T) {
	tables := parseCreateTables(t)

	tablesToCheck := append(append([]string{}, tcpPacketTables...), udpPacketTables...)
	for _, table := range tablesToCheck {
		body, ok := tables[table]
		if !ok {
			t.Errorf("缺少建表语句: %s", table)
			continue
		}

		columns := orderByColumns(body)
		if len(columns) < 3 {
			t.Errorf("%s 的 ORDER BY 列不足: %v", table, columns)
			continue
		}
		if columns[0] != "timestamp" || columns[1] != "tenant" {
			t.Errorf("%s 的 ORDER BY 应以 timestamp, tenant 开头，实际为 %v", table, columns)
		}
		containsLinkType := false
		for _, column := range columns {
			if column == "link_type" {
				containsLinkType = true
			}
			if strings.Contains(column, "eth_") || strings.Contains(column, "LEAST") || strings.Contains(column, "GREATEST") {
				t.Errorf("%s 的 ORDER BY 不应包含链路以太网表达式: %s", table, column)
			}
		}
		if !containsLinkType {
			t.Errorf("%s 的 ORDER BY 缺少 link_type: %v", table, columns)
		}
	}
}

// TestEthernetTableLinkColumns 校验 packet_ethernets 保留 eth_* 列且新增 link_type
func TestEthernetTableLinkColumns(t *testing.T) {
	tables := parseCreateTables(t)

	body, ok := tables["packet_ethernets"]
	if !ok {
		t.Fatal("缺少建表语句: packet_ethernets")
	}
	for _, column := range []string{"eth_dst_mac", "eth_src_mac", "eth_type", "eth_length"} {
		if !hasColumn(body, column) {
			t.Errorf("packet_ethernets 缺少 %s 列", column)
		}
	}
	if !hasColumn(body, "link_type") {
		t.Error("packet_ethernets 缺少 link_type 列")
	}
}

// TestHttpApiMetaProtocolColumn 守卫历史批次表 http_api_meta 的协议隔离声明：
// 协议是 API 身份的一部分，缺少 protocol 列会让同一路径模板的 h1/h2 元信息无法区分；
// ORDER BY 以 protocol 开头，使按协议反查与协议内排序都走排序键前缀。
func TestHttpApiMetaProtocolColumn(t *testing.T) {
	tables := parseCreateTables(t)
	body, ok := tables["http_api_meta"]
	if !ok {
		t.Fatal("缺少建表语句: http_api_meta")
	}
	if !hasColumn(body, "protocol") {
		t.Error("http_api_meta 缺少 protocol 列：协议是 API 身份的一部分，不能与路径模板合并")
	}
	columns := orderByColumns(body)
	// ORDER BY 写在一行时 orderByColumns 返回整行文本，按逗号再切一次得到排序列
	fields := make([]string, 0, len(columns))
	for _, column := range strings.Split(strings.Join(columns, ","), ",") {
		if field := strings.TrimSpace(column); field != "" {
			fields = append(fields, field)
		}
	}
	want := []string{"protocol", "api", "method", "status_codes"}
	if strings.Join(fields, ",") != strings.Join(want, ",") {
		t.Errorf("http_api_meta 的 ORDER BY 应为 %v，实际为 %v", want, fields)
	}
}

// TestLinkLayerPacketTables 校验三张链路层单包表存在且包含 link_type
func TestLinkLayerPacketTables(t *testing.T) {
	tables := parseCreateTables(t)

	for _, table := range []string{"packet_linux_slls", "packet_linux_sll2s", "packet_ppps", "packet_dot11s"} {
		body, ok := tables[table]
		if !ok {
			t.Errorf("缺少建表语句: %s", table)
			continue
		}
		if !hasColumn(body, "link_type") {
			t.Errorf("%s 缺少 link_type 列", table)
		}
	}
}

// identityColumns 是 HTTP1 / HTTP2 传输表与标签聚合表上的标识列：由租户身份规则提取，
// 恒非空（缺省 anonymous），不允许以空串表达「未提取到标识」。
var identityColumns = []string{"client_id", "user_id"}

// tagSummingsOrderByColumns 是 tag_summings 排序键的完整契约：标识列落在 item 之后、tags 之前，
// 使同一（维度, item）下不同标识的聚合行各自独立累加，不因排序键缺列而被 SummingMergeTree 合并。
var tagSummingsOrderByColumns = []string{
	"tenant",
	"minute",
	"model",
	"dimension",
	"item",
	"client_id",
	"user_id",
	"tags",
}

// hasNotEmptyConstraint 判断建表语句中是否存在拒绝空串的 CHECK 约束（约束名不限，只看被校验列）。
func hasNotEmptyConstraint(body, column string) bool {
	pattern := regexp.MustCompile(`(?mi)^\s*CONSTRAINT\s+\S+\s+CHECK\s+` + regexp.QuoteMeta(column) + `\s*!=\s*''`)
	return pattern.MatchString(body)
}

// orderByFields 提取 ORDER BY 括号内的排序列，兼容多行与单行两种写法。
func orderByFields(body string) []string {
	columns := orderByColumns(body)
	fields := make([]string, 0, len(columns))
	for _, column := range strings.Split(strings.Join(columns, ","), ",") {
		if field := strings.TrimSpace(column); field != "" {
			fields = append(fields, field)
		}
	}
	return fields
}

// TestTransportTablesIdentityColumns 校验 h1 / h2 传输表都声明 client_id / user_id 并以 CHECK 拒绝空串：
// 未命中身份规则时必须落 anonymous 而不是空值，否则标识维度聚合与事件细分会出现无意义的空 item。
func TestTransportTablesIdentityColumns(t *testing.T) {
	tables := parseCreateTables(t)

	for _, table := range []string{"http_transports", "http2_transports"} {
		body, ok := tables[table]
		if !ok {
			t.Errorf("缺少建表语句: %s", table)
			continue
		}
		for _, column := range identityColumns {
			if !hasColumn(body, column) {
				t.Errorf("%s 缺少 %s 列", table, column)
			}
			if !hasNotEmptyConstraint(body, column) {
				t.Errorf("%s 的 %s 缺少拒绝空串的 CHECK 约束", table, column)
			}
		}
	}
}

// TestTagSummingsIdentityColumnsAndOrderBy 校验 tag_summings 的标识列、非空约束与排序键契约。
func TestTagSummingsIdentityColumnsAndOrderBy(t *testing.T) {
	tables := parseCreateTables(t)

	body, ok := tables["tag_summings"]
	if !ok {
		t.Fatal("缺少建表语句: tag_summings")
	}
	for _, column := range identityColumns {
		if !hasColumn(body, column) {
			t.Errorf("tag_summings 缺少 %s 列", column)
		}
		if !hasNotEmptyConstraint(body, column) {
			t.Errorf("tag_summings 的 %s 缺少拒绝空串的 CHECK 约束", column)
		}
	}

	fields := orderByFields(body)
	if strings.Join(fields, ",") != strings.Join(tagSummingsOrderByColumns, ",") {
		t.Errorf("tag_summings 的 ORDER BY 应为 %v，实际为 %v", tagSummingsOrderByColumns, fields)
	}
}

// TestTagSummingsMVDimensionsPassThroughIdentity 校验两个标签聚合物化视图都展开标识维度并透传标识列：
// dimension='clientId' / 'userId' 的 item 即标识值，标识列同时进入 SELECT 与 GROUP BY，
// 使事件检测可按标识轴细分而不必回查原始流量表。
func TestTagSummingsMVDimensionsPassThroughIdentity(t *testing.T) {
	passThrough := regexp.MustCompile(`(?s)sig\.2 AS item,\s*client_id,\s*user_id,\s*arraySort\(arrayDistinct\(tags\)\) AS tags`)

	for _, view := range []string{"http_transports_2_tag_summings_mv", "http2_transports_2_tag_summings_mv"} {
		body := materializedViewBody(t, view)
		for _, want := range []string{
			"('clientId', client_id)",
			"('userId', user_id)",
			"WHERE length(tags) > 0",
			"GROUP BY tenant, minute, model, dimension, item, client_id, user_id, tags",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s 缺少 %q", view, want)
			}
		}
		if !passThrough.MatchString(body) {
			t.Errorf("%s 未在 tags 之前透传 client_id / user_id", view)
		}
	}
}
