// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/domain/network/detectors"
	"zhongkuisec.com/zhongkui/internal/domain/network/tcp"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/distributed"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// ProcIpv4Tcp IPv4 TCP 处理器标识
	ProcIpv4Tcp = "ipv4-tcp"
	// ProcIpv6Tcp IPv6 TCP 处理器标识
	ProcIpv6Tcp = "ipv6-tcp"
)

// PacketProcessor 管理 TCP 流处理的完整生命周期。
// 包含分布式编排器，协调从 ClickHouse 轮询 → TCP 流重组 → 批量写入的完整流水线。
// 处理链由 etl.Pipeline 在 flowClusterHandler.Start 内部编排，
// 本结构仅负责与 runtime 生命周期（Start/Shutdown）适配。
type PacketProcessor[P tcp.TCPPacket] struct {
	// logger 流水线日志记录器。
	logger *logging.Logger
	// orch 分布式编排器，协调轮询、流重组与批量写入的完整流水线。
	orch *distributed.Orchestrator[*flowClusterHandler[P], P]
}

// Start 启动处理管道，阻塞直到 ctx 取消。
// 仅以 ctx 是否已取消判定关机：ctx 取消 happens-before 观察到的错误，
// 因此关机时这里的 err 必然伴随 ctx.Err() != nil；反之 ctx 仍存活时的取消属于真实故障，需照常上报。
func (p *PacketProcessor[P]) Start(ctx context.Context, name string) error {
	p.logger.Ctx(ctx).Infof("packet processor %s starting", name)
	if err := p.orch.Start(ctx); err != nil {
		if ctx.Err() != nil {
			p.logger.Ctx(ctx).Infof("packet processor %s stopped (context canceled)", name)
			return nil
		}
		p.logger.Ctx(ctx).Errorf("packet processor %s exited with error: %v", name, err)
		return errors.WithStack(err)
	}
	p.logger.Ctx(ctx).Infof("packet processor %s stopped", name)
	return nil
}

// Shutdown 优雅关闭处理器。
func (p *PacketProcessor[P]) Shutdown() {
	p.logger.Infof("packet processor shutting down")
	p.orch.Shutdown()
}

// NewIPv4PacketProcessorFactory 创建 IPv4 TCP 处理器工厂。
func NewIPv4PacketProcessorFactory(
	deps *handlerdeps.Deps,
) etl.ProcessorFactory {
	return func(ctx context.Context) (etl.Processor, error) {
		return NewPacketProcessor[*network.PacketIPv4TCP](ctx, deps, ProcIpv4Tcp)
	}
}

// NewIPv6PacketProcessorFactory 创建 IPv6 TCP 处理器工厂。
func NewIPv6PacketProcessorFactory(
	deps *handlerdeps.Deps,
) etl.ProcessorFactory {
	return func(ctx context.Context) (etl.Processor, error) {
		return NewPacketProcessor[*network.PacketIPv6TCP](ctx, deps, ProcIpv6Tcp)
	}
}

// NewPacketProcessor 创建 TCP 流处理器。
// 组包层负责向已静态注册的探测器注入 S3 客户端：探测器注册静态唯一地发生在 detectors 包的 init 中，
// 此处只注入依赖、不注册也不替换探测器实例，重复注入无副作用（幂等）。
func NewPacketProcessor[P tcp.TCPPacket](
	ctx context.Context,
	deps *handlerdeps.Deps,
	name string,
) (etl.Processor, error) {
	if err := detectors.InjectObjectClients(deps.S3); err != nil {
		return nil, errors.WithStack(err)
	}
	param, err := etl.GetProcParam[Param](ctx)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	clusterCfg := &distributed.ClusterConfig{
		VNodeCount:   param.VNodeCount,
		ChanSize:     param.BatchSize,
		PollInterval: param.PollInterval,
		PollOffset:   param.PollOffset,
		SaveInterval: param.SaveInterval,
		ReplayWindow: param.ReplayWindow,
	}
	handler := newFlowClusterHandler[P](
		deps.RawDB,
		deps.PipelineLogger,
		param,
		deps.TagEngine,
		deps.ApiRecognizer,
	)
	return &PacketProcessor[P]{
		logger: deps.PipelineLogger,
		orch: distributed.NewOrchestrator(
			deps.Etcd,
			deps.PipelineLogger,
			clusterCfg,
			handler,
			name,
		),
	}, nil
}
