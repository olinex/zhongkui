package cmd

import "zhongkuisec.com/zhongkui/internal/cmd/cmdkit"

// helpCmd 显示任意命令的帮助信息（中英文本地化由 cmdkit 提供）
var helpCmd = cmdkit.NewHelpCommand()
