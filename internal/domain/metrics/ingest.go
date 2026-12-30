// Package metrics（本文件）提供指标入库写入器：把 OTLP 接收端解析出的
// 指标明细行按配置的批次大小写入 raw 库的 otel_metric_points 表。
package metrics

import (
	"context"

	metricsmodel "zhongkuisec.com/zhongkui/internal/models/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// IngestWriter 是 raw 库指标明细写入器，由 OTLP 接收端调用。
type IngestWriter struct {
	// db raw 库连接，用于批量写入指标明细行。
	db *database.DB
	// logger 记录写入失败信息的告警日志。
	logger *logging.Logger
	// batchSize 是单批写入的行数上限，由配置注入（默认值见配置的 default 标签）。
	batchSize int
}

// NewIngestWriter 创建指标明细写入器；db 为 nil 时返回 nil，由调用方决定是否装配。
// batchSize 为单批写入行数上限，取自配置默认值注入后的结果。
func NewIngestWriter(db *database.DB, logger *logging.Logger, batchSize int) *IngestWriter {
	if db == nil {
		return nil
	}
	return &IngestWriter{db: db, logger: logger, batchSize: batchSize}
}

// Write 把指标明细行按配置的单批行数上限写入 raw 库 otel_metric_points 表。
// 写入失败时记录告警日志并返回错误，由接收端转换为可重试的 gRPC 状态。
func (w *IngestWriter) Write(ctx context.Context, rows []metricsmodel.MetricPoint) error {
	if len(rows) == 0 {
		return nil
	}
	if w == nil || w.db == nil {
		return errors.New("metrics: raw database is unavailable")
	}
	if err := w.db.WithContext(ctx).
		Table(base.TableOtelMetricPoints).
		CreateInBatches(&rows, w.batchSize).Error; err != nil {
		if w.logger != nil {
			w.logger.Ctx(ctx).Warnf("metrics: write %d metric points to %s failed, err=%v",
				len(rows), base.TableOtelMetricPoints, err)
		}
		return errors.Wrapf(err, "metrics: write %d metric points to %s failed", len(rows), base.TableOtelMetricPoints)
	}
	return nil
}
