package demo

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// initTestKeyDerivation 初始化全局密钥派生器：密码、通知渠道配置等密文列经 crypto
// 序列化器落库，依赖它派生子密钥；未初始化时写入会报「KeyDerivation not initialized」。
// 多次调用安全（内部 sync.Once）。
func initTestKeyDerivation(t *testing.T) {
	t.Helper()
	book, err := key.LoadPasswordBook("")
	if err != nil {
		t.Fatalf("加载密码本失败：%v", err)
	}
	key.InitGlobalKeyDerivation(key.NewConfigFileSecretKeyProvider("this-is-a-32-byte-secret-key!!"), book)
}

// sampleConditions 构造两条条件，供去重指纹测试使用。
func sampleConditions() []EventConditionPlan {
	return []EventConditionPlan{
		{Name: "扫描器探测频次超限", Window: 5 * time.Minute, Threshold: 10},
		{Name: "敏感路径访问频次超限", Window: 10 * time.Minute, Threshold: 20},
	}
}

// TestDedupKey 验证事件抑制指纹的稳定性与格式：命中顺序无关、64 位小写十六进制、
// 租户或规则不同则指纹不同。
func TestDedupKey(t *testing.T) {
	conditions := sampleConditions()
	hitsA := []EventHitPlan{{ConditionIndex: 0, Count: 12}, {ConditionIndex: 1, Count: 25}}
	hitsB := []EventHitPlan{{ConditionIndex: 1, Count: 25}, {ConditionIndex: 0, Count: 12}}

	first := dedupKey("demo-20261209-1030", 7, hitsA, conditions)
	second := dedupKey("demo-20261209-1030", 7, hitsB, conditions)
	if first != second {
		t.Fatalf("命中顺序不应影响指纹：%q vs %q", first, second)
	}
	if len(first) != 64 {
		t.Fatalf("指纹长度应为 64，实际为 %d：%q", len(first), first)
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Fatalf("指纹应为十六进制：%v", err)
	}
	if strings.ToLower(first) != first {
		t.Fatalf("指纹应为小写十六进制：%q", first)
	}

	if dedupKey("demo-other", 7, hitsA, conditions) == first {
		t.Fatal("不同租户应产生不同指纹")
	}
	if dedupKey("demo-20261209-1030", 8, hitsA, conditions) == first {
		t.Fatal("不同规则应产生不同指纹")
	}
	if dedupKey("demo-20261209-1030", 7, nil, conditions) == first {
		t.Fatal("不同命中明细应产生不同指纹")
	}
}

// TestRollbackSeedWithoutDeps 验证依赖全为 nil 时补偿流程安全退出：不 panic 且无错误。
func TestRollbackSeedWithoutDeps(t *testing.T) {
	if err := rollbackSeed(context.Background(), Deps{}, "demo-20261209-1030"); err != nil {
		t.Fatalf("依赖全为 nil 时不应返回错误：%v", err)
	}
	if err := rollbackSeed(nil, Deps{Now: testNow}, "demo-20261209-1030"); err != nil {
		t.Fatalf("空上下文与 nil 依赖时不应返回错误：%v", err)
	}
}

// TestSeedRejectsInvalidInput 验证入口校验：nil 计划、nil 依赖与非法计划均返回错误。
// 依赖只做 nil 判断，因此用零值句柄即可覆盖，不会真正访问数据库。
func TestSeedRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	placeholder := &database.DB{}

	if _, err := Seed(ctx, Deps{Core: placeholder, Raw: placeholder}, nil); err == nil {
		t.Fatal("nil 计划应返回错误")
	}
	plan := buildTestPlan(t, ScaleSmall, 1)
	if _, err := Seed(ctx, Deps{Raw: placeholder}, plan); err == nil {
		t.Fatal("缺少 core 连接应返回错误")
	}
	if _, err := Seed(ctx, Deps{Core: placeholder}, plan); err == nil {
		t.Fatal("缺少 raw 连接应返回错误")
	}
	if _, err := Seed(ctx, Deps{Core: placeholder, Raw: placeholder}, &Plan{Tenant: "bad-tenant"}); err == nil {
		t.Fatal("非法计划应返回错误")
	}
}

