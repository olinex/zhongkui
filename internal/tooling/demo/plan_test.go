package demo

import (
	"encoding/json"
	"net"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
)

// testNow 固定的规划基准时间，保证测试与真实时钟无关。
var testNow = time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)

// buildTestPlan 构造指定规模与种子的演示数据计划。
func buildTestPlan(t *testing.T, scale Scale, seed int64) *Plan {
	t.Helper()
	plan, err := BuildPlan(Options{Scale: scale, Seed: seed, Now: testNow})
	if err != nil {
		t.Fatalf("BuildPlan(%s) 失败: %v", scale, err)
	}
	return plan
}

// TestBuildPlanDeterministic 验证同一 seed 下数量与关键语义内容稳定一致。
func TestBuildPlanDeterministic(t *testing.T) {
	first := buildTestPlan(t, ScaleMedium, 42)
	second := buildTestPlan(t, ScaleMedium, 42)

	if !reflect.DeepEqual(first.Counts, second.Counts) {
		t.Fatalf("同一 seed 的统计不一致:\n%v\n%v", first.Counts, second.Counts)
	}
	for i := range first.Users {
		if first.Users[i].Email != second.Users[i].Email {
			t.Fatalf("第 %d 个用户邮箱不一致: %q vs %q", i, first.Users[i].Email, second.Users[i].Email)
		}
	}
	if len(first.TagRules) != len(second.TagRules) {
		t.Fatalf("标签规则数量不一致: %d vs %d", len(first.TagRules), len(second.TagRules))
	}
	for i := range first.TagRules {
		if first.TagRules[i].Name != second.TagRules[i].Name {
			t.Fatalf("第 %d 条标签规则名不一致: %q vs %q", i, first.TagRules[i].Name, second.TagRules[i].Name)
		}
	}
	if len(first.HTTP) != len(second.HTTP) {
		t.Fatalf("HTTP 条数不一致: %d vs %d", len(first.HTTP), len(second.HTTP))
	}
	if len(first.EventRecords) != len(second.EventRecords) {
		t.Fatalf("事件记录条数不一致: %d vs %d", len(first.EventRecords), len(second.EventRecords))
	}
}

// TestScaleCounts 验证三种规模下的实体数量映射。
func TestScaleCounts(t *testing.T) {
	type expectations struct {
		users         int
		http          int
		http2         int
		tcp           int
		tcp6          int
		eventRecords  int
		notifications int
		tagRules      int
		tagSamples    int
		eventRules    int
		datasources   int
		capturers     int
		aiDocs        int
		aiSessions    int
		skills        int
		periodicPlans int
	}
	cases := map[Scale]expectations{
		ScaleSmall:  {6, 200, 60, 60, 10, 30, 30, 4, 5, 3, 4, 2, 5, 3, 2, 2},
		ScaleMedium: {8, 600, 200, 200, 30, 60, 50, 5, 8, 4, 5, 3, 8, 4, 3, 2},
		ScaleLarge:  {12, 1200, 400, 400, 60, 120, 80, 6, 10, 5, 6, 4, 12, 6, 4, 3},
	}
	for scale, want := range cases {
		plan := buildTestPlan(t, scale, 7)
		checks := map[string]int{
			"users":               want.users,
			"httpTransports":      want.http,
			"http2Transports":     want.http2,
			"tcpTransports":       want.tcp,
			"tcp6Transports":      want.tcp6,
			"eventRecords":        want.eventRecords,
			"notificationRecords": want.notifications,
			"tagRules":            want.tagRules,
			"tagSamples":          want.tagSamples,
			"eventRules":          want.eventRules,
			"datasources":         want.datasources,
			"capturers":           want.capturers,
			"aiDocs":              want.aiDocs,
			"aiSessions":          want.aiSessions,
			"skills":              want.skills,
			"periodicPlans":       want.periodicPlans,
		}
		for key, expected := range checks {
			if plan.Counts[key] != expected {
				t.Errorf("规模 %s 的 %s 数量为 %d，期望 %d", scale, key, plan.Counts[key], expected)
			}
		}
		// 每条事务展开为握手 + 数据分包 + FIN 的完整会话，记录数约 23~31 条
		if plan.Counts["networkStacks"] != len(plan.Stacks) {
			t.Errorf("规模 %s 的网络协议栈统计 %d 与实际 %d 不一致", scale, plan.Counts["networkStacks"], len(plan.Stacks))
		}
		if len(plan.Stacks) < want.http*20 || len(plan.Stacks) > want.http*40 {
			t.Errorf("规模 %s 的网络协议栈记录数为 %d，与 %d 条传输的会话规模不匹配", scale, len(plan.Stacks), want.http)
		}
	}
}

