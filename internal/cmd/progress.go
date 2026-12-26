package cmd

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	// 标准库
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	// 第三方
	"github.com/pterm/pterm"

	// 项目内部
	ai "zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// syncProgress 是 contract.SyncReporter 的 CLI 渲染实现：以 pterm 进度条实时展示处理进度，
// 并在结束后打印逐条明细汇总表。它供 sync docs / sync apis / sync embeddings 三条链路复用；
// 同一实例只服务于一次 Start→Step...→Finish 生命周期。
type syncProgress struct {
	// tenant 本次同步的目标租户，用于头部信息与进度条标题。
	tenant string
	// model 本次使用的 embedding 模型名，未知时为 "-"。
	model string
	// bar 进度条实例；total<=0 或非终端时为 nil（降级为仅上报不渲染进度条）。
	bar *terminalProgress
	// rows 逐条进度明细，Finish 时汇总为表格。
	rows []contract.SyncProgressItem
	// total 本次待处理总条数。
	total int
	// done 已完成条数累计。
	done int
	// mu 保护 bar/rows/total/done，Step 可能被并发调用。
	mu sync.Mutex
}

// newSyncProgress 构造一个进度上报实例；model 未知时传 "-"。
func newSyncProgress(tenant, model string) *syncProgress {
	return &syncProgress{tenant: tenant, model: model}
}

// progressTerminal 判断进度条输出目标是否为终端：pterm 进度条靠 \r 原地刷新，非终端（CI
// 日志、管道、重定向）下每次刷新都会变成一行新日志，因此非终端不渲染进度条。
func progressTerminal() bool {
	return isTerminalFile(os.Stderr)
}

// isTerminalFile 判断文件是否为字符设备（终端）；为空或取不到文件状态时按非终端处理。
func isTerminalFile(file *os.File) bool {
	if file == nil {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// clearProgressLine 擦除进度条所在整行并把光标移回行首：pterm 的 RemoveWhenDone 只用空格
// 覆盖，行尾仍会留下空行；这里补一次整行擦除，保证结束后不残留进度条痕迹。
func clearProgressLine() {
	if !progressTerminal() {
		return
	}
	fmt.Fprint(os.Stderr, "\r\x1b[2K")
}

// Start 上报本次待处理总条数：总是先打印头部信息；total<=0 时仅提示「无需处理」并返回，
// 否则在终端上创建进度条。非终端下不创建进度条，只保留明细汇总。
func (p *syncProgress) Start(total int) {
	p.mu.Lock()
	p.total = total
	p.done = 0
	p.mu.Unlock()

	pterm.Info.Println(translate.T("cli.sync.progress.header", map[string]any{
		"Tenant": p.tenant,
		"Model":  p.model,
		"Total":  total,
	}))
	if total <= 0 {
		pterm.Info.Println(translate.T("cli.sync.progress.empty", nil))
		return
	}

	bar := newTerminalProgress()
	bar.start(p.tenant, int64(total), false)
	p.mu.Lock()
	p.bar = bar
	p.mu.Unlock()
}

// Step 上报一条进度明细：记录明细、累加已完成条数并推进进度条。
func (p *syncProgress) Step(item contract.SyncProgressItem) {
	p.mu.Lock()
	p.rows = append(p.rows, item)
	p.done += item.Count
	bar := p.bar
	p.mu.Unlock()
	if bar != nil {
		bar.add(item.Count)
	}
}

// Finish 结束上报：幂等地结束进度条，并在有明细时打印汇总表。可安全重复调用。
func (p *syncProgress) Finish() {
	p.mu.Lock()
	bar := p.bar
	rows := p.rows
	p.mu.Unlock()

	if bar != nil {
		bar.finish()
	}
	if len(rows) > 0 {
		_ = pterm.DefaultTable.WithHasHeader().WithData(buildSyncTable(rows)).Render()
	}
}

// formatDuration 将耗时格式化为人读文本：<1s 显示 "350ms"，<1min 显示 "1.2s"，否则 "1m05s"。
func formatDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
	case d < time.Minute:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	default:
		minutes := int(d.Minutes())
		seconds := int(d.Seconds()) % 60
		return strconv.Itoa(minutes) + "m" + strconv.Itoa(seconds/10) + strconv.Itoa(seconds%10) + "s"
	}
}

