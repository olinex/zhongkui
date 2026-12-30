//go:build !linux

package capturecmd

import "github.com/spf13/cobra"

// newNicProbeCommand 在非 Linux 平台不注册 nic-probe 子命令。
func newNicProbeCommand() *cobra.Command {
	return nil
}
