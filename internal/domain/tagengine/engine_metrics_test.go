package tagengine_test

import (
	"context"
	"strconv"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// metricsReader 收集本测试进程的识别指标。
// 识别埋点走 metrics 包级函数，其默认记录器只在首次使用时绑定全局
// MeterProvider，故在 init 中先行装配内存 reader，保证用例能断言到真实数据点。
var metricsReader = sdkmetric.NewManualReader()

// init 把内存 reader 装配为全局 MeterProvider，必须早于任何识别调用。
func init() {
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricsReader)))
}

// metricsModel 识别埋点用例专用的目标模型，租户由 Tenant 字段承载（类型键与其它用例隔离）。
type metricsModel struct {
	Tenant string `json:"tenant"`
	Method string `json:"method"`
}

// newUnreachableCoreDB 构造指向不可达地址的 core 库连接：关闭自动 Ping 后建连成功，
// 首次查询立即失败，用于验证识别埋点的错误分支而不依赖外部 PostgreSQL。
func newUnreachableCoreDB(t *testing.T) *database.DB {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("创建日志记录器失败: %v", err)
	}
	db, err := database.NewDatabase(&database.Config{
		Driver: "postgres",
		DSN:    "host=127.0.0.1 port=1 user=postgres password=postgres dbname=postgres sslmode=disable connect_timeout=1 TimeZone=Asia/Shanghai",
		Meta:   database.MetaConfig{DisableAutomaticPing: true},
	}, logger)
	if err != nil {
		t.Fatalf("构造不可达数据库连接失败: %v", err)
	}
	return db
}

// metricsCollect 触发一次指标采集，失败时终止用例。
func metricsCollect(t *testing.T) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := metricsReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("采集指标失败: %v", err)
	}
	return rm
}

// metricsSumFor 返回指定求和类指标中属性匹配给定键值的数据点取值之和。
func metricsSumFor(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[attribute.Key]string) int64 {
	t.Helper()
	var total int64
	found := false
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name != name {
				continue
			}
			sum, ok := metrics.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("指标 %s 应为 int64 求和类型，实际为 %T", name, metrics.Data)
			}
			found = true
			for _, dp := range sum.DataPoints {
				if metricsAttrsMatch(dp.Attributes, want) {
					total += dp.Value
				}
			}
		}
	}
	if !found {
		t.Fatalf("未采集到指标 %s", name)
	}
	return total
}

// metricsAttrsMatch 判断数据点属性是否包含全部期望键值。
func metricsAttrsMatch(attrs attribute.Set, want map[attribute.Key]string) bool {
	for key, value := range want {
		actual, ok := attrs.Value(key)
		if !ok || actual.AsString() != value {
			return false
		}
	}
	return true
}

// metricsHistogramCount 返回指定直方图指标中属性匹配给定键值的样本计数之和。
// 指标或匹配数据点不存在时返回 0，供用例以增量方式断言。
func metricsHistogramCount(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[attribute.Key]string) uint64 {
	t.Helper()
	var total uint64
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name != name {
				continue
			}
			switch histogram := metrics.Data.(type) {
			case metricdata.Histogram[float64]:
				for _, dp := range histogram.DataPoints {
					if metricsAttrsMatch(dp.Attributes, want) {
						total += dp.Count
					}
				}
			case metricdata.Histogram[int64]:
				for _, dp := range histogram.DataPoints {
					if metricsAttrsMatch(dp.Attributes, want) {
						total += dp.Count
					}
				}
			default:
				t.Fatalf("指标 %s 应为直方图类型，实际为 %T", name, metrics.Data)
			}
		}
	}
	return total
}

