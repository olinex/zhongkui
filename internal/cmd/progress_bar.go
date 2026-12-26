// 本文件是 CLI 进度条的轻量封装：直接使用 pterm 单行进度条，结束后移除该行。
// 非终端或总数未知时不渲染，日志保持逐行输出。

package cmd

import (
	"github.com/pterm/pterm"
)

// terminalProgress 是一次 CLI 进度条的生命周期：pterm 负责单行刷新，finish 擦除该行。
type terminalProgress struct {
	// bar pterm 进度条；nil 表示未开始（非终端或总数未知）。
	bar *pterm.ProgressbarPrinter
	// started 是否已尝试创建，避免重复创建。
	started bool
	// stopped 是否已结束，保证 finish 幂等。
	stopped bool
}

// newTerminalProgress 构造一个尚未开始的进度条；总数在首次上报时确定。
func newTerminalProgress() *terminalProgress {
	return &terminalProgress{}
}

// start 创建进度条：仅终端且总数已知时渲染；bytes 为 true 时只显示标题，不显示条数。
func (p *terminalProgress) start(title string, total int64, bytes bool) {
	if p.started || total <= 0 || !progressTerminal() {
		return
	}
	p.started = true
	bar, err := pterm.DefaultProgressbar.
		WithTotal(int(total)).
		WithTitle(title).
		WithShowCount(!bytes).
		WithShowPercentage(true).
		WithRemoveWhenDone(true).
		Start()
	if err != nil {
		pterm.Error.Println(err.Error())
		return
	}
	p.bar = bar
}

// add 推进进度。
func (p *terminalProgress) add(n int) {
	if p.stopped || p.bar == nil || n <= 0 {
		return
	}
	p.bar.Add(n)
}

// finish 结束进度条并擦除该行；pterm 的 RemoveWhenDone 只用空格覆盖，这里补一次整行擦除。
func (p *terminalProgress) finish() {
	if p.stopped {
		return
	}
	p.stopped = true
	if p.bar == nil {
		return
	}
	_, _ = p.bar.Stop()
	clearProgressLine()
}
