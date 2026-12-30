// Package cmdkit 提供各 CLI 入口共用的命令树公共能力：
// 本地化 usage 模板、命令树翻译、help / version 命令与跳过依赖初始化的注解判定。
package cmdkit

import (
	"fmt"
	"os"
	"strings"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/pkg/version"
)

// AnnotationSkipInit 是 cobra.Command.Annotations 的键，标记该命令（含其父链）
// 不需要初始化依赖注入器或配置即可运行，例如 help / version / nic-probe。
const AnnotationSkipInit = "zhongkui/skip-injector-init"

// ShouldSkipInit 判断当前命令链是否标记了跳过依赖初始化。
// 沿 cmd.Parent() 向上查找，允许在父命令上统一标记。
func ShouldSkipInit(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if _, ok := c.Annotations[AnnotationSkipInit]; ok {
			return true
		}
	}
	return false
}

// zhUsageTemplate / enUsageTemplate 是本地化的 cobra usage 模板。
// 结构复刻 cobra v1.10.2 的 defaultUsageTemplate，仅本地化固定文案。
// 模板在渲染时才由 cobra 解析（见 cobra.SetUsageTemplate），
// 因此模板中的 Go 模板动作（如 .CommandPath）可正常执行。
const (
	zhUsageTemplate = `用法:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [命令]{{end}}{{if gt (len .Aliases) 0}}

别名:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

示例:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

可用命令:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

其他命令:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

标志:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

全局标志:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

更多帮助主题:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

使用 "{{.CommandPath}} [命令] --help" 查看命令的更多信息。{{end}}`

	enUsageTemplate = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Additional Commands:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global Flags:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

Additional help topics:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}`
)

// LocalizedUsageTemplate 返回本地化的 cobra usage 模板。
// 模板含 Go 模板动作（如 if .Runnable），渲染数据来自 cobra 的命令上下文，
// 无法经 go-i18n 预渲染（其模板上下文无 .Runnable/.CommandPath 等字段），
// 故此处直接按默认语言返回 Go 常量模板。
func LocalizedUsageTemplate() string {
	if base.DefaultLanguage.String() == "en" {
		return enUsageTemplate
	}
	return zhUsageTemplate
}

// LocalizeTree 遍历命令树，将命令描述与标志说明本地化为 CLI 语言。
// 命令字段（Short/Long/Example）与标志 usage 存储的即翻译键本身（cmd.*/flag.*），
// 直接以字段值作为 key 经 translate.T 解析；未命中翻译文件时返回 key 本身，
// 缺失项由各入口的命令树键完整性测试兜底暴露。
func LocalizeTree(root *cobra.Command, extras ...*cobra.Command) {
	usageTemplate := LocalizedUsageTemplate()
	root.SetUsageTemplate(usageTemplate)
	for _, extra := range extras {
		if extra != nil {
			extra.SetUsageTemplate(usageTemplate)
		}
	}

	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.Short = translate.T(c.Short, nil)
		c.Long = translate.T(c.Long, nil)
		c.Example = translate.T(c.Example, nil)

		translateFlags := func(fs *pflag.FlagSet) {
			fs.VisitAll(func(f *pflag.Flag) {
				f.Usage = translate.T(f.Usage, nil)
			})
		}
		translateFlags(c.LocalFlags())
		translateFlags(c.InheritedFlags())

		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	for _, extra := range extras {
		if extra != nil {
			walk(extra)
		}
	}
}

// NewHelpCommand 创建中文/英文本地化的 help 命令。
// 命令查找与补全逻辑复刻自 cobra 的 InitDefaultHelpCmd 实现。
func NewHelpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "cmd.help.short",
		Long:  "cmd.help.long",
		// help 只读取命令树与本地化文案，不依赖配置
		Annotations: map[string]string{
			AnnotationSkipInit: "",
		},
		ValidArgsFunction: func(c *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			var completions []cobra.Completion
			cmd, _, e := c.Root().Find(args)
			if e != nil {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			if cmd == nil {
				// 未指定路径时展示根命令的子命令
				cmd = c.Root()
			}
			for _, subCmd := range cmd.Commands() {
				if subCmd.IsAvailableCommand() && strings.HasPrefix(subCmd.Name(), toComplete) {
					completions = append(completions, cobra.CompletionWithDesc(subCmd.Name(), subCmd.Short))
				}
			}
			return completions, cobra.ShellCompDirectiveNoFileComp
		},
		Run: func(c *cobra.Command, args []string) {
			cmd, _, e := c.Root().Find(args)
			if cmd == nil || e != nil {
				// 未知主题的提示走 i18n，主题参数按 %#q 格式化为带引号的参数列表
				c.Printf("%s\n", translate.T("cli.help.unknown-topic", map[string]any{"Topic": fmt.Sprintf("%#q", args)}))
				cobra.CheckErr(c.Root().Usage())
			} else {
				cmd.InitDefaultHelpFlag()    // 确保 help 标志可见
				cmd.InitDefaultVersionFlag() // 确保 version 标志可见
				cobra.CheckErr(cmd.Help())
			}
		},
	}
}

// NewVersionCommand 创建读取编译期版本信息的 version 命令。
func NewVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "cmd.version.short",
		Long:  "cmd.version.long",
		// version 只读取编译期注入的版本信息，不依赖配置
		Annotations: map[string]string{
			AnnotationSkipInit: "",
		},
		Run: func(cmd *cobra.Command, args []string) {
			pterm.Println(version.PrintVersion())
		},
	}
}

// Execute 执行根命令，失败时打印错误并以非零状态退出。
func Execute(root *cobra.Command) {
	if err := root.Execute(); err != nil {
		pterm.Error.Println(err)
		os.Exit(1)
	}
}
