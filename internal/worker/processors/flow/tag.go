// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/tagengine"
)

// tagStage 基于 tagengine 的标签识别数据处理阶段。
// 位于 routerStage 之后、批量聚合之前，处理明文 HTTP 传输产物：*network.HttpTransport（h1）
// 与 *network.Http2Transport（h2c）。两者按各自模型的类型键分别识别（规则库按 model 分组），
// 识别结果写入各自的 Tags 字段，NetworkStack 等其余产物原样透传。
// 该组合与 tag_rules 表的 model 分组约定对应，业务逻辑写死，不接受运行时配置。
// 标签识别为尽力而为（best-effort）：识别失败仅记录告警日志并透传，
// 不中断流水线，避免标签规则库异常导致抓包数据入库流程整体停止。
type tagStage struct {
	engine *tagengine.Engine
	logger *logging.Logger
}

// Process 实现 etl.Stage[any, any] 接口。
// 消费 routerStage 产出的 any 项，HTTP 传输打标签后写入 out，
// 其余类型透传，保持聚合产物类型不变。
// ctx 取消视为正常退出返回 nil（与 extract / routerStage 的干净退出语义一致），
// 避免流水线把关机误报为阶段错误。
func (s *tagStage) Process(ctx context.Context, in <-chan any, out chan<- any) error {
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
				s.recognize(ctx, transport)
			case *network.Http2Transport:
				s.recognizeHttp2(ctx, transport)
			}
			select {
			case out <- v:
			case <-ctx.Done():
				return nil
			}
		}
	}
}

// recognize 对单个 HttpTransport 执行标签识别并写入 Tags 字段。
// 识别失败时记录告警日志并保留原值，不中断流水线。
func (s *tagStage) recognize(ctx context.Context, transport *network.HttpTransport) {
	tags, err := s.engine.Recognize(ctx, transport)
	if err != nil {
		s.logger.Ctx(ctx).Warnf("flow tag recognize failed, err=%v", err)
		return
	}
	transport.Tags = tags
}

// recognizeHttp2 对单个 Http2Transport 执行标签识别并写入 Tags 字段。
// 语义与 recognize 完全一致：规则组按 h2 模型的类型键加载，
// 识别失败时记录告警日志并保留原值，不中断流水线。
func (s *tagStage) recognizeHttp2(ctx context.Context, transport *network.Http2Transport) {
	tags, err := s.engine.Recognize(ctx, transport)
	if err != nil {
		s.logger.Ctx(ctx).Warnf("flow h2 tag recognize failed, err=%v", err)
		return
	}
	transport.Tags = tags
}