// TestHTTP2TransportsRealistic 验证明文 HTTP/2 样例的字段自洽：h2c 使用 http 与 80/8080、
// authority 与 URL 一致、流标识为奇数、时序可推导、头字段是有序键值对、样例落在演示时间跨度内。
func TestHTTP2TransportsRealistic(t *testing.T) {
	plan := buildTestPlan(t, ScaleMedium, 17)
	if len(plan.HTTP2) != plan.Counts["http2Transports"] {
		t.Fatalf("HTTP/2 条数 %d 与统计 %d 不一致", len(plan.HTTP2), plan.Counts["http2Transports"])
	}
	// demoTimestamps 以整点为基准向后铺 72 小时，最早一刻落在截断后的整点，故按整点比较。
	from := testNow.Add(-httpHorizon).Truncate(time.Hour)
	for i, row := range plan.HTTP2 {
		if row.Scheme != "http" {
			t.Fatalf("第 %d 条 HTTP/2 流的 scheme 为 %q，h2c 应为 http", i, row.Scheme)
		}
		if row.ServerPort != 80 && row.ServerPort != 8080 {
			t.Fatalf("第 %d 条 HTTP/2 流的服务端端口为 %d，应为 80 或 8080", i, row.ServerPort)
		}
		if row.StreamID == 0 || row.StreamID%2 != 1 {
			t.Fatalf("第 %d 条 HTTP/2 流的 streamID 为 %d，应为正奇数", i, row.StreamID)
		}
		parsed, err := url.Parse(row.URL)
		if err != nil {
			t.Fatalf("第 %d 条 HTTP/2 流的 URL 非法：%v", i, err)
		}
		if parsed.Scheme != row.Scheme || parsed.Host != row.Authority || parsed.Path != row.Path {
			t.Fatalf("第 %d 条 HTTP/2 流的 URL 与 scheme/authority/path 不一致：%q", i, row.URL)
		}
		if row.Timestamp.Before(from) || row.Timestamp.After(testNow) {
			t.Fatalf("第 %d 条 HTTP/2 流的采集时间 %s 超出演示时间跨度", i, row.Timestamp)
		}
		if !row.TimingValid || row.DurationMs < row.TTFBMs {
			t.Fatalf("第 %d 条 HTTP/2 流的时序不自洽：%+v", i, row.Http2Timing)
		}
		if row.ReqBodyLength > 0 && !row.ReqBodySkipped {
			t.Fatalf("第 %d 条 HTTP/2 流请求正文未上传时应标记 skipped", i)
		}
		var headers map[string][]string
		if err := json.Unmarshal(row.ReqHeaders.Value(), &headers); err != nil || len(headers) == 0 {
			t.Fatalf("第 %d 条 HTTP/2 流请求头不是名称到取值数组的映射：err=%v headers=%d", i, err, len(headers))
		}
		if len(row.Tags) == 0 {
			t.Fatalf("第 %d 条 HTTP/2 流缺少标签", i)
		}
		if !row.ApiID.IsNil() || row.Api != "" {
			t.Fatalf("第 %d 条 HTTP/2 流不应预置 API 归属", i)
		}
	}
}