// TestEngineRecognizeMetrics 校验标签识别在规则加载失败时只记一次 evaluations{error} 与一次耗时，
// 且返回值与错误语义保持不变。
func TestEngineRecognizeMetrics(t *testing.T) {
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("创建日志记录器失败: %v", err)
	}
	engine := tagengine.NewEngine(newUnreachableCoreDB(t), logger)

	for _, tc := range []struct {
		// name 子用例名，同时用于隔离各子用例的租户维度
		name string
		// call 触发一次识别并返回其错误（同时校验返回值语义不变）
		call func(context.Context, any) error
	}{
		{"Recognize", func(ctx context.Context, target any) error {
			tags, err := engine.Recognize(ctx, target)
			if tags != nil {
				t.Errorf("规则加载失败时应返回空标签集合，实际为 %v", tags)
			}
			return err
		}},
		{"RecognizeWithDetail", func(ctx context.Context, target any) error {
			detail, err := engine.RecognizeWithDetail(ctx, target)
			if detail != nil {
				t.Errorf("规则加载失败时应返回空结果，实际为 %v", detail)
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenant := "tenant-metrics-" + tc.name
			if err := tc.call(context.Background(), &metricsModel{Tenant: tenant, Method: "GET"}); err == nil {
				t.Fatal("规则加载失败时应返回错误")
			}
			rm := metricsCollect(t)
			want := map[attribute.Key]string{
				metrics.AttributeTenant:  tenant,
				metrics.AttributeDomain:  string(models.IdentificationDomainTag),
				metrics.AttributeStage:   string(metrics.StageRecognize),
				metrics.AttributeOutcome: string(metrics.OutcomeError),
			}
			if evaluated := metricsSumFor(t, rm, metrics.MetricEvaluations, want); evaluated != 1 {
				t.Errorf("错误分支的受检量应为 1，实际为 %d", evaluated)
			}
			durationWant := map[attribute.Key]string{
				metrics.AttributeTenant: tenant,
				metrics.AttributeDomain: string(models.IdentificationDomainTag),
			}
			if samples := metricsHistogramCount(t, rm, metrics.MetricDuration, durationWant); samples != 1 {
				t.Errorf("耗时应记录 1 个样本，实际为 %d", samples)
			}
		})
	}
}

// metricsRule 是埋点用例写入的规则 Rego：method 为 GET 时产出 web_request 标签。
const metricsRule = `package zki

tags contains "web_request" if {
    input.method == "GET"
}`

// setupMetricsEngine 创建共享测试库与识别引擎，并写入一个启用规则，返回规则 ID。
// 租户行与规则在同一事务内插入，用例结束时随事务回滚。
func setupMetricsEngine(t *testing.T, tenant string) (*tagengine.Engine, uint) {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("创建日志记录器失败: %v", err)
	}
	db := testdb.Core(t)
	targetType, err := utils.TypeKey(&metricsModel{})
	if err != nil {
		t.Fatalf("推导目标模型类型键失败: %v", err)
	}
	if err := db.Exec(
		`INSERT INTO tenants (name, description, created_by) VALUES (?, '', '00000000-0000-0000-0000-000000000000') ON CONFLICT (name) DO NOTHING`,
		tenant,
	).Error; err != nil {
		t.Fatalf("写入租户失败: %v", err)
	}
	rule := &tag.TagRule{
		TenantName: tenant,
		Name:       "metrics-method-get",
		Model:      models.TaggableModelKey(targetType),
		Rego:       metricsRule,
		Enabled:    true,
	}
	if err := db.Create(rule).Error; err != nil {
		t.Fatalf("写入标签规则失败: %v", err)
	}
	return tagengine.NewEngine(db, logger), rule.ID
}

