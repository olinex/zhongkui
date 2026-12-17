# 如何新增通知渠道与模板

> 状态：已校对
> 责任人：@olinex
> 依据：`internal/domain/notify/template.go`

扩展通知渠道类型并维护对应的多语言模板。

**适用角色**：研发、开源贡献者。普通使用者（运维/安全运营）只需按[教程第 6 章：接入告警渠道](../tutorials/06-alert-channel.md)配置已有渠道、目标与通知组，无需阅读本文。

本文件定义消息事件模板注册表（event template registry）。注册表仅声明每个事件 （Event）支持的模板键（Template）、渠道类型（Channels）与语言（Languages）等元数据， 不承载具体标题/正文内容——各语言默认模板标题/正文位于翻译包 i18n 键 `notify.{template}.title` / `notify.{template}.content`（见 internal/pkg/translate/locales）。 发送消息渲染时，若租户下无对应持久化模板行，回退到该 i18n 默认模板。

包内文件分工：template.go（事件模板注册表与元信息）、service.go（通知服务、渲染与发送去重）、 enum.go（把通知事件注册为枚举类 notificationEvent）。

本指南覆盖两类扩展：新增一种「渠道类型」（email / webhook 之外的传输方式），以及为事件 新增或维护「多语言模板」。

## 一、渠道类型：消息基座

渠道的类型与实现都在 internal/pkg/message（与 GORM/asynq 解耦）：

- 渠道类型键常量：message.TypeEmail / message.TypeWebhook（定义在 message 而非 models， 避免 import cycle）；
- 渠道契约 Channel：Type() string 与 `Send(ctx, *Target, *RenderedMessage) (string, error)`；
- 工厂注册表：message.RegisterChannel(typ, factory, channelConfigType, targetConfigType) ——同时注册渠道级/目标级配置结构体类型，供 /notification/channel/types 反射表单元信息；
- 统一发送入口：message.Pool.Send(ctx, typ, config, target, rendered) ——按「类型 + 规范化渠道级配置」维护独立连接池，复用底层连接、失效重建、闲置回收；
- 渠道类型枚举：message/enum.go 经 enum.RegisterSource("channelType", ...) 从 Types() 实时派生。

渠道级配置承载传输凭据（如 SMTP 账号密码），目标级配置承载具体接收者（如收件邮箱、Webhook URL），二者结构相互独立，见 webhook.go 的 WebhookChannelConfig / WebhookTarget。

## 二、分步清单：新增一个渠道

1. 在 internal/pkg/message/ 新增 `{type}.go`，定义渠道级配置结构体与目标级配置结构体 （字段带 json/binding/form 标签）。
2. 实现 Channel：Type() 返回新类型键；Send 解析 target.Config、校验并投递，失败返回非 nil 错误（触发任务重试）。
3. 在文件底部 init() 调用 `message.RegisterChannel(TypeXxx, factory, reflect.TypeFor[ChannelConfig](), reflect.TypeFor[TargetConfig]())`；重复键会 panic。
4. 新增渠道类型键常量（如 message.TypeDingTalk）。
5. 补 i18n：zh-Hans.toml / en.toml 各补 `[enum.channelType.{key}]`，否则 `internal/adapter/http/views/enum_i18n_test.go` 的 TestEnumClassesHaveBilingualLabels 失败。
6. 若渠道需长期连接（如 SMTP），按需实现 resourcepool 的 Lifespan；否则按纯对象复用 （HTTP 类渠道的连接复用在 net/http Transport 层完成，见 webhook.go）。
7. 验证：go test ./internal/pkg/message/... ；POST /api/v1/notification/channel/types 应出现新类型及其配置 schema。

## 三、事件模板注册表

事件模板注册表定义在 notify/template.go（唯一事实来源）：

```
var eventTemplateSpecs = map[string]EventTemplateSpec{
	core.EventTypeTagEventRecord: {
		Template:  TemplateTagEventAlert,
		Channels:  []string{"*"},
		Languages: []base.Language{base.LangSimplifiedChinese, base.LangEnglish},
		SampleParams: map[string]any{ /* 样例渲染参数，键为大驼峰占位符名 */ },
	},
}
```