// TestWriteAISkippedWithoutRuntime 验证 AI 运行时缺失时只记录跳过并把 AI 统计归零，
// 重复调用不会重复追加跳过说明。
func TestWriteAISkippedWithoutRuntime(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 9)
	result := &Result{Counts: copyCounts(plan.Counts)}
	seed := &coreSeed{written: map[string]int{}}

	for i := 0; i < 2; i++ {
		if err := writeAI(context.Background(), Deps{}, plan, seed, result, testNow); err != nil {
			t.Fatalf("AI 运行时缺失时不应返回错误：%v", err)
		}
	}
	for _, key := range aiCountKeys {
		if result.Counts[key] != 0 {
			t.Fatalf("AI 跳过时统计 %q 应为 0，实际为 %d", key, result.Counts[key])
		}
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != skipNoAI {
		t.Fatalf("跳过说明应去重且为预期文案：%v", result.Skipped)
	}
}

// TestResultHelpers 验证计数复制/合并与说明去重的语义。
func TestResultHelpers(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 3)
	counts := copyCounts(plan.Counts)
	counts["users"] = 0
	if plan.Counts["users"] == 0 {
		t.Fatal("复制计数不应修改计划自身的统计")
	}

	mergeCounts(counts, map[string]int{"users": 6, "roles": 2})
	if counts["users"] != 6 || counts["roles"] != 2 {
		t.Fatalf("合并后统计不符合预期：users=%d roles=%d", counts["users"], counts["roles"])
	}

	list := appendUnique(nil, "告警")
	list = appendUnique(list, "告警")
	list = appendUnique(list, "另一条告警")
	if len(list) != 2 {
		t.Fatalf("说明应去重，实际为 %v", list)
	}
}

// TestResolveNow 验证基准时间归一：零值回落到当前 UTC，非零值统一转为 UTC。
func TestResolveNow(t *testing.T) {
	beijing := time.FixedZone("CST", 8*3600)
	local := time.Date(2026, 12, 9, 18, 30, 0, 0, beijing)
	got := resolveNow(local)
	if got.Location() != time.UTC || !got.Equal(local) {
		t.Fatalf("应转为同一时刻的 UTC：%v", got)
	}
	if resolveNow(time.Time{}).IsZero() {
		t.Fatal("零值应回落到当前时间")
	}
}

// TestNotificationRecordDuplicates 验证大规模计划确实会出现「未关联事件 + 同一目标」的重复组合：
// 通知记录表以 (event_type, event_id, target_id) 唯一，写入阶段必须跳过重复组合才能落库。
func TestNotificationRecordDuplicates(t *testing.T) {
	plan := buildTestPlan(t, ScaleLarge, 5)
	seen := make(map[string]struct{}, len(plan.NotificationRecords))
	duplicates := 0
	for _, record := range plan.NotificationRecords {
		key := fmt.Sprintf("%d|%s", record.EventRecordIndex, record.TargetName)
		if _, ok := seen[key]; ok {
			duplicates++
			continue
		}
		seen[key] = struct{}{}
	}
	if duplicates == 0 {
		t.Fatal("大规模演示数据应出现通知记录唯一键重复，写入阶段需要跳过")
	}
}

// TestMemoryPressureRetry 验证内存压力识别与有限重试：非内存压力错误只尝试一次即返回，
// 成功时返回尝试次数，退避期间响应取消。
func TestMemoryPressureRetry(t *testing.T) {
	if isMemoryPressure(nil) {
		t.Fatal("nil 错误不应判定为内存压力")
	}
	if !isMemoryPressure(fmt.Errorf("code: 241, (total) Memory Limit Exceeded")) {
		t.Fatal("内存超限错误应被识别（大小写不敏感）")
	}
	if !isMemoryPressure(fmt.Errorf("MEMORY_LIMIT_EXCEEDED")) {
		t.Fatal("错误码文本应被识别")
	}
	if isMemoryPressure(fmt.Errorf("code: 60, UNKNOWN_TABLE")) {
		t.Fatal("非内存压力错误不应被识别")
	}

	attempts, err := retryOnMemoryPressure(context.Background(), func() error { return nil })
	if err != nil || attempts != 1 {
		t.Fatalf("成功操作应尝试 1 次且无错误：attempts=%d err=%v", attempts, err)
	}

	calls := 0
	failure := fmt.Errorf("code: 60, UNKNOWN_TABLE")
	attempts, err = retryOnMemoryPressure(context.Background(), func() error {
		calls++
		return failure
	})
	if err != failure || attempts != 1 || calls != 1 {
		t.Fatalf("非内存压力错误应立即返回：attempts=%d calls=%d err=%v", attempts, calls, err)
	}

	// 内存压力错误在退避期间遇到取消时应立即返回 ctx 错误，而不是等满退避时长。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	attempts, err = retryOnMemoryPressure(ctx, func() error {
		return fmt.Errorf("code: 241, MEMORY_LIMIT_EXCEEDED")
	})
	if err != context.Canceled || attempts != 1 {
		t.Fatalf("取消后应返回 ctx 错误：attempts=%d err=%v", attempts, err)
	}
}

