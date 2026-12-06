// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// apiStage 基于 API 识别引擎的 API 归属回填阶段。
// 位于 tagStage 之后、批量聚合之前，仅处理 *network.HttpTransport：
// 用内存 API 树快照为流量匹配 API，并把识别结果（API 路径模板、置信度、
// 识别所依据的树批次）写入流量的 ApiMeta 字段，NetworkStack 等其余产物原样透传。
// 识别为尽力而为（best-effort）：识别失败仅记录告警日志并透传，
// 不中断流水线，避免 API 识别异常导致流量入库流程整体停止。
type apiStage struct {
	// recognizer API 识别器，nil 时跳过识别
	recognizer *recognizer.Recognizer
	// logger 流水线日志记录器
	logger *logging.Logger
}

// Process 实现 etl.Stage[any, any] 接口。
// 消费 tagStage 产出的 any 项，HttpTransport 回填 API 归属后写入 out，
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
			if transport, ok := v.(*network.HttpTransport); ok {
				s.recognize(ctx, transport)
			}
			select {
			case out <- v:
			case <-ctx.Done():
				return nil
			}
		}
	}
}

// recognize 对单条 HttpTransport 执行 API 识别并回填 ApiMeta 字段。
// 识别失败时记录告警日志并保留原值，不中断流水线；
// 未识别时仅回填识别所依据的树批次，其余字段保持空值。
func (s *apiStage) recognize(ctx context.Context, transport *network.HttpTransport) {
	if s.recognizer == nil {
		return
	}
	result, err := s.recognizer.Match(transport)
	if err != nil {
		s.logger.Ctx(ctx).Warnf("flow api recognize failed, err=%v", err)
		return
	}
	transport.ApiBatch = result.Batch
	if result.Api == "" {
		return
	}
	transport.ApiID = result.ApiID
	transport.Api = result.Api
	transport.ApiConfidence = result.Confidence
}
