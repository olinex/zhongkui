package notification

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/message"
)

// 编译期守卫：Out 与相关 In 结构体的渠道类型字段必须使用 message.ChannelType（枚举类 channelType），
// 任一字段回退为基础类型（如 string）都会使本文件编译失败。
var (
	_ message.ChannelType = NotificationTemplateItemOut{}.ChannelType
	_ message.ChannelType = NotificationTemplateRenderTestOut{}.ChannelType
	_ message.ChannelType = NotificationTemplateDryRunOut{}.ChannelType
	_ message.ChannelType = NotificationTemplateCreateIn{}.ChannelType
	_ message.ChannelType = NotificationTemplateRenderTestIn{}.ChannelType
	_ message.ChannelType = NotificationTemplateDryRunIn{}.ChannelType
)
