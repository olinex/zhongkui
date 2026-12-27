package tag_event

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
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

// metricsSumFor 返回指定求和类指标中属性匹配给定键值的数据点取值之和。
// 指标尚未产生任何数据点时返回 0，供用例以增量方式断言。
func metricsSumFor(t *testing.T, name string, want map[attribute.Key]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := metricsReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("采集指标失败: %v", err)
	}
	var total int64
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name != name {
				continue
			}
			sum, ok := metrics.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("指标 %s 应为 int64 求和类型，实际为 %T", name, metrics.Data)
			}
			for _, dp := range sum.DataPoints {
				if metricsAttrsMatch(dp.Attributes, want) {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// newUnreachableCoreDB 构造指向不可达地址的 core 库连接：关闭自动 Ping 后建连成功，
// 首次查询立即失败，用于验证检测埋点的加载错误分支而不依赖外部 PostgreSQL。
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

// newDetectTask 构造携带游标时间点的检测任务。
func newDetectTask(t *testing.T, triggerAt time.Time) *asynq.Task {
	t.Helper()
	raw, err := json.Marshal(pipeline.CursorTaskPayload{TriggerAt: triggerAt, Payload: map[string]any{}})
	if err != nil {
		t.Fatalf("序列化游标载荷失败: %v", err)
	}
	return asynq.NewTask(jobs.TagEventDetect, raw)
}

// TestEventDetectHandler_LoadError 校验条件加载失败时按既有语义返回错误以触发重试，
// 且不产生任何受检单元埋点（受检单元是条件，加载失败时没有条件被评估）。
func TestEventDetectHandler_LoadError(t *testing.T) {
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("创建日志记录器失败: %v", err)
	}
	handler := &EventDetectHandler{coreDB: newUnreachableCoreDB(t), logger: logger}

	evaluatedWant := map[attribute.Key]string{
		metrics.AttributeTenant: "",
		metrics.AttributeDomain: string(models.IdentificationDomainRisk),
		metrics.AttributeStage:  string(metrics.StageDetect),
	}
	evaluatedBefore := metricsSumFor(t, metrics.MetricEvaluations, evaluatedWant)

	if err := handler.Do(context.Background(), newDetectTask(t, time.Now())); err == nil {
		t.Fatal("条件加载失败时应返回错误以触发重试")
	}
	if delta := metricsSumFor(t, metrics.MetricEvaluations, evaluatedWant) - evaluatedBefore; delta != 0 {
		t.Errorf("加载失败时不应记录受检量，实际增加 %d", delta)
	}
}

// TestEventDetectHandler_SkipMetrics 校验非法表达式与非法阈值条件逐条记录跳过原因（携带规则标识），
// 且不再执行检测。该用例依赖 core 库，未开启集成测试时跳过。
func TestEventDetectHandler_SkipMetrics(t *testing.T) {
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("创建日志记录器失败: %v", err)
	}
	db := testdb.Core(t)
	rule := &tag.TagEventRule{
		TenantName:     "default",
		Name:           "metrics-skip-rule",
		Enabled:        true,
		SuppressWindow: serializer.DurationNS(time.Hour),
		Model:          models.TaggableModelKeyHttpTransport,
		Dimension:      models.DimensionFPTcpClientSig,
	}
	if err := db.Create(rule).Error; err != nil {
		t.Fatalf("写入标签事件规则失败: %v", err)
	}
	for _, cond := range []*tag.TagEventCondition{
		{
			TagEventRuleID: rule.ID,
			Name:           "invalid-expr",
			Window:         serializer.DurationNS(5 * time.Minute),
			Threshold:      1,
			Expression:     "A AND",
			Enabled:        true,
		},
		{
			TagEventRuleID: rule.ID,
			Name:           "invalid-threshold",
			Window:         serializer.DurationNS(5 * time.Minute),
			Threshold:      0,
			Expression:     "A",
			Enabled:        true,
		},
	} {
		if err := db.Create(cond).Error; err != nil {
			t.Fatalf("写入标签事件条件失败: %v", err)
		}
	}
	handler := &EventDetectHandler{coreDB: db, logger: logger}

	base := map[attribute.Key]string{
		metrics.AttributeDomain:   string(models.IdentificationDomainRisk),
		metrics.AttributeStage:    string(metrics.StageDetect),
		metrics.AttributeRuleName: rule.Name,
	}
	reasonWant := func(reason metrics.SkipReason) map[attribute.Key]string {
		want := make(map[attribute.Key]string, len(base)+1)
		for k, v := range base {
			want[k] = v
		}
		want[metrics.AttributeReason] = string(reason)
		return want
	}
	invalidConditionWant := reasonWant(metrics.SkipInvalidCondition)
	invalidThresholdWant := reasonWant(metrics.SkipInvalidThreshold)
	conditionBefore := metricsSumFor(t, metrics.MetricSkips, invalidConditionWant)
	thresholdBefore := metricsSumFor(t, metrics.MetricSkips, invalidThresholdWant)
	evaluatedBefore := metricsSumFor(t, metrics.MetricEvaluations, map[attribute.Key]string{
		metrics.AttributeDomain: string(models.IdentificationDomainRisk),
		metrics.AttributeStage:  string(metrics.StageDetect),
	})

	if err := handler.Do(context.Background(), newDetectTask(t, time.Now())); err != nil {
		t.Fatalf("仅有跳过条件时不应返回错误，实际为 %v", err)
	}
	if delta := metricsSumFor(t, metrics.MetricSkips, invalidConditionWant) - conditionBefore; delta != 1 {
		t.Errorf("非法表达式条件的跳过量应增加 1，实际增加 %d", delta)
	}
	if delta := metricsSumFor(t, metrics.MetricSkips, invalidThresholdWant) - thresholdBefore; delta != 1 {
		t.Errorf("非法阈值条件的跳过量应增加 1，实际增加 %d", delta)
	}
	if delta := metricsSumFor(t, metrics.MetricEvaluations, map[attribute.Key]string{
		metrics.AttributeDomain: string(models.IdentificationDomainRisk),
		metrics.AttributeStage:  string(metrics.StageDetect),
	}) - evaluatedBefore; delta != 0 {
		t.Errorf("跳过不构成受检单元，受检量不应增加，实际增加 %d", delta)
	}
}
