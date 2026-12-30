// Package main 是 zhongkui 独立采集二进制入口：
// 仅包含 run capture 与 nic-probe（Linux），不包含管理端、worker、OTLP 接收端与数据库依赖。
package main

import "zhongkuisec.com/zhongkui/internal/cmd/capturecmd"

func main() {
	capturecmd.Execute()
}
