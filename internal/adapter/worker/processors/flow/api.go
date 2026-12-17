// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// apiStage 基于 API 识别引擎的 API 归属回填阶段。
// 位于 tagStage 之后、批量聚合之前，处理明文 HTTP 传输产物：*network.HttpTransport（h1）
// 与 *network.Http2Transport（h2c）。两者先经各自的适配函数转换为识别引擎的最小输入
// （协议分别固定为 http1 / http2），再由内存 API 树快照匹配 API，并把识别结果
// （API 路径模板、置信度、识别所依据的树批次）写入各自的 ApiMeta 字段，
// NetworkStack 等其余产物原样透传。
// 识别为尽力而为（best-effort）：识别失败仅记录告警日志并透传，
// 不中断流水线，避免 API 识别异常导致流量入库流程整体停止。
type apiStage struct {
	// recognizer API 识别器，nil 时跳过识别
	recognizer *recognizer.Recognizer
	// logger 流水线日志记录器
	logger *logging.Logger
}

// Process 实现 etl.Stage[any, any] 接口。
// 消费 tagStage 产出的 any 项，HTTP 传输回填 API 归属后写入 out，
// 其余类型透传，保持聚合产物类型不变。
// ctx 取消视为正常退出返回 nil（与 routerStage / tagStage 的干净退出语义一致）。
func (s *apiStage) Process(ctx context.Context, in <-chan any, out chan<- any) error {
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
				s.recognize(ctx, recognizer.HTTP1Input(transport), &transport.ApiMeta)
			case *network.Http2Transport:
				s.recognize(ctx, recognizer.HTTP2Input(transport), &transport.ApiMeta)
			}
			select {
			case out <- v:
			case <-ctx.Done():
				return nil
			}
		}
	}
}

// recognize 对接入方的 ApiMeta 字段执行 API 识别并回填。
// 识别失败时记录告警日志并保留原值，不中断流水线；
// 未识别时仅回填识别所依据的树批次，其余字段保持空值。
// 识别埋点只由 recognizer.Match 记录（识别器是本次受检单元的唯一埋点位置），本阶段不再重复计数。
func (s *apiStage) recognize(ctx context.Context, input recognizer.Input, meta *network.ApiMeta) {
	if s.recognizer == nil {
		return
	}
	result, err := s.recognizer.Match(input)
	if err != nil {
		s.logger.Ctx(ctx).Warnf("flow api recognize failed, protocol=%s, err=%v", input.Protocol, err)
		return
	}
	meta.ApiBatch = result.Batch
	if result.Api == "" {
		return
	}
	meta.ApiID = result.ApiID
	meta.Api = result.Api
	meta.ApiConfidence = result.Confidence
}