// TestEngineRecognizeOutcomeMetrics 校验命中、未命中与无规则跳过的埋点口径：
// 每个受检记录只记一次 evaluations，命中另记 findings、rule_hit_share 与 tags_per_record，
// 逐规则识别再按命中规则记 rule_hits；无规则组只记 skips{no_rules} 且不计受检与耗时。
func TestEngineRecognizeOutcomeMetrics(t *testing.T) {
	tenant := "tenant-metrics-outcome"
	engine, ruleID := setupMetricsEngine(t, tenant)
	ctx := context.Background()
	base := map[attribute.Key]string{
		metrics.AttributeTenant: tenant,
		metrics.AttributeDomain: string(models.IdentificationDomainTag),
		metrics.AttributeStage:  string(metrics.StageRecognize),
	}

	hitWant := copyAttrs(base, metrics.AttributeOutcome, string(metrics.OutcomeHit))
	tags, err := engine.Recognize(ctx, &metricsModel{Tenant: tenant, Method: "GET"})
	if err != nil || len(tags) != 1 {
		t.Fatalf("规则命中时应返回 1 个标签，实际 tags=%v err=%v", tags, err)
	}
	rm := metricsCollect(t)
	if evaluated := metricsSumFor(t, rm, metrics.MetricEvaluations, hitWant); evaluated != 1 {
		t.Errorf("命中分支的受检量应为 1，实际为 %d", evaluated)
	}
	if findings := metricsSumFor(t, rm, metrics.MetricFindings, hitWant); findings != 1 {
		t.Errorf("命中分支的产出量应为 1，实际为 %d", findings)
	}
	if samples := metricsHistogramCount(t, rm, metrics.MetricTagRuleHitShare, hitWant); samples != 1 {
		t.Errorf("规则命中占比应记录 1 个样本，实际为 %d", samples)
	}
	// 单条记录标签数由逐规则识别记录（流量处理链路走该路径），组级识别不记。
	if samples := metricsHistogramCount(t, rm, metrics.MetricTagTagsPerRecord, hitWant); samples != 0 {
		t.Errorf("组级识别不应记录单条记录标签数，实际为 %d", samples)
	}

	missWant := copyAttrs(base, metrics.AttributeOutcome, string(metrics.OutcomeMiss))
	if _, err := engine.Recognize(ctx, &metricsModel{Tenant: tenant, Method: "POST"}); err != nil {
		t.Fatalf("未命中时不应返回错误，实际为 %v", err)
	}
	rm = metricsCollect(t)
	if evaluated := metricsSumFor(t, rm, metrics.MetricEvaluations, missWant); evaluated != 1 {
		t.Errorf("未命中分支的受检量应为 1，实际为 %d", evaluated)
	}
	if findings := metricsSumFor(t, rm, metrics.MetricFindings, missWant); findings != 0 {
		t.Errorf("未命中分支不应记录产出量，实际为 %d", findings)
	}

	// 逐规则识别：命中标签数与规则命中量按规则定位记录。
	detail, err := engine.RecognizeWithDetail(ctx, &metricsModel{Tenant: tenant, Method: "GET"})
	if err != nil || detail == nil || len(detail.Tags) != 1 {
		t.Fatalf("逐规则识别应返回 1 个标签，实际 detail=%+v err=%v", detail, err)
	}
	rm = metricsCollect(t)
	if evaluated := metricsSumFor(t, rm, metrics.MetricEvaluations, hitWant); evaluated != 2 {
		t.Errorf("两次命中后受检量应为 2，实际为 %d", evaluated)
	}
	ruleWant := copyAttrs(base, metrics.AttributeRuleID, strconv.FormatUint(uint64(ruleID), 10))
	ruleWant[metrics.AttributeRuleName] = "metrics-method-get"
	if hits := metricsSumFor(t, rm, metrics.MetricRuleHits, ruleWant); hits != 1 {
		t.Errorf("命中规则的规则命中量应为 1，实际为 %d", hits)
	}
	if samples := metricsHistogramCount(t, rm, metrics.MetricTagTagsPerRecord, hitWant); samples != 1 {
		t.Errorf("单条记录标签数应记录 1 个样本，实际为 %d", samples)
	}

	// 无规则组：只记跳过原因，不计受检量、产出量与耗时。
	emptyTenant := "tenant-metrics-no-rules"
	if _, err := engine.Recognize(ctx, &metricsModel{Tenant: emptyTenant, Method: "GET"}); err != nil {
		t.Fatalf("无规则组时不应返回错误，实际为 %v", err)
	}
	rm = metricsCollect(t)
	skipWant := map[attribute.Key]string{
		metrics.AttributeTenant: emptyTenant,
		metrics.AttributeDomain: string(models.IdentificationDomainTag),
		metrics.AttributeStage:  string(metrics.StageRecognize),
		metrics.AttributeReason: string(metrics.SkipNoRules),
	}
	if skips := metricsSumFor(t, rm, metrics.MetricSkips, skipWant); skips != 1 {
		t.Errorf("无规则组时应记录 1 次跳过，实际为 %d", skips)
	}
	noRulesWant := map[attribute.Key]string{
		metrics.AttributeTenant: emptyTenant,
		metrics.AttributeDomain: string(models.IdentificationDomainTag),
		metrics.AttributeStage:  string(metrics.StageRecognize),
	}
	if evaluated := metricsSumFor(t, rm, metrics.MetricEvaluations, noRulesWant); evaluated != 0 {
		t.Errorf("跳过不构成受检单元，受检量应为 0，实际为 %d", evaluated)
	}
	if samples := metricsHistogramCount(t, rm, metrics.MetricDuration, noRulesWant); samples != 0 {
		t.Errorf("跳过不应记录耗时样本，实际为 %d", samples)
	}
}

// copyAttrs 复制属性期望集合并追加一个键值，避免多个断言共享同一 map 造成串扰。
func copyAttrs(base map[attribute.Key]string, key attribute.Key, value string) map[attribute.Key]string {
	out := make(map[attribute.Key]string, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	out[key] = value
	return out
}
