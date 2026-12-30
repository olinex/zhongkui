//go:build linux

package capturecmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/cmd/cmdkit"
)

// newNicProbeCommand 创建 Linux 下可用的网卡与 XDP 探测子命令。
func newNicProbeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "nic-probe",
		Short: "cmd.capturecli.nic-probe.short",
		// nic-probe 只探测本机网卡，不依赖 config.toml 与运行依赖
		Annotations: map[string]string{
			cmdkit.AnnotationSkipInit: "",
		},
		Run: func(cmd *cobra.Command, args []string) {
			if os.Getuid() != 0 {
				fmt.Println("需要 sudo 运行")
				os.Exit(1)
			}

			fmt.Println("=== 物理有线网卡 ===")
			phys := wire.FindPhysicalEthernetNics()
			fmt.Printf("找到 %d 张:\n", len(phys))
			for _, nic := range phys {
				fmt.Printf("  - %s\n", nic)
			}

			fmt.Println("\n=== AF_XDP 探测 ===")
			for _, nic := range phys {
				ok := wire.ProbeAFXdpSupport(nic)
				fmt.Printf("  %s: AF_XDP = %v\n", nic, ok)
			}

			fmt.Println("\n=== 抓包后端可用矩阵 ===")
			for _, nic := range phys {
				fmt.Printf("  %s: %s\n", nic, wire.DescribeProbes(wire.ProbeBackends(nic)))
			}

			fmt.Println("\n=== FindXdpCapableNics(2) ===")
			nics := wire.FindXdpCapableNics(2)
			fmt.Printf("找到 %d 张 XDP 可用:\n", len(nics))
			for _, nic := range nics {
				fmt.Printf("  - %s\n", nic)
			}
		},
	}
}
