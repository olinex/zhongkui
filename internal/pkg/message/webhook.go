package message

import (
	// 标准库
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sync/atomic"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/egress"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// webhookHTTPClient Webhook 渠道使用的 HTTP 客户端。
// 默认由出网守卫按内置参数构造：Transport 在拨号阶段再次校验目标地址，使 Webhook 投递
// 无法被租户借道访问环回/内网/云元数据地址。连接池（MaxIdleConns/MaxIdleConnsPerHost/
// IdleConnTimeout）由标准库自动复用并在闲置超时后回收——即 webhook 渠道底层外部资源的
// 生命周期管理，由统一资源池之外的 net/http 运输层负责。webhook 通道自身无长期
// 服务端连接，因此不实现 resourcepool.Lifespan，按纯对象复用处理。
//
// 装配期可由 SetWebhookHTTPClient 用配置派生的客户端替换（超时策略随部署环境调整）；
// 用原子指针保证替换与并发投递之间无数据竞争。
var webhookHTTPClient atomic.Pointer[http.Client]

// SetWebhookHTTPClient 替换 Webhook 投递使用的出网客户端，供装配期按配置注入超时策略。
//
// 传 nil 表示恢复内置默认客户端，避免误配导致「没有客户端可用」。客户端必须带出网守卫
// （通常由 egress.NewClient 构造）：本包不做二次地址校验，守卫在客户端内是唯一拦截点。
//
// 参数:
//   - client: 由配置派生的出网客户端；nil 时恢复默认
func SetWebhookHTTPClient(client *http.Client) {
	if client == nil {
		webhookHTTPClient.Store(egress.NewClient(egress.DefaultConfig()))
		return
	}
	webhookHTTPClient.Store(client)
}

// webhookChannel Webhook 渠道实现：以 HTTP POST 将消息 JSON 投递到目标配置的 URL。
// 渠道级配置（notification_channels.config）当前为空对象 {}（Webhook 地址在目标级配置中）；
// 目标级配置（notification_targets.config）结构：
//
//	{"url": "https://example.com/hook", "headers": {"X-Token": "secret"}}
type webhookChannel struct{}

// WebhookChannelConfig Webhook 渠道级配置：当前为空对象（Webhook 地址在目标级配置中）。
// 反射产出空字段列表，供前端渲染空渠道级配置表单。
type WebhookChannelConfig struct{}

// WebhookTarget Webhook 目标级配置。
type WebhookTarget struct {
	// URL 接收 Webhook 的地址，必填且须为绝对 http/https 地址
	URL string `json:"url" binding:"required,httpUrl" form:"kind=string"`
	// Headers 附加请求头，可选
	Headers map[string]string `json:"headers" form:"kind=object"`
}

// Type 返回渠道类型键。
func (c *webhookChannel) Type() ChannelType { return TypeWebhook }

// Send 将消息以 JSON 形式 POST 到目标 Webhook URL。
// 2xx 视为成功；目标配置缺失 URL、非法 JSON 或非 2xx 响应均返回错误。
func (c *webhookChannel) Send(ctx context.Context, target *Target, msg *RenderedMessage) (string, error) {
	var cfg WebhookTarget
	if err := json.Unmarshal(target.Config, &cfg); err != nil {
		return "", errors.WithStack(err)
	}
	if err := validator.Check(&cfg); err != nil {
		return "", errors.WithStack(err)
	}
	// 目标 URL 由租户自行配置，必须在建立任何连接前做出网校验，否则本渠道即成为
	// 服务端 SSRF 入口（可被用来探测内网、读取云元数据）
	if err := egress.CheckURL(ctx, cfg.URL); err != nil {
		return "", err
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return "", errors.WithStack(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(payload))
	if err != nil {
		return "", errors.WithStack(err)
	}
	req.Header.Set(base.HdrContentType, base.MediaTypeJSON)
	for key, value := range cfg.Headers {
		req.Header.Set(key, value)
	}
	resp, err := webhookHTTPClient.Load().Do(req)
	if err != nil {
		return "", errors.WithStack(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		// 只保留状态码：该错误会作为 test-send 的业务错误详情回显给租户用户，
		// 拼接对端响应体会把内网服务的内容泄露出去
		return "", errors.Newf("webhook: unexpected status %d", resp.StatusCode)
	}
	// Webhook 渠道不提供消息 ID
	return "", nil
}

// init 注册 Webhook 渠道工厂并注册其配置结构体类型供表单元信息抽取；
// 渠道级配置暂不解析（空对象）。
func init() {
	webhookHTTPClient.Store(egress.NewClient(egress.DefaultConfig()))
	RegisterChannel(
		TypeWebhook,
		func(_ json.RawMessage) (Channel, error) {
			return &webhookChannel{}, nil
		},
		reflect.TypeFor[WebhookChannelConfig](),
		reflect.TypeFor[WebhookTarget](),
	)
}