// TestCollectAPITreeTransports 验证只有保留窗口（24 小时）内的演示流量会进入 API 树：
// 树的 ClearTimeout 默认 24 小时，更早的记录即使追加也会在合并阶段被清理，
// 因此 API 聚合只覆盖窗口内的流量，且窗口内记录一条不落。
func TestCollectAPITreeTransports(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 21)
	cutoff := testNow.Add(-apiTreeWindow)
	want := 0
	for _, row := range plan.HTTP {
		if !row.CreatedAt.Before(cutoff) {
			want++
		}
	}
	transports, skipped := collectAPITreeTransports(plan.HTTP, testNow)
	if skipped != 0 {
		t.Fatalf("演示流量不应出现转换失败，实际跳过 %d 条", skipped)
	}
	if len(transports) != want {
		t.Fatalf("窗口内传输数 %d 与期望 %d 不一致", len(transports), want)
	}
	if want == 0 || want == len(plan.HTTP) {
		t.Fatalf("窗口筛选应只保留部分流量：in=%d total=%d", want, len(plan.HTTP))
	}
}

// stubMatcher 按请求路径返回预置的识别结果，供 API 归属回填测试使用。
type stubMatcher struct {
	// results 路径 → 识别结果。
	results map[string]recognizer.Result
}

// Match 实现 apiMatcher，未预置的路径返回未识别结果（带批次号）。
func (s stubMatcher) Match(input recognizer.Input) (recognizer.Result, error) {
	if result, ok := s.results[input.Path]; ok {
		return result, nil
	}
	return recognizer.Result{Batch: 42}, nil
}

// TestFillAPIAttribution 验证识别结果只回填到已识别的流量，未识别的保持空值。
func TestFillAPIAttribution(t *testing.T) {
	apiID := serializer.NewHexUUIDv4()
	rows := []*network.HttpTransport{
		{RowMeta: network.RowMeta{ID: serializer.NewHexUUIDv4()}, HttpURI: network.HttpURI{Path: "/matched"}},
		{RowMeta: network.RowMeta{ID: serializer.NewHexUUIDv4()}, HttpURI: network.HttpURI{Path: "/unknown"}},
		nil,
	}
	matched, err := fillAPIAttribution(rows, stubMatcher{results: map[string]recognizer.Result{
		"/matched": {ApiID: apiID, Api: "/api.example.com/matched", Confidence: 0.93, Batch: 7},
	}})
	if err != nil {
		t.Fatalf("回填 API 归属失败：%v", err)
	}
	if matched != 1 {
		t.Fatalf("应匹配 1 条，实际 %d 条", matched)
	}
	if rows[0].Api != "/api.example.com/matched" || rows[0].ApiID != apiID ||
		rows[0].ApiConfidence != 0.93 || rows[0].ApiBatch != 7 {
		t.Fatalf("已识别流量的 API 归属字段不正确：%+v", rows[0])
	}
	if rows[1].Api != "" || !rows[1].ApiID.IsNil() || rows[1].ApiConfidence != 0 {
		t.Fatalf("未识别流量不应写入 API 归属：%+v", rows[1])
	}
}

// TestAnnotateTagProvenance 验证演示流量按标签规则的产出声明回填「标签 → 规则」归属：
// 有规则产出的标签带归属，没有规则产出的标签与空行不写入归属。
func TestAnnotateTagProvenance(t *testing.T) {
	rows := []*network.HttpTransport{
		{TagsMeta: network.TagsMeta{Tags: []string{"扫描器探测", "弱加密传输"}}},
		{TagsMeta: network.TagsMeta{Tags: []string{"没有规则产出"}}},
		nil,
	}
	plan := &Plan{HTTP: rows}
	seed := &coreSeed{
		tagRuleIDs: map[string]uint{"扫描器规则": 12, "弱加密规则": 3},
		tagRuleTags: map[string][]string{
			"扫描器规则": {"扫描器探测"},
			"弱加密规则": {"弱加密传输"},
		},
	}
	if err := annotateTagProvenance(plan, seed); err != nil {
		t.Fatalf("回填标签归属失败：%v", err)
	}

	owned, err := network.UnmarshalTagRules(rows[0].TagRules)
	if err != nil {
		t.Fatalf("解析标签归属失败：%v", err)
	}
	if len(owned) != 2 {
		t.Fatalf("应回填 2 个标签的归属，实际 %v", owned)
	}
	if ids := owned["扫描器探测"]; len(ids) != 1 || ids[0] != 12 {
		t.Fatalf("扫描器探测的规则归属应为 [12]，实际 %v", ids)
	}
	if ids := owned["弱加密传输"]; len(ids) != 1 || ids[0] != 3 {
		t.Fatalf("弱加密传输的规则归属应为 [3]，实际 %v", ids)
	}
	if len(rows[1].TagRules) != 0 {
		t.Fatalf("没有规则产出的标签不应写入归属：%s", string(rows[1].TagRules))
	}
}