// TestTCPTransportsWithinTTLWindow 验证 TCP 样例落在明细表 24 小时 TTL 窗口内，且入库时间与采集时间自洽。
func TestTCPTransportsWithinTTLWindow(t *testing.T) {
	windowFrom := testNow.Add(-24 * time.Hour)
	deadline := testNow.Add(time.Minute)
	for _, scale := range []Scale{ScaleSmall, ScaleMedium, ScaleLarge} {
		plan := buildTestPlan(t, scale, 13)
		if len(plan.TCP) != plan.Counts["tcpTransports"] {
			t.Fatalf("规模 %s 的 TCP 条数 %d 与统计 %d 不一致", scale, len(plan.TCP), plan.Counts["tcpTransports"])
		}
		for i, row := range plan.TCP {
			if !row.Timestamp.After(windowFrom) {
				t.Fatalf("规模 %s 第 %d 条 TCP 报文的采集时间 %s 超出 24 小时 TTL 窗口", scale, i, row.Timestamp)
			}
			if row.CreatedAt.Before(row.Timestamp) {
				t.Fatalf("规模 %s 第 %d 条 TCP 报文的入库时间早于采集时间", scale, i)
			}
			if !row.CreatedAt.After(windowFrom) || row.CreatedAt.After(deadline) {
				t.Fatalf("规模 %s 第 %d 条 TCP 报文的入库时间 %s 不在 TTL 窗口内", scale, i, row.CreatedAt)
			}
		}
		if len(plan.TCP6) != plan.Counts["tcp6Transports"] {
			t.Fatalf("规模 %s 的 IPv6 TCP 条数 %d 与统计 %d 不一致", scale, len(plan.TCP6), plan.Counts["tcp6Transports"])
		}
		if len(plan.TCP6) == 0 {
			t.Fatalf("规模 %s 未生成 IPv6 TCP 样例", scale)
		}
		for i, row := range plan.TCP6 {
			if net.IP(row.IPv6Src).To16() == nil || net.IP(row.IPv6Dst).To16() == nil {
				t.Fatalf("规模 %s 第 %d 条 IPv6 TCP 报文缺少 IPv6 地址", scale, i)
			}
			if !row.Timestamp.After(windowFrom) {
				t.Fatalf("规模 %s 第 %d 条 IPv6 TCP 报文的采集时间 %s 超出 24 小时 TTL 窗口", scale, i, row.Timestamp)
			}
			if row.CreatedAt.Before(row.Timestamp) || !row.CreatedAt.After(windowFrom) || row.CreatedAt.After(deadline) {
				t.Fatalf("规模 %s 第 %d 条 IPv6 TCP 报文的入库时间 %s 不在 TTL 窗口内", scale, i, row.CreatedAt)
			}
		}
	}
}

