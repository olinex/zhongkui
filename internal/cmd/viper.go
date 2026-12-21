// 本文件提供跳过依赖注入的命令共用的轻量 viper 读取通道：只绑定命令自身 flag、
// 不读取配置文件，使 bootstrap 类命令无需 config.toml 即可运行，同时保留 ZKI_*
// 环境变量覆盖，与完整依赖注入链路中的 viper 保持同一取值优先级。

package cmd

import (
	// 标准库
	"strings"

	// 第三方
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// newFlagViper 为跳过依赖注入的命令（标注 annotationSkipInjectorInit，或通过覆盖
// PersistentPreRunE 旁路注入的 bootstrap 命令）构造轻量 viper：只绑定命令 flag，
// 不读取配置文件，取值优先级为「显式 flag > ZKI_* 环境变量 > flag 默认值」。
// 环境变量键为 ZKI_ 前缀 + flag 名，其中 '.' 与 '-' 统一映射为 '_'（如 --data-dir →
// ZKI_DATA_DIR）。此类命令禁止直接调用 cmd.Flags().GetXxx，统一经本函数读取参数。
func newFlagViper(cmd *cobra.Command) (*viper.Viper, error) {
	v := viper.New()
	v.SetEnvPrefix(base.GlobalPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	v.AutomaticEnv()
	if err := v.BindPFlags(cmd.Flags()); err != nil {
		return nil, errors.Wrapf(err, "bind command flags")
	}
	return v, nil
}
