package metrics

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm/schema"

	"zhongkuisec.com/zhongkui/internal/models/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestNewIngestWriterNilDB 校验 db 为 nil 时构造函数返回 nil，由调用方跳过装配。
func TestNewIngestWriterNilDB(t *testing.T) {
	if writer := NewIngestWriter(nil, nil, 0); writer != nil {
		t.Error("db 为 nil 时应返回 nil")
	}
}

// TestNewIngestWriterBatchSize 校验批次大小直接取自配置注入值。
func TestNewIngestWriterBatchSize(t *testing.T) {
	db := &database.DB{}
	if writer := NewIngestWriter(db, nil, 128); writer == nil || writer.batchSize != 128 {
		t.Errorf("应保留配置传入的 batchSize=128，实际为 %+v", writer)
	}
}

// TestIngestWriterWriteEmpty 校验空行集合直接返回 nil，不触碰数据库。
func TestIngestWriterWriteEmpty(t *testing.T) {
	if err := (&IngestWriter{}).Write(context.Background(), nil); err != nil {
		t.Fatalf("空行写入不应报错，实际为 %v", err)
	}
}

// TestIngestWriterWriteNilDB 校验 db 不可用时返回错误，由接收端转换为可重试状态。
func TestIngestWriterWriteNilDB(t *testing.T) {
	rows := []metrics.MetricPoint{{MetricName: "zk.test"}}
	if err := (&IngestWriter{}).Write(context.Background(), rows); err == nil {
		t.Fatal("db 不可用时应返回错误")
	}
}

// TestMetricPointSchemaParses 守卫明细行模型可被 gorm 解析：直方图的桶计数与桶上界是
// ClickHouse Array 列，切片字段必须显式声明列类型，否则 gorm 会把它们当关联关系解析并报
// unsupported data type，使整表指标写入中断。
func TestMetricPointSchemaParses(t *testing.T) {
	if _, err := schema.Parse(&metrics.MetricPoint{}, &sync.Map{}, schema.NamingStrategy{}); err != nil {
		t.Fatalf("解析指标明细行模型失败：%v", err)
	}
}

// TestIngestHistogramBucketsRoundTrip 校验带直方图桶的明细行可经 gorm 批量写入 raw 库并完整读回；
// 依赖 ClickHouse 测试库，默认跳过（设置 ZKI_TEST_INTEGRATION=1 时执行）。
func TestIngestHistogramBucketsRoundTrip(t *testing.T) {
	db := testdb.Raw(t)

	now := time.Now().UTC().Truncate(time.Millisecond)
	row := metrics.MetricPoint{
		Tenant:         "tenant-a",
		ServiceName:    "web",
		Scope:          "zhongkui/test",
		MetricName:     "zk.test.histogram",
		MetricType:     base.MetricPointTypeHistogram,
		Unit:           "ms",
		Attributes:     "{}",
		Timestamp:      now,
		ValueCount:     3,
		ValueSum:       1.5,
		BucketCounts:   []uint64{1, 2, 0},
		ExplicitBounds: []float64{0.1, 0.5},
		CreatedAt:      now,
	}
	writer := NewIngestWriter(db, nil, 500)
	if err := writer.Write(context.Background(), []metrics.MetricPoint{row}); err != nil {
		t.Fatalf("写入指标明细行失败：%v", err)
	}

	var got metrics.MetricPoint
	if err := db.Table(base.TableOtelMetricPoints).Where("metric_name = ?", row.MetricName).Take(&got).Error; err != nil {
		t.Fatalf("读回指标明细行失败：%v", err)
	}
	if !slices.Equal(got.BucketCounts, row.BucketCounts) {
		t.Fatalf("桶计数未完整往返：期望 %v，实际 %v", row.BucketCounts, got.BucketCounts)
	}
	if !slices.Equal(got.ExplicitBounds, row.ExplicitBounds) {
		t.Fatalf("桶上界未完整往返：期望 %v，实际 %v", row.ExplicitBounds, got.ExplicitBounds)
	}
}