// TestEveryHTTPTransportHasNetworkStack 验证每条 HTTP 传输都有完整的 TCP 会话协议栈：
// 双向报文、每包 3~4 层、请求/响应载荷总量与 AppTailer 一致、头部字段名符合页面契约。
func TestEveryHTTPTransportHasNetworkStack(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 21)
	byTrace := make(map[string][]*network.NetworkStack, len(plan.HTTP))
	for _, stack := range plan.Stacks {
		key := stack.TraceID.String()
		byTrace[key] = append(byTrace[key], stack)
	}
	wantLevels := []models.LayerLevel{
		models.LayerLevelLink,
		models.LayerLevelNetwork,
		models.LayerLevelTransport,
	}
	type packetKey struct {
		cli2Srv bool
		seq     uint32
	}
	for i, row := range plan.HTTP {
		rows := byTrace[row.TraceID.String()]
		if len(rows) < 20 {
			t.Fatalf("第 %d 条 HTTP 传输（trace %s）仅 %d 条协议栈记录，未构成完整会话", i, row.TraceID, len(rows))
		}
		groups := make(map[packetKey][]*network.NetworkStack, 8)
		order := make([]packetKey, 0, 8)
		for _, stack := range rows {
			key := packetKey{cli2Srv: stack.Cli2Srv, seq: stack.Seq}
			if _, ok := groups[key]; !ok {
				order = append(order, key)
			}
			groups[key] = append(groups[key], stack)
			if stack.Tenant != row.Tenant || stack.SessionID != row.SessionID || stack.Capture != row.Capture {
				t.Fatalf("第 %d 条 HTTP 传输的协议栈归属信息与传输记录不一致", i)
			}
		}
		reqPayload, rspPayload := uint64(0), uint64(0)
		clientSeq, serverSeq := uint32(0), uint32(0)
		sawSYN, sawFIN, sawRequest, sawResponse := false, false, false, false
		for _, key := range order {
			layers := groups[key]
			if len(layers) != 3 {
				t.Fatalf("第 %d 条 HTTP 传输的包（方向 %t，序号 %d）有 %d 层，期望 3 层", i, key.cli2Srv, key.seq, len(layers))
			}
			for layerIndex, stack := range layers {
				if stack.Level != wantLevels[layerIndex] {
					t.Fatalf("第 %d 条 HTTP 传输的包（序号 %d）第 %d 层层级不正确", i, key.seq, layerIndex)
				}
				if !json.Valid([]byte(stack.Headers)) {
					t.Fatalf("第 %d 条 HTTP 传输的包（序号 %d）第 %d 层头部不是合法 JSON", i, key.seq, layerIndex)
				}
			}
			// 序号在各自方向内从 0 连续递增
			if key.cli2Srv {
				if key.seq != clientSeq {
					t.Fatalf("第 %d 条 HTTP 传输的客户端方向包序号 %d 不连续，期望 %d", i, key.seq, clientSeq)
				}
				clientSeq++
			} else {
				if key.seq != serverSeq {
					t.Fatalf("第 %d 条 HTTP 传输的服务端方向包序号 %d 不连续，期望 %d", i, key.seq, serverSeq)
				}
				serverSeq++
			}
			tcpHeaders := decodeStackHeaders(t, layers[2].Headers)
			if tcpHeaders["bitSyn"] == true {
				sawSYN = true
			}
			if tcpHeaders["bitFin"] == true {
				sawFIN = true
			}
			// 头部字段名须与页面可读化契约一致
			linkHeaders := decodeStackHeaders(t, layers[0].Headers)
			if linkHeaders["ethSrcMac"] == nil || linkHeaders["ethDstMac"] == nil || linkHeaders["ethType"] == nil {
				t.Fatalf("第 %d 条 HTTP 传输的链路层头部缺少 ethSrcMac/ethDstMac/ethType", i)
			}
			netHeaders := decodeStackHeaders(t, layers[1].Headers)
			if netHeaders["ipv4Src"] == nil && netHeaders["ipv6Src"] == nil {
				t.Fatalf("第 %d 条 HTTP 传输的网络层头部缺少源地址字段", i)
			}
			if tcpHeaders["dataOffset"] == nil || tcpHeaders["window"] == nil {
				t.Fatalf("第 %d 条 HTTP 传输的传输层头部缺少 dataOffset/window", i)
			}
			size := layers[0].PayloadEndOffset - layers[0].PayloadStartOffset
			if key.cli2Srv {
				reqPayload += size
				if size > 0 {
					sawRequest = true
				}
			} else {
				rspPayload += size
				if size > 0 {
					sawResponse = true
				}
			}
		}
		if !sawSYN || !sawFIN || !sawRequest || !sawResponse {
			t.Fatalf("第 %d 条 HTTP 传输缺少握手/数据/结束报文（SYN=%t FIN=%t 请求=%t 响应=%t）", i, sawSYN, sawFIN, sawRequest, sawResponse)
		}
		if reqPayload != row.ClientEndPayloadOffset-row.ClientStartPayloadOffset {
			t.Fatalf("第 %d 条 HTTP 传输的请求载荷总量 %d 与 AppTailer %d 不一致",
				i, reqPayload, row.ClientEndPayloadOffset-row.ClientStartPayloadOffset)
		}
		if rspPayload != row.ServerEndPayloadOffset-row.ServerStartPayloadOffset {
			t.Fatalf("第 %d 条 HTTP 传输的响应载荷总量 %d 与 AppTailer %d 不一致",
				i, rspPayload, row.ServerEndPayloadOffset-row.ServerStartPayloadOffset)
		}
	}
}

// decodeStackHeaders 解析协议栈头部 JSON，失败即终止用例。
func decodeStackHeaders(t *testing.T, raw string) map[string]any {
	t.Helper()
	out := make(map[string]any)
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("解析协议栈头部失败：%v", err)
	}
	return out
}