// formatElapsedMs 将毫秒耗时格式化为人读文本（委托 formatDuration）。
func formatElapsedMs(ms int64) string {
	return formatDuration(time.Duration(ms) * time.Millisecond)
}

// formatCountGrouped 三位分组格式化整数（1234567 → "1,234,567"）。
func formatCountGrouped(n int) string {
	s := strconv.Itoa(n)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	}
	if len(s) <= 3 {
		return sign + s
	}
	var b strings.Builder
	b.WriteString(sign)
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
		b.WriteString(",")
	}
	for i := pre; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteString(",")
		}
	}
	return b.String()
}

// formatTokens 格式化 token 数：非正数（供应商未返回用量）显示 "-"，否则千分位分组。
func formatTokens(n int) string {
	if n <= 0 {
		return "-"
	}
	return formatCountGrouped(n)
}

// syncItemTitle 取明细条目标题：Title 非空时用 Title，为空（记忆批）时取
// cli.sync.progress.memory-item（占位 Count）。
func syncItemTitle(row contract.SyncProgressItem) string {
	if row.Title != "" {
		return row.Title
	}
	return translate.T("cli.sync.progress.memory-item", map[string]any{"Count": row.Count})
}

// syncActionLabel 把动作标识翻译为本地化标签（cli.sync.progress.action.<action>）；
// action 为空时返回 "-"。
func syncActionLabel(action string) string {
	if action == "" {
		return "-"
	}
	return translate.T("cli.sync.progress.action."+action, nil)
}

// buildSyncTable 组装汇总表数据：表头（条目/动作/耗时/输入 Token/输出 Token）+ 逐条明细 +
// 合计行。合计行的「条目」列取 cli.sync.progress.total-row，「动作」列取 cli.sync.progress.count
// （占位 Count = 各行 Count 之和），耗时与 token 列取各行之和。
func buildSyncTable(rows []contract.SyncProgressItem) [][]string {
	data := [][]string{{
		translate.T("cli.sync.progress.col.item", nil),
		translate.T("cli.sync.progress.col.action", nil),
		translate.T("cli.sync.progress.col.elapsed", nil),
		translate.T("cli.sync.progress.col.prompt", nil),
		translate.T("cli.sync.progress.col.completion", nil),
	}}
	var totalCount int
	var totalElapsed int64
	var totalPrompt, totalCompletion int
	for _, row := range rows {
		data = append(data, []string{
			syncItemTitle(row),
			syncActionLabel(row.Action),
			formatElapsedMs(row.ElapsedMs),
			formatTokens(row.Usage.PromptTokens),
			formatTokens(row.Usage.CompletionTokens),
		})
		totalCount += row.Count
		totalElapsed += row.ElapsedMs
		totalPrompt += row.Usage.PromptTokens
		totalCompletion += row.Usage.CompletionTokens
	}
	data = append(data, []string{
		translate.T("cli.sync.progress.total-row", nil),
		translate.T("cli.sync.progress.count", map[string]any{"Count": totalCount}),
		formatElapsedMs(totalElapsed),
		formatTokens(totalPrompt),
		formatTokens(totalCompletion),
	})
	return data
}

// embeddingModelName 取当前 embedding 模型名用于进度头部展示：rt.Embed() 失败或不支持
// 模型名能力时返回 "-"。
func embeddingModelName(rt *ai.Runtime) string {
	emb, err := rt.Embed()
	if err != nil {
		return "-"
	}
	if namer, ok := emb.(interface{ ModelName() string }); ok {
		return namer.ModelName()
	}
	return "-"
}
