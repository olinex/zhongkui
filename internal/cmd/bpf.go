package cmd

import (
	// 标准库
	"strings"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/samber/do/v2"
	"github.com/spf13/cobra"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// filterCapabilityRow 是能力矩阵的一行：能力名、支持状态与说明各对应一个 i18n 键。
type filterCapabilityRow struct {
	// capability 能力名称的翻译键。
	capability string
	// supported 支持状态的翻译键（是 / 否 / 视表达式）。
	supported string
	// detail 说明的翻译键。
	detail string
	// detailArgs 说明模板的参数；无参数时为 nil。
	detailArgs map[string]any
}

// describeBPFCmd 校验 BPF 过滤表达式能否在抓包后端执行；未给表达式时打印受支持范围。
//
// 表达式语义来自 pcap-filter：先由 libpcap 的 dead handle 编译成 cBPF
// （不打开网卡、不需要抓包权限），AF_PACKET 直接在以太网帧上执行该 cBPF，
// XDP 再把同一份 cBPF 翻译成 eBPF。命令因此可以离线回答「这条 BPF 过滤表达式
// 在我选的后端上能不能跑」，不必先启动采集再靠日志推断。
//
// 两种模式都以「能力 / 支持 / 说明」表格输出，避免长段落带来的阅读成本。
//
// 通过自带 PersistentPreRunE/PostRunE 旁路根命令的全局 eager 启动，
// 仅装配 command/viper/key-derivation/universal translator 的轻量注入器，
// 使命令在无配置文件、无数据库、无网卡的机器上也能运行。
var describeBPFCmd = &cobra.Command{
	Use:   "bpf",
	Short: "cmd.describe.bpf.short",
	Long:  "cmd.describe.bpf.long",
	// 旁路根命令 PersistentPreRunE 的全局 eager 启动。
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		return nil
	},
	// 旁路根命令 PersistentPostRunE：轻量注入器未落入 context，直接置空以避免空注入器断言 panic。
	PersistentPostRunE: func(cmd *cobra.Command, args []string) error {
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		// 轻量注入器只为让 translate.T 可用，不触碰任何外部依赖。
		i := do.New()
		provider.InjectCommand(i, cmd)
		provider.InjectViper(i)
		provider.InjectKeyDerivation(i)
		provider.InjectUniversalTranslator(ctx, i)
		_ = provider.MustInvokeUniversalTranslator(i)

		v, err := newFlagViper(cmd)
		if err != nil {
			return err
		}
		expr := strings.TrimSpace(v.GetString("expr"))
		if expr == "" {
			renderFilterCapabilityTable(usageCapabilityRows())
			return nil
		}

		report, err := wire.CheckFilter(expr)
		if err != nil {
			return err
		}
		pterm.Println(translate.T("cli.bpf.expr-title", map[string]any{"Expr": report.Expression}))
		renderFilterCapabilityTable(expressionCapabilityRows(report))
		return nil
	},
}

// usageCapabilityRows 返回「受支持范围与能力边界」矩阵，供不带 --expr 时展示。
func usageCapabilityRows() []filterCapabilityRow {
	return []filterCapabilityRow{
		{capability: "cli.bpf.cap-protocol", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-protocol"},
		{capability: "cli.bpf.cap-address", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-address"},
		{capability: "cli.bpf.cap-port", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-port"},
		{capability: "cli.bpf.cap-combine", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-combine"},
		{capability: "cli.bpf.cap-stateless", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-stateless"},
		{capability: "cli.bpf.cap-stateful", supported: "cli.bpf.supported-no", detail: "cli.bpf.detail-stateful"},
		{capability: "cli.bpf.cap-payload", supported: "cli.bpf.supported-no", detail: "cli.bpf.detail-payload"},
	}
}

// expressionCapabilityRows 依据校验结果组装「该表达式在各后端的能力」矩阵：
// 语法编译通过即代表 afpacket 与 libpcap 可执行，xdp 另看 eBPF 翻译是否成功。
func expressionCapabilityRows(report wire.FilterReport) []filterCapabilityRow {
	rows := []filterCapabilityRow{
		{
			capability: "cli.bpf.cap-syntax",
			supported:  "cli.bpf.supported-yes",
			detail:     "cli.bpf.detail-syntax",
			detailArgs: map[string]any{"Count": report.CBpfInstructions},
		},
		{capability: "cli.bpf.cap-afpacket", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-afpacket"},
		{capability: "cli.bpf.cap-libpcap", supported: "cli.bpf.supported-yes", detail: "cli.bpf.detail-libpcap"},
	}
	if report.XdpSupported {
		return append(rows, filterCapabilityRow{
			capability: "cli.bpf.cap-xdp",
			supported:  "cli.bpf.supported-yes",
			detail:     "cli.bpf.detail-xdp-ok",
			detailArgs: map[string]any{"Count": report.XdpInstructions},
		})
	}
	return append(rows, filterCapabilityRow{
		capability: "cli.bpf.cap-xdp",
		supported:  "cli.bpf.supported-no",
		detail:     "cli.bpf.detail-xdp-no",
		detailArgs: map[string]any{"Detail": report.Detail},
	})
}

// renderFilterCapabilityTable 把能力矩阵渲染为「能力 / 支持 / 说明」三列表格。
func renderFilterCapabilityTable(rows []filterCapabilityRow) {
	data := pterm.TableData{{
		translate.T("cli.bpf.col-capability", nil),
		translate.T("cli.bpf.col-supported", nil),
		translate.T("cli.bpf.col-detail", nil),
	}}
	for _, row := range rows {
		data = append(data, []string{
			translate.T(row.capability, nil),
			translate.T(row.supported, nil),
			translate.T(row.detail, row.detailArgs),
		})
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// init 注册 BPF 过滤表达式校验命令的局部参数。
func init() {
	describeBPFCmd.Flags().String("expr", "", "flag.describe.bpf.expr")
}