// TestRecentHTTPBatchCoversAllEndpoints 验证最近一批 HTTP 样例落在 API 树的学习窗口内，
// 且逐个覆盖全部端点（每个 host + path + method 组合一条），否则演示租户的 API 树为空、
// API 维度标签统计也就没有数据。
func TestRecentHTTPBatchCoversAllEndpoints(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 17)
	hourStart := testNow.Truncate(time.Hour)
	windowFrom := hourStart.Add(-time.Hour)
	n := len(demoEndpoints)
	if n > len(plan.HTTP) {
		n = len(plan.HTTP)
	}
	covered := make(map[string]struct{}, n)
	for i := 0; i < n; i++ {
		row := plan.HTTP[i]
		if !row.CreatedAt.After(windowFrom) || !row.CreatedAt.Before(hourStart) {
			t.Fatalf("第 %d 条 HTTP 传输的入库时间 %s 不在学习窗口 [%s, %s) 内", i, row.CreatedAt, windowFrom, hourStart)
		}
		covered[row.Scheme+"://"+row.Host+row.Path+" "+string(row.Method)] = struct{}{}
	}
	want := make(map[string]struct{}, len(demoEndpoints))
	for _, endpoint := range demoEndpoints {
		scheme := endpoint.Scheme
		if scheme == "" {
			scheme = "https"
		}
		want[scheme+"://"+endpoint.Host+endpoint.Path+" "+endpoint.Method] = struct{}{}
	}
	for key := range want {
		if _, ok := covered[key]; !ok {
			t.Fatalf("最近一批样例未覆盖端点 %s", key)
		}
	}
	if len(covered) != len(want) {
		t.Fatalf("最近一批样例覆盖 %d 个端点，期望 %d 个", len(covered), len(want))
	}
}

// TestValidateAcceptsValidPlan 验证合法计划可通过校验。
func TestValidateAcceptsValidPlan(t *testing.T) {
	for _, scale := range []Scale{ScaleSmall, ScaleMedium, ScaleLarge} {
		plan := buildTestPlan(t, scale, 11)
		if err := plan.Validate(); err != nil {
			t.Fatalf("规模 %s 的合法计划未通过校验: %v", scale, err)
		}
	}
}

// TestValidateRejectsInvalidPlans 验证非法计划被拒绝。
func TestValidateRejectsInvalidPlans(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(plan *Plan)
	}{
		{name: "非 demo 租户", mutate: func(plan *Plan) { plan.Tenant = "prod-tenant" }},
		{name: "非法邮箱", mutate: func(plan *Plan) { plan.Users[0].Email = "not-an-email" }},
		{name: "非法 HTTP URL", mutate: func(plan *Plan) { plan.HTTP[0].URL = "https://evil.example.org/other" }},
		{name: "非法 HTTP 耗时", mutate: func(plan *Plan) { plan.HTTP[0].DurationMs = plan.HTTP[0].TTFBMs - 10 }},
		{name: "非法 Rego", mutate: func(plan *Plan) {
			plan.TagRules[0].Rego = "package demo\n\ntags contains \"x\" if {\n\ttrue\n}\n"
		}},
		{name: "非法事件状态", mutate: func(plan *Plan) { plan.EventRecords[0].Status = "running" }},
		{name: "HTTP 正文非空", mutate: func(plan *Plan) { plan.HTTP[0].RspBodyLength = 12 }},
		{name: "HTTP 标签未排序", mutate: func(plan *Plan) {
			plan.HTTP[0].Tags = []string{"扫描器探测", "弱加密传输"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := buildTestPlan(t, ScaleSmall, 3)
			tc.mutate(plan)
			if err := plan.Validate(); err == nil {
				t.Fatalf("%s 应当校验失败", tc.name)
			} else if !strings.Contains(err.Error(), "") {
				t.Fatalf("校验错误缺少信息: %v", err)
			}
		})
	}
}

