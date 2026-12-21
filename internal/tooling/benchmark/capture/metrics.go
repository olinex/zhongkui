package bench

import (
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/pterm/pterm"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// CaptureMetrics 单次抓包基准测试的性能指标集合。
type CaptureMetrics struct {
	// Name 基准用例名称。
	Name string `json:"name"`
	// SentCount 发送的数据包数量。
	SentCount int `json:"sentCount"`
	// CapturedCount 实际捕获到的数据包数量。
	CapturedCount int `json:"capturedCount"`
	// TotalBytes 捕获到的总字节数。
	TotalBytes int64 `json:"totalBytes"`
	// Duration 本次抓包持续时间（JSON 报告使用毫秒字段 DurationMs）。
	Duration time.Duration `json:"-"`
	// PPS 每秒包数（packets per second）。
	PPS float64 `json:"pps"`
	// BPS 每秒字节数（bytes per second）。
	BPS float64 `json:"bps"`
	// LostCount 丢失的数据包数量。
	LostCount int `json:"lostCount"`
	// LossRate 丢包率（百分比）。
	LossRate float64 `json:"lossRate"`
}

var (
	resultsMu sync.Mutex
	results   []*CaptureMetrics
)

// Compute 根据持续时间与计数计算 PPS、BPS、丢包数与丢包率。
func (m *CaptureMetrics) Compute() {
	if m.Duration > 0 {
		m.PPS = float64(m.CapturedCount) / m.Duration.Seconds()
		m.BPS = float64(m.TotalBytes) / m.Duration.Seconds()
	}
	m.LostCount = m.SentCount - m.CapturedCount
	if m.SentCount > 0 {
		m.LossRate = float64(m.LostCount) / float64(m.SentCount) * 100
	}
}

// ReportToBenchmark 将指标上报给基准测试框架并追加到全局结果集。
func (m *CaptureMetrics) ReportToBenchmark(b *testing.B) {
	b.ReportMetric(m.PPS, "pps")
	b.ReportMetric(m.BPS, "bps")
	b.ReportMetric(m.LossRate, "loss_rate")

	resultsMu.Lock()
	results = append(results, m)
	resultsMu.Unlock()
}

// PrintResultsTable 以表格形式打印所有收集到的基准指标。
func PrintResultsTable() {
	resultsMu.Lock()
	defer resultsMu.Unlock()

	if len(results) == 0 {
		return
	}

	data := pterm.TableData{
		{
			translate.T("cli.bench.col-name", nil),
			translate.T("cli.bench.col-sent", nil),
			translate.T("cli.bench.col-captured", nil),
			translate.T("cli.bench.col-lost", nil),
			translate.T("cli.bench.col-loss-rate", nil),
			translate.T("cli.bench.col-pps", nil),
			translate.T("cli.bench.col-bps", nil),
			translate.T("cli.bench.col-duration", nil),
		},
	}

	for _, m := range results {
		data = append(data, []string{
			m.Name,
			strconv.FormatInt(int64(m.SentCount), 10),
			strconv.FormatInt(int64(m.CapturedCount), 10),
			strconv.FormatInt(int64(m.LostCount), 10),
			strconv.FormatFloat(m.LossRate, 'f', 2, 64) + "%",
			FormatRate(m.PPS),
			FormatRate(m.BPS),
			m.Duration.String(),
		})
	}

	pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// FormatRate 把 PPS / BPS 等速率格式化为带单位的可读文本（M / K / 原值）。
func FormatRate(rate float64) string {
	switch {
	case rate >= 1000000:
		return fmt.Sprintf("%.2fM", rate/1e6)
	case rate >= 1000:
		return fmt.Sprintf("%.1fK", rate/1e3)
	default:
		return fmt.Sprintf("%.1f", rate)
	}
}
