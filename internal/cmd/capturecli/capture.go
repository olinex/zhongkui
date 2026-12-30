// Package capturecli 提供抓包运行命令的共享实现，供 zki 与独立二进制 zki-capture 复用。
package capturecli

import (
	"time"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/adapter/capture"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// Deps 是抓包命令运行所需的已解析依赖。
type Deps struct {
	// Viper 是当前进程的配置实例，用于读取统计输出等命令行覆盖项。
	Viper *viper.Viper
	// Client 是抓包客户端实例。
	Client *capture.CaptureClient
}

// Resolver 从已初始化的命令上下文解析抓包依赖。
type Resolver func(cmd *cobra.Command) (*Deps, error)

// NewCaptureCommand 创建 run capture 子命令。
// 运行逻辑与参数在 zki 与 zki-capture 之间共享，保证行为与翻译键一致。
func NewCaptureCommand(resolve Resolver) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capture",
		Short: "cmd.run.capture.short",
		RunE: func(cmd *cobra.Command, args []string) error {
			deps, err := resolve(cmd)
			if err != nil {
				return err
			}
			sessionID := serializer.NewHexUUIDv4()

			// 命令行调试统计：检查是否开启定时打印抓包指标到 stdout
			if sPrint := deps.Viper.GetBool("stats-print"); sPrint {
				sInterval := deps.Viper.GetDuration("stats-interval")
				deps.Client.EnableStats(sInterval)
				pterm.Debug.Println(translate.T("cli.run.capture-stats-enabled", map[string]any{"Interval": sInterval}))
			}

			if err := deps.Client.Run(cmd.Context(), sessionID); err != nil {
				// 致命错误（心跳超时、版本不一致）上抛给 Execute，以非零码退出，
				// 让编排层按重启策略重建采集进程与会话；其余错误沿用记录后正常退出，
				// 使 DI 关闭流程仍按 upload.shutdownGrace 收尾 outbox。
				if capture.IsFatal(err) {
					return err
				}
				pterm.Error.Println(err.Error())
				return nil
			}
			return nil
		},
	}
	cmd.Flags().Bool("stats-print", false, "flag.run.capture.stats-print")
	cmd.Flags().Duration("stats-interval", 5*time.Second, "flag.run.capture.stats-interval")
	return cmd
}