注册表只声明元数据（模板键、支持的渠道、语言、样例参数），不承载标题/正文。相关读取接口： TemplateSpecs / EventSpecOf / TemplateSpecOf / SupportedChannels / SupportedLanguages / EventFields / EventSampleParams / RenderDefaultMessage。

## 四、分步清单：新增一个事件模板

1. 在 template.go 的模板键常量区新增 TemplateXxx 常量，并在 eventTemplateSpecs 中为该事件 （core.EventType*）登记规格：Template / Channels / Languages / SampleParams。

2. 在 locales 的 zh-Hans.toml 与 en.toml 中新增：

  `[notify.{template}.title]` `other = "标题模板"` `[notify.{template}.content]` `other = "正文模板（大段正文可用 @notify/xxx.{lang}.txt 外置引用）"`

  占位符用 <code v-pre>{{.Key}}</code>（大驼峰，与 SampleParams 的键一致）。

3. 若该事件同时是枚举类 notificationEvent 的一部分：notify/enum.go 经 enum.RegisterSource 从 TemplateSpecs() 实时派生，无需另加代码；但需补 `enum.notificationEvent.{event}` 中英 label。

4. 验证：go test ./internal/domain/notify/... ；通知模板事件元信息接口 POST /api/v1/notification/template/events/meta 可见新事件，可用样例参数试跑预览。

## 五、渲染流程与语法约定

Service.renderMessage 按目标语言与渠道类型渲染消息：

1. 以 msg.Template 查注册表（TemplateSpecOf），命中得事件与规格；
2. 先按 (租户, 事件, 渠道, 语言) 解析持久化模板行（resolveTemplate：渠道/语言的精确 匹配优先于 "*" 通配），命中则用其 Title/Content；
3. 无持久化行时回退 i18n 默认模板（renderI18nDefault，键 `notify.{template}.title/.content`）。

两者都不可用则报错，由 sendOne 记录失败。

模板语法为 Go text/template，占位符写作 <code v-pre>{{.X}}</code>。定界符约定见 AGENTS.md：go-i18n 数据占位 统一用 [[.X]]，而 notify.* 模板正文用 <code v-pre>{{ }}</code>（其源串不含 [[，go-i18n 原样透出后再渲染）。 模板内可调用 renderFuncs 注入的函数：T "i18n键"、TenumKey "类名" "key"、 TenumValue "类名" "value"（枚举 label 经 `enum.{类名}.{key}` 翻译）。保存前可用 notify.ValidateTemplateSyntax 做语法校验。

## 六、去重与抑制（发送记录）

Service 以 `notification_records` 的唯一索引 (`event_type`, `event_id`, `target_id`) 作为互斥锁：

- claim：INSERT ... ON CONFLICT DO NOTHING 抢占 status=pending 占位，仅占位成功者负责投递； status=success 直接跳过（幂等）；status=pending 且未超 claimLease(5m) 返回 ErrDeliveryPending 交还任务重试；超租约或 failed 则条件 UPDATE 回收槽位；
- finalize：投递后把占位更新为 success/failed 终态，失败透传错误触发重试。

通知组未绑定目标、目标或所属渠道禁用等场景静默跳过（不视为错误）。异步投递的 asynq 任务 notify:send:group（扇出为逐目标 notify:send:target）见 internal/adapter/worker/handlers/notify。

## 七、模板解析与持久化约定

持久化模板行 core.NotificationTemplate 以 (tenant_name, event, channel_type, language) 复合唯一，`channel_type` 与 `language` 支持 "*" 通配，`source` 区分内置默认（default）与 用户覆盖（override）。内置默认模板不物化落库：`notification_templates` 仅承载租户 维度的覆盖行，"恢复默认"即删除该事件行，渲染自动回退 i18n 默认。

`resolveTemplate` 的解析优先级由高到低：(事件, 渠道, 语言) → (事件, 渠道, "*") → (事件, "*", 语言) → (事件, "*", "*")；总分并列时优先精确渠道而非精确语言，仍平局按 模板行 ID 升序，保证确定性。

模板统一经 message.RenderTemplateWithFuncs 渲染，底层 text/template 开启 missingkey=zero： 模板引用而 params 缺失的键渲染为空/零值而非报错。i18n 键中不含语言（语言维度由各语言 文件承载），较长正文经 "@相对路径" 外置文件（如 locales/notify/*.txt）。