// TestHTTPTransportsSelfConsistent 逐条校验 HTTP 传输样例的字段自洽性。
func TestHTTPTransportsSelfConsistent(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 5)
	for i, row := range plan.HTTP {
		parsed, err := url.Parse(row.URL)
		if err != nil {
			t.Fatalf("第 %d 条 URL 解析失败: %v", i, err)
		}
		if parsed.Scheme != row.Scheme || parsed.Hostname() != row.Host || parsed.Path != row.Path {
			t.Fatalf("第 %d 条 URL 与 Host/Path/Scheme 不自洽: %q", i, row.URL)
		}
		if parsed.Scheme == "https" && parsed.Port() != "" && parsed.Port() != "443" {
			t.Fatalf("第 %d 条 HTTPS 端口非法: %q", i, parsed.Port())
		}
		if row.CreatedAt.Before(row.Timestamp) {
			t.Fatalf("第 %d 条入库时间早于采集时间", i)
		}
		if row.DurationMs < row.TTFBMs {
			t.Fatalf("第 %d 条总耗时小于首字节延迟", i)
		}
		if !row.TimingValid {
			t.Fatalf("第 %d 条时序标记应为 true", i)
		}
		if row.ReqBodyLength != 0 || row.RspBodyLength != 0 {
			t.Fatalf("第 %d 条正文长度应为 0", i)
		}
		if row.ReqBody.Key() != "" || row.RspBody.Key() != "" {
			t.Fatalf("第 %d 条正文对象键应为空", i)
		}
		if row.ReqBodyHash.Digest() != "" || row.RspBodyHash.Digest() != "" {
			t.Fatalf("第 %d 条正文摘要应为空", i)
		}
		if !row.ApiID.IsNil() || row.Api != "" || row.ApiConfidence != 0 || row.ApiBatch != 0 {
			t.Fatalf("第 %d 条 API 识别字段应留空", i)
		}
		if len(row.Tags) == 0 || len(row.Tags) > 4 {
			t.Fatalf("第 %d 条标签数量应在 1~4 之间: %v", i, row.Tags)
		}
		if strings.Join(row.Tags, ",") != strings.Join(sortedUnique(row.Tags), ",") {
			t.Fatalf("第 %d 条标签未去重排序: %v", i, row.Tags)
		}
	}
}

// sortedUnique 返回排序去重后的字符串切片，用于标签断言。
func sortedUnique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1] > out[j]; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// TestTagRulesValid 验证标签规则数量与每条 Rego 均可通过契约校验。
func TestTagRulesValid(t *testing.T) {
	plan := buildTestPlan(t, ScaleLarge, 9)
	if len(plan.TagRules) != 6 {
		t.Fatalf("大规模标签规则数量应为 6，实际 %d", len(plan.TagRules))
	}
	for i, rule := range plan.TagRules {
		if err := tagengine.ValidateRego(rule.Rego); err != nil {
			t.Fatalf("第 %d 条标签规则 %q 未通过校验: %v", i, rule.Name, err)
		}
	}
	for i, sample := range plan.TagSamples {
		if !json.Valid([]byte(sample.InputJSON)) {
			t.Fatalf("第 %d 个标签样例不是合法 JSON", i)
		}
	}
}

// TestTenantNameHelpers 验证租户名生成、校验与规模解析。
func TestTenantNameHelpers(t *testing.T) {
	generated := GenerateTenantName(time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC))
	if generated != "demo-20261209-1030" {
		t.Fatalf("生成的租户名为 %q", generated)
	}
	if len(generated) > 32 || !TenantNameValid(generated) {
		t.Fatalf("生成的租户名不合法: %q", generated)
	}
	valid := []string{"demo-a", "demo-20261209-1030", "demo-tenant-01"}
	for _, name := range valid {
		if !TenantNameValid(name) {
			t.Errorf("%q 应当合法", name)
		}
	}
	invalid := []string{"", "demo-", "prod-20261209", "Demo-20261209", "demo_20261209", "demo-Upper", strings.Repeat("a", 33)}
	for _, name := range invalid {
		if TenantNameValid(name) {
			t.Errorf("%q 应当非法", name)
		}
	}

	if scale, err := ParseScale(""); err != nil || scale != ScaleMedium {
		t.Fatalf("空串应解析为 medium，实际 %q (%v)", scale, err)
	}
	for raw, want := range map[string]Scale{"small": ScaleSmall, "MEDIUM": ScaleMedium, " large ": ScaleLarge} {
		if scale, err := ParseScale(raw); err != nil || scale != want {
			t.Fatalf("%q 应解析为 %q，实际 %q (%v)", raw, want, scale, err)
		}
	}
	if _, err := ParseScale("huge"); err == nil {
		t.Fatal("非法规模应当返回错误")
	}
}

// TestBuildPlanRejectsInvalidOptions 验证非法选项直接返回错误。
func TestBuildPlanRejectsInvalidOptions(t *testing.T) {
	if _, err := BuildPlan(Options{Tenant: "prod-tenant", Now: testNow}); err == nil {
		t.Fatal("非 demo- 前缀的租户应被拒绝")
	}
	if _, err := BuildPlan(Options{Scale: Scale("huge"), Now: testNow}); err == nil {
		t.Fatal("非法规模应被拒绝")
	}
}