// TestAnnotateAPISkips 验证缺少识别器或本批次未重建 API 树时跳过回填并给出说明。
func TestAnnotateAPISkips(t *testing.T) {
	plan := buildTestPlan(t, ScaleSmall, 3)

	result := &Result{}
	if err := annotateAPI(context.Background(), Deps{}, plan, result, true); err != nil {
		t.Fatalf("未提供识别器时不应返回错误：%v", err)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != skipNoAPIRecognizer {
		t.Fatalf("应记录缺少识别器的说明，实际为 %v", result.Skipped)
	}

	result = &Result{}
	// 仅需非 nil 识别器即可覆盖「未重建 API 树」分支，零值实例不会被调用到 Match。
	if err := annotateAPI(context.Background(), Deps{Recognizer: &recognizer.Recognizer{}}, plan, result, false); err != nil {
		t.Fatalf("未重建 API 树时不应返回错误：%v", err)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != skipAPIAnnotationNoLearning {
		t.Fatalf("应记录未重建 API 树的说明，实际为 %v", result.Skipped)
	}
}

// TestSeedIntegration 在启用集成测试时验证一次真实注入与回滚；
// 未设置 ZKI_TEST_INTEGRATION=1 时跳过，保证默认 go test 不依赖外部服务。
func TestSeedIntegration(t *testing.T) {
	if !testdb.IntegrationEnabled() {
		t.Skip("集成测试跳过：需设置 ZKI_TEST_INTEGRATION=1 并配置 core / raw 测试库")
	}
	initTestKeyDerivation(t)
	coreDB := testdb.Core(t)
	rawDB := testdb.Raw(t)

	plan, err := BuildPlan(Options{Tenant: "demo-integration", Scale: ScaleLarge, Seed: 11, Now: time.Now().UTC()})
	if err != nil {
		t.Fatalf("规划演示数据失败：%v", err)
	}
	deps := Deps{Core: coreDB, Raw: rawDB}
	result, err := Seed(context.Background(), deps, plan)
	if err != nil {
		t.Fatalf("注入演示数据失败：%v", err)
	}
	// 兜底：断言提前失败时仍尝试清理。
	defer func() { _ = rollbackSeed(context.Background(), deps, plan.Tenant) }()

	var tenant core.Tenant
	if err := coreDB.First(&tenant, "name = ?", plan.Tenant).Error; err != nil {
		t.Fatalf("未查询到演示租户：%v", err)
	}
	if tenant.Status != models.TenantStatusActive {
		t.Fatalf("演示租户状态应为 active，实际为 %q", tenant.Status)
	}
	var users int64
	if err := coreDB.Model(&core.User{}).Where("owner_tenant = ?", plan.Tenant).Count(&users).Error; err != nil {
		t.Fatalf("统计演示用户失败：%v", err)
	}
	if users != int64(len(plan.Users)) {
		t.Fatalf("演示用户数量不符：%d vs %d", users, len(plan.Users))
	}
	if result.Counts["users"] != len(plan.Users) || result.Counts["eventRecords"] != len(plan.EventRecords) {
		t.Fatalf("写入统计与计划不符：%v", result.Counts)
	}
	if result.Counts["eventHits"] != plan.Counts["eventHits"] {
		t.Fatalf("事件命中条数不符：%v", result.Counts)
	}
	if result.Counts["notificationRecords"] > plan.Counts["notificationRecords"] {
		t.Fatalf("通知记录条数不应超过计划：%v", result.Counts)
	}

	if _, err := Seed(context.Background(), deps, plan); err == nil {
		t.Fatal("租户已存在时应拒绝重复注入")
	}
	if err := rollbackSeed(context.Background(), deps, plan.Tenant); err != nil {
		t.Fatalf("回滚演示数据失败：%v", err)
	}
	var tenants int64
	if err := coreDB.Model(&core.Tenant{}).Where("name = ?", plan.Tenant).Count(&tenants).Error; err != nil {
		t.Fatalf("统计租户失败：%v", err)
	}
	if tenants != 0 {
		t.Fatalf("回滚后演示租户应被删除，实际仍存在 %d 行", tenants)
	}
}
