// 本文件承载抓包基准子命令：把 wire、流量档位、抓取口径与回放口径组合成用例，顺序执行并
// 输出汇总表与可选 JSON 报告。环境不支持的用例按跳过处理并继续，真实故障立即失败。

package cmd

import (
	// 标准库
	"context"
	"runtime"
	"strconv"
	"strings"
	"time"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	capturebench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// defaultCaptureDataDir 是抓包基准 pcap 的默认目录（仓库布局）。
const defaultCaptureDataDir = "internal/tooling/benchmark/capture/testdata"

// benchmarkCaptureCmd 执行抓包性能基线：不初始化依赖注入器，无需配置文件与数据库。
var benchmarkCaptureCmd = &cobra.Command{
	Use:         "capture",
	Short:       "cmd.benchmark.capture.short",
	Long:        "cmd.benchmark.capture.long",
	Example:     "cmd.benchmark.capture.example",
	Annotations: map[string]string{annotationSkipInjectorInit: "true"},
	RunE:        runBenchmarkCapture,
}

// benchmarkCaptureOptions 是抓包基准的命令行选项。
type benchmarkCaptureOptions struct {
	// wire 抓包实现（all 或具体名称）
	wire string
	// level 流量档位（all 或 smoke/small/big）
	level string
	// mode 抓取口径（copy/raw/both）
	mode string
	// slow 是否追加慢速回放变体（仅 copy 口径）
	slow bool
	// interval 慢速回放的包间隔
	interval time.Duration
	// nicCap 物理网卡 XDP 的抓包网卡
	nicCap string
	// nicSend 物理网卡 XDP 的发包网卡
	nicSend string
	// dataDir pcap 数据目录
	dataDir string
	// out JSON 报告输出路径
	out string
	// prepare 是否在运行前准备数据
	prepare bool
	// prepareOnly 是否只准备数据后退出
	prepareOnly bool
	// baseline 是否以本次结果重写黄金基线
	baseline bool
	// baselineFile 黄金基线文件路径（为空时按平台取默认路径）
	baselineFile string
	// noBaseline 是否跳过基线比较
	noBaseline bool
	// failOnSkip 环境不支持导致用例被跳过时是否判为失败
	failOnSkip bool
	// repeat 每个用例的重复次数（取吞吐最高的一次参与比较）
	repeat int
}

// runBenchmarkCapture 执行抓包基准：准备数据 → 展开用例 → 顺序执行 → 汇总输出。
func runBenchmarkCapture(cmd *cobra.Command, _ []string) error {
	v, err := newFlagViper(cmd)
	if err != nil {
		return err
	}
	opts, err := readBenchmarkCaptureOptions(v)
	if err != nil {
		return err
	}
	ctx := cmd.Context()

	if opts.prepare || opts.prepareOnly {
		pterm.Info.Println(translate.T("cli.benchmark.capture.preparing", map[string]any{"Dir": opts.dataDir}))
		progress := &capturePrepareProgress{}
		if err := capturebench.Prepare(ctx, opts.dataDir, progress.update); err != nil {
			progress.stop()
			return err
		}
		progress.stop()
		pterm.Success.Println(translate.T("cli.benchmark.capture.prepare-done", map[string]any{"Dir": opts.dataDir}))
		if opts.prepareOnly {
			return nil
		}
	}

	cases, err := opts.cases()
	if err != nil {
		return err
	}
	outcomes := make([]capturebench.Outcome, 0, len(cases))
	okCount, skipped := 0, 0
	for _, c := range cases {
		pterm.Info.Println(translate.T("cli.benchmark.capture.running", map[string]any{
			"Name":  c.Name(),
			"Wire":  string(c.Wire),
			"Level": c.Level.String(),
			"Mode":  string(c.Mode),
		}))
		out, runErr := runCaptureCase(ctx, c, opts.repeat)
		if runErr != nil {
			return runErr
		}
		outcomes = append(outcomes, out)
		if out.Status == capturebench.StatusSkipped {
			skipped++
			pterm.Warning.Println(translate.T("cli.benchmark.capture.skipped", map[string]any{
				"Name":   c.Name(),
				"Reason": out.SkipReason,
			}))
			continue
		}
		okCount++
	}
	printBenchmarkCaptureTable(outcomes)
	pterm.Info.Println(translate.T("cli.benchmark.capture.summary", map[string]any{
		"OK":      okCount,
		"Skipped": skipped,
	}))

	report := capturebench.Report{Platform: runtime.GOOS, Outcomes: outcomes}
	// 门禁结论先算后写：报告携带结论落盘，退化运行同样留下可汇总的产物
	gate, gateErr := applyCaptureBenchBaseline(opts, report)
	report.Gate = &gate
	if strings.TrimSpace(opts.out) != "" {
		if err := capturebench.WriteReport(opts.out, report); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.report-written", map[string]any{"Path": opts.out}))
	}
	if opts.failOnSkip {
		if err := failOnSkippedCases(outcomes); err != nil {
			return err
		}
	}
	return gateErr
}

// readBenchmarkCaptureOptions 从 viper 读取并校验抓包基准选项。
func readBenchmarkCaptureOptions(v *viper.Viper) (benchmarkCaptureOptions, error) {
	opts := benchmarkCaptureOptions{
		wire:         v.GetString("wire"),
		level:        v.GetString("level"),
		mode:         v.GetString("mode"),
		nicCap:       v.GetString("nic-cap"),
		nicSend:      v.GetString("nic-send"),
		dataDir:      v.GetString("data-dir"),
		out:          v.GetString("out"),
		slow:         v.GetBool("slow"),
		prepare:      v.GetBool("prepare"),
		prepareOnly:  v.GetBool("prepare-only"),
		interval:     v.GetDuration("interval"),
		baseline:     v.GetBool("baseline"),
		baselineFile: v.GetString("baseline-file"),
		noBaseline:   v.GetBool("no-baseline"),
		failOnSkip:   v.GetBool("fail-on-skip"),
		repeat:       max(v.GetInt("repeat"), 1),
	}
	return opts, nil
}

// runCaptureCase 重复执行同一用例并取吞吐最高的一次：单次回放会被调度抖动压低（实测同一
// 机器上可相差 20% 以上），取最大值使门禁只对稳定的性能回退生效；真实回退在所有重复里
// 都会体现，不会被取最大值掩盖。
func runCaptureCase(ctx context.Context, c capturebench.Case, repeat int) (capturebench.Outcome, error) {
	best, err := capturebench.Run(ctx, c)
	if err != nil || best.Status != capturebench.StatusOK {
		return best, err
	}
	for i := 1; i < repeat; i++ {
		out, runErr := capturebench.Run(ctx, c)
		if runErr != nil {
			return out, runErr
		}
		if out.Status == capturebench.StatusOK && out.PPS > best.PPS {
			best = out
		}
	}
	return best, nil
}

// failOnSkippedCases 在要求严格执行时把跳过用例判为失败，并列出每条跳过原因。
func failOnSkippedCases(outcomes []capturebench.Outcome) error {
	reasons := make([]string, 0, len(outcomes))
	for _, out := range outcomes {
		if out.Status != capturebench.StatusSkipped {
			continue
		}
		reasons = append(reasons, out.Name+"："+out.SkipReason)
	}
	if len(reasons) == 0 {
		return nil
	}
	return errors.New(translate.T("cli.benchmark.capture.skipped-not-allowed", map[string]any{
		"Cases": strings.Join(reasons, "；"),
	}))
}

// applyCaptureBenchBaseline 处理抓包基准的黄金基线并返回门禁结论：--baseline 以本次结果重写基线，
// --no-baseline 跳过比较，默认按平台与架构比较——吞吐只允许下降 20%，丢包率只允许上升 2 个百分点。
func applyCaptureBenchBaseline(opts benchmarkCaptureOptions, report capturebench.Report) (corpus.Gate, error) {
	if opts.baseline && opts.noBaseline {
		return corpus.Gate{Status: corpus.GateUnknown}, errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	path := strings.TrimSpace(opts.baselineFile)
	if path == "" {
		path = capturebench.DefaultBaselinePath(capturebench.BaselinePlatform())
	}
	gate := corpus.Gate{Status: corpus.GateSkipped, BaselinePath: path}
	if opts.noBaseline {
		return gate, nil
	}
	if opts.baseline {
		if err := capturebench.SaveBaseline(path, capturebench.NewBaseline(report)); err != nil {
			return gate, err
		}
		gate.Status = corpus.GateRefreshed
		pterm.Success.Println(translate.T("cli.benchmark.baseline-written", map[string]any{"Path": path}))
		return gate, nil
	}
	baseline, exists, err := capturebench.LoadBaseline(path)
	if err != nil {
		gate.Status = corpus.GateBaselineMissing
		return gate, err
	}
	if !exists {
		gate.Status = corpus.GateBaselineMissing
		pterm.Warning.Println(translate.T("cli.benchmark.capture.baseline-missing", map[string]any{"Path": path}))
		return gate, nil
	}
	executed := 0
	for _, out := range report.Outcomes {
		if out.Status == capturebench.StatusOK {
			executed++
		}
	}
	if executed == 0 {
		gate.Status = corpus.GateBaselineMissing
		pterm.Warning.Println(translate.T("cli.benchmark.capture.baseline-no-cases", map[string]any{"Path": path}))
		return gate, nil
	}
	comparison := capturebench.CompareBaseline(baseline, report)
	gate = capturebench.GateOf(comparison, path)
	for _, name := range comparison.NotRun {
		pterm.Warning.Println(translate.T("cli.benchmark.capture.baseline-not-run", map[string]any{"Name": name}))
	}
	if len(comparison.Diffs) > 0 {
		for _, diff := range comparison.Diffs {
			pterm.Error.Println(formatCaptureBaselineDiff(diff))
		}
		return gate, errors.New(translate.T("cli.benchmark.baseline-regressed", map[string]any{"Path": path}))
	}
	if gate.Status == corpus.GatePartial {
		pterm.Warning.Println(translate.T("cli.benchmark.capture.baseline-partial", map[string]any{"Path": path}))
		return gate, nil
	}
	pterm.Success.Println(translate.T("cli.benchmark.baseline-passed", map[string]any{"Path": path}))
	return gate, nil
}

// formatCaptureBaselineDiff 把一条基线差异渲染为带单位的提示文本。
func formatCaptureBaselineDiff(diff capturebench.BaselineDiff) string {
	key := "cli.benchmark.capture-diff." + string(diff.Kind)
	if diff.Kind == capturebench.BaselineDiffPlatform {
		return translate.T(key, map[string]any{"Current": diff.CurrentText, "Baseline": diff.BaselineText})
	}
	data := map[string]any{"Case": diff.Case}
	switch diff.Kind {
	case capturebench.BaselineDiffSent:
		data["Current"] = strconv.FormatInt(int64(diff.Current), 10)
		data["Baseline"] = strconv.FormatInt(int64(diff.Baseline), 10)
	case capturebench.BaselineDiffLoss:
		data["Current"] = strconv.FormatFloat(diff.Current, 'f', 2, 64) + "%"
		data["Baseline"] = strconv.FormatFloat(diff.Baseline, 'f', 2, 64) + "%"
	default:
		data["Current"] = capturebench.FormatRate(diff.Current)
		data["Baseline"] = capturebench.FormatRate(diff.Baseline)
	}
	return translate.T(key, data)
}

// cases 把 wire / level / mode 展开为按顺序执行的用例列表。
func (o benchmarkCaptureOptions) cases() ([]capturebench.Case, error) {
	wires, err := o.wires()
	if err != nil {
		return nil, err
	}
	levels, err := o.levels()
	if err != nil {
		return nil, err
	}
	modes, err := o.modes()
	if err != nil {
		return nil, err
	}
	if o.slow && len(modes) == 1 && modes[0] == capturebench.CaptureRaw {
		return nil, errors.New(translate.T("cli.benchmark.capture.invalid-mode-slow", nil))
	}
	cases := make([]capturebench.Case, 0, len(wires)*len(levels)*(len(modes)+1))
	for _, wire := range wires {
		for _, level := range levels {
			for _, mode := range modes {
				cases = append(cases, capturebench.Case{
					Wire:     wire,
					Level:    level,
					Mode:     mode,
					Replay:   capturebench.ReplayTopSpeed,
					Interval: o.interval,
					NicCap:   o.nicCap,
					NicSend:  o.nicSend,
					DataDir:  o.dataDir,
				})
			}
			if o.slow {
				cases = append(cases, capturebench.Case{
					Wire:     wire,
					Level:    level,
					Mode:     capturebench.CaptureCopy,
					Replay:   capturebench.ReplaySlow,
					Interval: o.interval,
					NicCap:   o.nicCap,
					NicSend:  o.nicSend,
					DataDir:  o.dataDir,
				})
			}
		}
	}
	return cases, nil
}

// wires 展开 wire 选项：all 取当前平台全部可用实现，否则按名称解析。
func (o benchmarkCaptureOptions) wires() ([]capturebench.WireKind, error) {
	if strings.EqualFold(strings.TrimSpace(o.wire), "all") {
		return capturebench.AvailableWires(), nil
	}
	wire, err := capturebench.ParseWire(o.wire)
	if err != nil {
		return nil, errors.New(translate.T("cli.benchmark.capture.invalid-wire", map[string]any{
			"Value": o.wire,
			"Err":   err,
		}))
	}
	return []capturebench.WireKind{wire}, nil
}

// levels 展开流量档位：all 取全部档位，否则按名称解析。
func (o benchmarkCaptureOptions) levels() ([]capturebench.FlowLevel, error) {
	if strings.EqualFold(strings.TrimSpace(o.level), "all") {
		return capturebench.FlowLevels(), nil
	}
	level, err := capturebench.ParseFlowLevel(o.level)
	if err != nil {
		return nil, errors.New(translate.T("cli.benchmark.capture.invalid-level", map[string]any{
			"Value": o.level,
			"Err":   err,
		}))
	}
	return []capturebench.FlowLevel{level}, nil
}

// modes 展开抓取口径：copy / raw / both。
func (o benchmarkCaptureOptions) modes() ([]capturebench.CaptureMode, error) {
	switch strings.ToLower(strings.TrimSpace(o.mode)) {
	case "copy":
		return []capturebench.CaptureMode{capturebench.CaptureCopy}, nil
	case "raw":
		return []capturebench.CaptureMode{capturebench.CaptureRaw}, nil
	case "both":
		return []capturebench.CaptureMode{capturebench.CaptureCopy, capturebench.CaptureRaw}, nil
	default:
		return nil, errors.New(translate.T("cli.benchmark.capture.invalid-mode", map[string]any{
			"Value": o.mode,
		}))
	}
}

// printBenchmarkCaptureTable 输出成功用例的汇总表；全部跳过时不打印表。
func printBenchmarkCaptureTable(outcomes []capturebench.Outcome) {
	data := [][]string{{
		translate.T("cli.bench.col-name", nil),
		translate.T("cli.bench.col-sent", nil),
		translate.T("cli.bench.col-captured", nil),
		translate.T("cli.bench.col-lost", nil),
		translate.T("cli.bench.col-loss-rate", nil),
		translate.T("cli.bench.col-pps", nil),
		translate.T("cli.bench.col-bps", nil),
		translate.T("cli.bench.col-duration", nil),
	}}
	for _, out := range outcomes {
		if out.Status != capturebench.StatusOK {
			continue
		}
		data = append(data, []string{
			out.Name,
			strconv.Itoa(out.SentCount),
			strconv.Itoa(out.CapturedCount),
			strconv.Itoa(out.LostCount),
			strconv.FormatFloat(out.LossRate, 'f', 2, 64) + "%",
			capturebench.FormatRate(out.PPS),
			capturebench.FormatRate(out.BPS),
			formatDuration(out.Duration),
		})
	}
	if len(data) == 1 {
		return
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// capturePrepareProgress 把准备阶段的字节回调渲染为按文件切换的进度条。
type capturePrepareProgress struct {
	// file 当前进度条对应的文件名
	file string
	// bar 当前文件的进度条
	bar *benchmarkBytesProgress
}

// update 处理准备进度回调：文件切换时重建进度条。
func (p *capturePrepareProgress) update(file string, done, total int64) {
	if p.file != file {
		p.stop()
		p.file = file
		p.bar = newBenchmarkBytesProgress(translate.T("cli.benchmark.capture.prepare-file", map[string]any{"File": file}))
	}
	if p.bar != nil {
		p.bar.update(done, total)
	}
}

// stop 停止当前进度条（幂等）。
func (p *capturePrepareProgress) stop() {
	if p.bar == nil {
		return
	}
	p.bar.stop()
	p.bar = nil
}

func init() {
	flags := benchmarkCaptureCmd.Flags()
	flags.String("wire", "all", "flag.benchmark.capture.wire")
	flags.String("level", "all", "flag.benchmark.capture.level")
	flags.String("mode", string(capturebench.CaptureCopy), "flag.benchmark.capture.mode")
	flags.Bool("slow", false, "flag.benchmark.capture.slow")
	flags.Duration("interval", time.Millisecond, "flag.benchmark.capture.interval")
	flags.String("nic-cap", "", "flag.benchmark.capture.nic-cap")
	flags.String("nic-send", "", "flag.benchmark.capture.nic-send")
	flags.String("data-dir", defaultCaptureDataDir, "flag.benchmark.capture.data-dir")
	flags.Bool("prepare", false, "flag.benchmark.capture.prepare")
	flags.Bool("prepare-only", false, "flag.benchmark.capture.prepare-only")
	flags.String("out", "", "flag.benchmark.capture.out")
	flags.Bool("baseline", false, "flag.benchmark.capture.baseline")
	flags.String("baseline-file", "", "flag.benchmark.capture.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.capture.no-baseline")
	flags.Bool("fail-on-skip", false, "flag.benchmark.capture.fail-on-skip")
	flags.Int("repeat", 1, "flag.benchmark.capture.repeat")
}
