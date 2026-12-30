// Package capturecmd 构建独立采集二进制 zki-capture 的命令树：
// 仅暴露 run capture、nic-probe（Linux）、version 与 help。
package capturecmd

import (
	"context"
	"os/signal"
	"syscall"
	"time"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"zhongkuisec.com/zhongkui/internal/app/captureapp"
	"zhongkuisec.com/zhongkui/internal/cmd/capturecli"
	"zhongkuisec.com/zhongkui/internal/cmd/cmdkit"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	_ "zhongkuisec.com/zhongkui/internal/pkg/validator"
)

const (
	// appCtxName 是采集运行依赖在 context 中存储的键名。
	appCtxName = "capture-app"
	// signalCtxName 是信号监听停止函数在 context 中存储的键名。
	signalCtxName = "capture-sig"
)

// NewRootCommand 构建 zki-capture 根命令并完成命令树本地化。
func NewRootCommand() *cobra.Command {
	root, helpCmd := buildRootCommand()
	cmdkit.LocalizeTree(root, helpCmd)
	return root
}

func buildRootCommand() (*cobra.Command, *cobra.Command) {
	helpCmd := cmdkit.NewHelpCommand()
	root := &cobra.Command{
		Use:           "zki-capture",
		Short:         "cmd.capturecli.short",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// help / version / nic-probe 不依赖配置文件与运行依赖
			if cmdkit.ShouldSkipInit(cmd) {
				return nil
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			ctx = context.WithValue(ctx, signalCtxName, stop)
			cmd.SetContext(ctx)

			app, err := captureapp.New(ctx, cmd)
			if err != nil {
				stop()
				return err
			}
			ctx = context.WithValue(ctx, appCtxName, app)
			cmd.SetContext(ctx)
			return nil
		},
		PersistentPostRunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if stop, ok := ctx.Value(signalCtxName).(context.CancelFunc); ok {
				stop()
			}
			if cmdkit.ShouldSkipInit(cmd) {
				return nil
			}
			app, ok := ctx.Value(appCtxName).(*captureapp.App)
			if !ok || app == nil {
				return nil
			}
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return app.Shutdown(shutdownCtx)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	// 独立采集二进制不提供默认 completion 命令，保持命令面最小
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetHelpCommand(helpCmd)
	root.PersistentFlags().StringP("config", "c", "", "flag.config")
	root.PersistentFlags().BoolP("help", "h", false, "flag.help")
	root.AddCommand(cmdkit.NewVersionCommand())

	runCmd := &cobra.Command{
		Use:   "run",
		Short: "cmd.run.short",
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	runCmd.AddCommand(capturecli.NewCaptureCommand(resolveCaptureDeps))
	root.AddCommand(runCmd)

	if probeCmd := newNicProbeCommand(); probeCmd != nil {
		root.AddCommand(probeCmd)
	}

	return root, helpCmd
}

// resolveCaptureDeps 从命令上下文解析独立装配的抓包依赖。
func resolveCaptureDeps(cmd *cobra.Command) (*capturecli.Deps, error) {
	app, ok := cmd.Context().Value(appCtxName).(*captureapp.App)
	if !ok || app == nil {
		return nil, errors.New("capture: runtime dependencies are not initialized")
	}
	return &capturecli.Deps{Viper: app.Viper, Client: app.Capture}, nil
}

// Execute 执行 zki-capture 根命令，失败时打印错误并以非零状态退出。
func Execute() {
	if base.Env.Debug {
		pterm.EnableDebugMessages()
		pterm.Debug.Println(translate.T("cli.base.pterm-debug", nil))
	}
	cmdkit.Execute(NewRootCommand())
}
