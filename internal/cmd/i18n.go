package cmd

import "zhongkuisec.com/zhongkui/internal/cmd/cmdkit"

// localizeCmdTree 将命令描述与标志说明本地化为 CLI 语言。
// 命令字段与标志 usage 存储的即翻译键本身（cmd.*/flag.*），
// 缺失项由命令树键完整性测试（TestCommandTreeKeysComplete）兜底暴露。
func localizeCmdTree() {
	// help 命令由 SetHelpCommand 注册（Execute 阶段才挂载到命令树），需单独本地化
	cmdkit.LocalizeTree(RootCmd, helpCmd)
}
