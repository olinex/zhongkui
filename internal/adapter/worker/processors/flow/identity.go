// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// identityStage 基于 tagengine 的身份识别数据处理阶段。
// 位于 routerStage 之后、tagStage 之前，处理明文 HTTP 传输产物：*network.HttpTransport（h1）
// 与 *network.Http2Transport（h2c）。两者按各自模型的类型键分别加载身份规则组
// （tag_rules.kind 为 client_identity / user_identity），识别结果在本阶段完成取值校验后
// 写入记录内嵌的 IdentityMeta 字段，Tags / TagRules 等其余字段原样保留，
// NetworkStack 等非传输产物直接透传。
// 本阶段必须先于 tagStage：标签规则的输入文档取自记录结构体，只有身份识别完成后
// 标签规则才能读到 clientId / userId。
// 身份识别为尽力而为（best-effort）：识别失败或取值超长仅记录告警日志并按匿名落库，
// 不中断流水线，避免身份规则库异常导致抓包数据入库流程整体停止。
type identityStage struct {
	// engine 身份规则识别引擎（与 tagStage 共用同一实例，规则组缓存互通）
	engine *tagengine.Engine
	// logger 流水线日志记录器
	logger *logging.Logger
}

// Process 实现 etl.Stage[any, any] 接口。
// 消费 routerStage 产出的 any 项，HTTP 传输回填标识后写入 out，
// 其余类型透传，保持聚合产物类型不变。
// ctx 取消视为正常退出返回 nil（与 routerStage / tagStage 的干净退出语义一致），
// 避免流水线把关机误报为阶段错误。
func (s *identityStage) Process(ctx context.Context, in <-chan any, out chan<- any) error {
	defer close(out)
	for {
		select {
		case <-ctx.Done():
			return nil
		case v, ok := <-in:
			if !ok {
				return nil
			}
			switch transport := v.(type) {
			case *network.HttpTransport:
				transport.IdentityMeta = s.recognize(ctx, transport, models.TaggableModelKeyHttpTransport)
			case *network.Http2Transport:
				transport.IdentityMeta = s.recognize(ctx, transport, models.TaggableModelKeyHttp2Transport)
			}
			select {
			case out <- v:
			case <-ctx.Done():
				return nil
			}
		}
	}
}

// recognize 对单条传输记录执行身份识别，返回校验后的标识元数据。
// 求值出错时记录告警日志，但仍采用成功提取到的那一类取值（另一类为空串，按匿名处理）。
// 参数 model 仅用于告警日志定位目标模型（身份规则按模型分组加载）。
func (s *identityStage) recognize(ctx context.Context, target any, model models.TaggableModelKey) network.IdentityMeta {
	values, err := s.engine.RecognizeIdentities(ctx, target)
	if err != nil {
		s.logger.Ctx(ctx).Warnf("flow identity recognize failed, model=%s, err=%v", model, err)
	}
	return network.IdentityMeta{
		ClientID: s.identityValue(ctx, model, "clientId", values.ClientID),
		UserID:   s.identityValue(ctx, model, "userId", values.UserID),
	}
}

// identityValue 把身份规则的原始取值校验为本阶段可写入的标识取值：
// 空串（未命中）按匿名处理；超过 network.IdentityMaxLength 的取值记录告警后同样按匿名处理；
// 其余取值原样返回。标识的取值归一集中在本阶段（标识写入流量的唯一入口），
// 模型层只声明列约束、不做取值归一。
func (s *identityStage) identityValue(ctx context.Context, model models.TaggableModelKey, field, raw string) string {
	if raw == "" {
		return network.IdentityAnonymous
	}
	if len(raw) > network.IdentityMaxLength {
		s.logger.Ctx(ctx).Warnf("flow identity value too long, fallback to %s, model=%s, field=%s, length=%d, maxLength=%d",
			network.IdentityAnonymous, model, field, len(raw), network.IdentityMaxLength)
		return network.IdentityAnonymous
	}
	return raw
}
