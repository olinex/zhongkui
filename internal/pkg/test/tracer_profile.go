//go:build profile
// +build profile

// 本文件实现 profile 构建下的阶段耗时统计：Begin/End 的计时与累计、Report 的汇总与表格渲染。
package test

import (
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/pterm/pterm"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// NewStageTracer 创建一个 StageTracer 实例。
func NewStageTracer() *StageTracer {
	return &StageTracer{
		records: make(map[string]*stageRecord, 64),
		stack:   make([]stackEntry, 0, 64),
	}
}

// beginStage 把命名阶段压入计时栈，开始计时。
func beginStage(t *StageTracer, name string) {
	t.mu.Lock()
	t.stack = append(t.stack, stackEntry{name: name, start: time.Now()})
	t.mu.Unlock()
}

// endStage 弹出最近一次开始计时的阶段并累计其耗时。
func endStage(t *StageTracer) {
	t.mu.Lock()
	if len(t.stack) == 0 {
		t.mu.Unlock()
		return
	}
	entry := t.stack[len(t.stack)-1]
	t.stack = t.stack[:len(t.stack)-1]
	elapsed := time.Since(entry.start)
	ns := elapsed.Nanoseconds()

	rec, ok := t.records[entry.name]
	if !ok {
		rec = &stageRecord{name: entry.name, minNs: ns, maxNs: ns}
		t.records[entry.name] = rec
	}
	rec.callCount++
	rec.totalNs += ns
	if ns < rec.minNs {
		rec.minNs = ns
	}
	if ns > rec.maxNs {
		rec.maxNs = ns
	}
	t.mu.Unlock()
}

// reportStages 汇总各阶段的调用次数与耗时并输出统计报告。
func reportStages(t *StageTracer) {
	t.mu.Lock()
	records := make([]*stageRecord, 0, len(t.records))
	for _, rec := range t.records {
		records = append(records, rec)
	}
	totalNs := int64(0)
	for _, rec := range records {
		totalNs += rec.totalNs
	}
	t.mu.Unlock()

	sort.Slice(records, func(i, j int) bool {
		return records[i].totalNs > records[j].totalNs
	})

	printReport(nil, records, totalNs)
}

// printReport 将阶段耗时统计报告渲染到指定的 writer（nil 表示 pterm 默认输出）
func printReport(w io.Writer, records []*stageRecord, totalNs int64) {
	pterm.DefaultHeader.WithFullWidth().WithWriter(w).Println(translate.T("cli.tracer.report-title", nil))

	if len(records) == 0 {
		pterm.Warning.WithWriter(w).Println(translate.T("cli.tracer.no-data", nil))
		return
	}

	data := pterm.TableData{
		{
			translate.T("cli.tracer.col-stage", nil),
			translate.T("cli.tracer.col-calls", nil),
			translate.T("cli.tracer.col-total", nil),
			translate.T("cli.tracer.col-avg", nil),
			translate.T("cli.tracer.col-min", nil),
			translate.T("cli.tracer.col-max", nil),
			translate.T("cli.tracer.col-ratio", nil),
		},
	}

	for _, rec := range records {
		avg := rec.totalNs / rec.callCount
		ratio := 0.0
		if totalNs > 0 {
			ratio = float64(rec.totalNs) / float64(totalNs) * 100
		}

		data = append(data, []string{
			rec.name,
			fmt.Sprintf("%d", rec.callCount),
			formatNS(rec.totalNs),
			formatNS(avg),
			formatNS(rec.minNs),
			formatNS(rec.maxNs),
			fmt.Sprintf("%.1f%%", ratio),
		})
	}

	if err := pterm.DefaultTable.WithHasHeader().WithData(data).WithWriter(w).Render(); err != nil {
		pterm.Error.WithWriter(w).Println(translate.T("cli.tracer.render-error", map[string]any{"Err": err}))
	}
	pterm.Info.WithWriter(w).Println(translate.T("cli.tracer.total-records", map[string]any{"Count": len(records)}))
}

// formatNS 把纳秒数格式化为带单位的时长字符串。
func formatNS(ns int64) string {
	return (time.Duration(ns) * time.Nanosecond).String()
}
