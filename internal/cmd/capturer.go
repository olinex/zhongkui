package cmd

import (
	"context"
	"time"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"zhongkuisec.com/zhongkui/internal/manager/views/admin"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/cliinput"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
	"zhongkuisec.com/zhongkui/internal/provider"
)

// capturerCreateInput 是 create capturer 的 CLI 入参。
// 命名空间在 HTTP 侧由 X-Namespace 中间件注入、不进入请求体，但 CLI 没有该中间件，
// 故在此显式声明：可由 --namespace 传入，未传时按 prompt 交互输入。
type capturerCreateInput struct {
	// Namespace 抓包器所属命名空间，必须是已存在的命名空间（外键约束）。
	Namespace string `viper:"namespace" prompt:"请输入命名空间" binding:"required,max=32"`
	admin.CapturerCreateIn
}

var createCapturerCmd = &cobra.Command{
	Use:   "capturer",
	Short: "cmd.create.capturer.short",
	Long:  "cmd.create.capturer.long",
	Run: func(cmd *cobra.Command, args []string) {
		_, i := cmdToolBox(cmd)
		_ = provider.MustInvokeKeyDerivation(i)
		v := provider.MustInvokeViper(i)

		timeout := v.GetDuration("timeout")

		var in capturerCreateInput
		if err := cliinput.Extract(v, validator.Validate, &in, ""); err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
		defer cancel()

		db := provider.MustInvokeCoreDatabase(i)
		client := provider.MustInvokeEtcdClient(i)

		// 命名空间不存在时写入会触发外键错误，这里先做存在性校验以给出可读提示
		var count int64
		if err := db.WithContext(ctx).Model(&core.Namespace{}).Where("name = ?", in.Namespace).Count(&count).Error; err != nil {
			pterm.Error.Println(translate.T("cli.capturer.create-failed", map[string]any{"Err": err}))
			return
		}
		if count == 0 {
			pterm.Error.Println(translate.T("cli.capturer.namespace-not-found", map[string]any{"Namespace": in.Namespace}))
			return
		}

		instance := core.Capturer{
			NamespaceName: in.Namespace,
			Name:          in.Name,
			Version:       in.Version,
		}

		if err := instance.CreateWithConfig(db.WithContext(ctx), client, in.Config.ToGRPC()); err != nil {
			pterm.Error.Println(translate.T("cli.capturer.create-failed", map[string]any{"Err": err}))
			return
		}

		pterm.Success.Println(translate.T("cli.capturer.created", map[string]any{"Namespace": in.Namespace, "Name": in.Name, "Version": in.Version}))
	},
}

func init() {
	flags := createCapturerCmd.Flags()
	flags.String("namespace", "", "flag.create.capturer.namespace")
	flags.String("name", "", "flag.create.capturer.name")
	flags.String("version", "", "flag.create.capturer.version")
	// CapturerConfig 抓包配置字段
	flags.String("device", "", "flag.create.capturer.device")
	flags.Uint32("snap-len", 0, "flag.create.capturer.snap-len")
	flags.Bool("promisc", false, "flag.create.capturer.promisc")
	flags.Int32("read-timeout", 0, "flag.create.capturer.read-timeout")
	flags.String("bpf-expr", "", "flag.create.capturer.bpf-expr")
	flags.Bool("enabled", false, "flag.create.capturer.enabled")
	// 元信息标志
	flags.Duration("timeout", time.Minute, "flag.create.capturer.timeout")
}
