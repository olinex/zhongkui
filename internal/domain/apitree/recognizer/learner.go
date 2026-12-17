package recognizer

import (
	"context"
	"sync/atomic"
	"time"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// windowSource 是学习窗口的流量来源：按 created_at 窗口读取某一协议落库的流量样本。
// 学习流程在同一个窗口内依次消费全部来源，使 h1 与 h2 进入同一棵 API 树。
type windowSource interface {
	// protocol 返回来源对应的协议标识（http1 / http2），用于日志定位
	protocol() models.Protocol
	// appendWindow 读取 [from, to) 内入库的流量并逐条提交给 emit，返回提交条数；
	// 读取或转换错误原样返回。
	appendWindow(
		ctx context.Context, l *Learner, from, to time.Time, emit func(*apithttp.Transport) error,
	) (int64, error)
}

// Learner 按小时批次学习 API 树。
// 一次学习完成：加载 head 快照树 → 依次追加该窗口内的
// HTTP/1.x 与 HTTP/2 流量 → 合并归纳 → 原子替换 head 并追加历史批次 →
// 刷新本实例快照 → 经统一配置变更总线发布快照变更信号。
// Learner 只应由 etcd 选主成功的调度器实例调用，保证树数据单写。
type Learner struct {
	// core core 库（PostgreSQL），读写 API 树 head 快照（http_api_*_head）
	core *database.DB
	// raw raw 库（ClickHouse），读取 http_transports / http2_transports 并写入历史批次表
	// http_api_nodes / http_api_meta
	raw *database.DB
	// logger 日志记录器
	logger *logging.Logger
	// cfg 识别与学习配置
	cfg *Config
	// recognizer 本实例的识别器，学习完成后立即用新树刷新
	recognizer *Recognizer
	// bus 统一配置变更总线，用于发布快照变更信号；nil 时跳过发布（由周期兜底收敛）
	bus *hotsync.Bus
}

// NewLearner 创建 API 树学习器。
// core 为 head 快照所在库（PostgreSQL），raw 为流量与历史批次所在库（ClickHouse）；
// bus 为统一配置变更总线，学习完成后经其发布 apitree 变更信号。
func NewLearner(
	core, raw *database.DB,
	logger *logging.Logger,
	cfg *Config,
	recognizer *Recognizer,
	bus *hotsync.Bus,
) *Learner {
	return &Learner{
		core:       core,
		raw:        raw,
		logger:     logger,
		cfg:        cfg,
		recognizer: recognizer,
		bus:        bus,
	}
}

// Learn 以 triggerAt 所在小时为目标批次执行一次学习。
// head 快照已推进到目标批次或更晚时直接跳过（幂等，可安全重试）。
//
// 树以 head 快照为唯一权威来源：直接加载 head 并在此基础上继续学习，head 为空时从空树开始，
// 不回放历史批次；追加窗口内的流量、合并归纳后原子替换 head。
// 历史批次表只保留短期关联与审计用途，写入失败不影响本次学习结果。
// 学习不是受检单元（不记 evaluations / 耗时），只记录快照健康度：批次滞后量、
// 快照覆盖的 API 元信息数量与匹配器当前相似度阈值。
func (l *Learner) Learn(ctx context.Context, triggerAt time.Time) (err error) {
	target := apithttp.BatchOf(triggerAt)
	targetTime := apithttp.BatchTime(target)
	ev := metrics.APIEvent{Event: metrics.Event{Domain: models.IdentificationDomainAPI, Stage: metrics.StageLearn}, APIBatch: int64(target)}
	metrics.APISimilarityThreshold(ctx, ev, l.cfg.ConfidenceThreshold)

	tree, headBatch, err := apithttp.LoadToTree(ctx, l.core, l.cfg.BatchSize)
	if err != nil {
		return err
	}
	if headBatch >= target {
		l.logger.Ctx(ctx).Debugf("apitree learn: head batch %d is not older than %d, skip", headBatch, target)
		return nil
	}
	metrics.APILag(ctx, ev, int64(target)-int64(headBatch))
	hasSource := tree != nil
	if !hasSource {
		tree = apithttp.NewTree(targetTime)
	}
	// 本次学习必须落到目标批次：加载得到的树批次为源批次，此处强制改写
	tree.SetBatch(targetTime)

	// 学习窗口取「源批次起点, 目标批次起点)」，无源批次时回退为最近一小时；
	// 长时间停机后补齐窗口收敛到 ClearTimeout：更早的节点在树内也会被过期清理，
	// 同时避免单次任务扫描数天甚至数周流量导致超时。
	from := targetTime.Add(-time.Hour)
	if hasSource {
		from = apithttp.BatchTime(headBatch)
	}
	if earliest := targetTime.Add(-l.cfg.ClearTimeout); from.Before(earliest) {
		from = earliest
	}
	appended, err := l.appendWindow(ctx, tree, from, targetTime)
	if err != nil {
		return err
	}
	// 追加结束后立即归并一次，保证导出的节点携带最新聚类特征（匹配依赖这些特征）
	if err := tree.Merge(l.cfg.Similarity()); err != nil {
		return err
	}
	// head 是权威副本：先原子替换 head，保证任何时候都不会丢失整棵树
	nodes, metas, err := tree.DumpHead(ctx, l.core, l.cfg.BatchSize)
	if err != nil {
		return err
	}
	// 快照覆盖的 API 元信息数量：学习者本轮落库的元信息条数
	metrics.APISnapshotMetaCount(ctx, ev, int64(metas))
	// 历史批次表仅用于短期关联与审计，失败只告警，不回滚也不重试
	if appended > 0 {
		if err := l.dumpHistory(ctx, tree); err != nil {
			l.logger.Ctx(ctx).Warnf("apitree learn: dump history batch %d failed, err=%v", target, err)
		}
	}
	// 本实例立即切换到新树，其它实例依赖变更信号或周期兜底
	l.recognizer.Replace(&Snapshot{Tree: tree, Batch: target})
	l.broadcast(ctx, target)
	l.logger.Ctx(ctx).Infof(
		"apitree learn: batch %d done, hasSource=%t head=%d transports=%d nodes=%d metas=%d from=%s",
		target, hasSource, headBatch, appended, nodes, metas, from.Format(time.RFC3339),
	)
	return nil
}

// dumpHistory 把当前树写入历史批次表，供短期关联与审计使用。
// 历史批次表位于 raw 库（ClickHouse），由分区 TTL 在 24 小时后删除，不是树的权威副本。
func (l *Learner) dumpHistory(ctx context.Context, tree *apithttp.Tree) error {
	if _, err := tree.DumpApiNode(ctx, l.raw, l.cfg.BatchSize); err != nil {
		return err
	}
	if _, err := tree.DumpApiMeta(ctx, l.raw, l.cfg.BatchSize); err != nil {
		return err
	}
	return nil
}

// appendWindow 读取 [from, to) 内入库的流量并追加到树中。
// 取数按来源解耦：h1（http_transports）与 h2（http2_transports）各自实现 windowSource，
// 在同一窗口内依次消费，使两种协议归纳进同一棵 API 树（协议节点天然隔离两个来源）；
// 读取与追加通过通道解耦，内存占用与批次大小而非窗口流量总量相关；
// 无响应状态码的流量无法参与状态码层匹配，读取时直接跳过。
func (l *Learner) appendWindow(ctx context.Context, tree *apithttp.Tree, from, to time.Time) (int64, error) {
	var appended int64
	transports := make(chan *apithttp.Transport, l.cfg.BatchSize)
	wg, ctx := errgroupx.WithContext(ctx)
	wg.GoNamed("load", func() error {
		defer close(transports)
		// emit 把一条转换完成的流量提交给追加协程，ctx 取消时安静退出
		emit := func(tran *apithttp.Transport) error {
			select {
			case transports <- tran:
				atomic.AddInt64(&appended, 1)
			case <-ctx.Done():
			}
			return nil
		}
		for _, source := range learnerWindowSources() {
			loaded, err := source.appendWindow(ctx, l, from, to, emit)
			if err != nil {
				return err
			}
			l.logger.Ctx(ctx).Debugf(
				"apitree learn: window source %s loaded %d transports", source.protocol(), loaded,
			)
		}
		return nil
	})
	wg.GoNamed("append", func() error {
		return tree.AppendTransports(transports, l.cfg.Similarity())
	})
	if err := wg.Wait(); err != nil {
		return 0, err
	}
	return appended, nil
}

// learnerHttp2QueryColumns 是 h2 学习窗口查询的列：匹配与建树所需的基础字段。
// h2 的头/尾是整块加密的有序 JSON 列，读库后无法派生出与匹配侧一致的头名集合，
// 故两侧一致地不让头名参与 h2 的建树特征，此处不读取这些列。
var learnerHttp2QueryColumns = []string{
	"tenant", "method", "scheme", "authority", "path", "queries",
	"rsp_status_code", "timestamp", "created_at",
}

// http1WindowSource 从 http_transports 读取 HTTP/1.x 流量样本。
type http1WindowSource struct{}

// protocol 返回 h1 的协议标识。
func (http1WindowSource) protocol() models.Protocol { return models.ProtocolHTTP1 }

// appendWindow 读取 [from, to) 内的 h1 流量并转换为树输入。
func (http1WindowSource) appendWindow(
	ctx context.Context, l *Learner, from, to time.Time, emit func(*apithttp.Transport) error,
) (int64, error) {
	return readWindowRows(ctx, l, learnerQueryColumns, from, to,
		func(row *network.HttpTransport) (*apithttp.Transport, error) {
			if row.RspStatusCode == 0 {
				return nil, nil
			}
			tran, err := ToTransport(HTTP1Input(row))
			if err != nil {
				l.logger.Ctx(ctx).Warnf("apitree learn: skip http1 transport, err=%v", err)
				return nil, nil
			}
			return tran, nil
		}, emit)
}

// http2WindowSource 从 http2_transports 读取明文 HTTP/2 流量样本。
type http2WindowSource struct{}

// protocol 返回 h2 的协议标识。
func (http2WindowSource) protocol() models.Protocol { return models.ProtocolHTTP2 }

// appendWindow 读取 [from, to) 内的 h2 流量并转换为树输入。
// 语义与 h1 完全一致，差异仅在取数列与模型（:authority 等价于 h1 的 Host）。
func (http2WindowSource) appendWindow(
	ctx context.Context, l *Learner, from, to time.Time, emit func(*apithttp.Transport) error,
) (int64, error) {
	return readWindowRows(ctx, l, learnerHttp2QueryColumns, from, to,
		func(row *network.Http2Transport) (*apithttp.Transport, error) {
			if row.RspStatusCode == 0 {
				return nil, nil
			}
			tran, err := ToTransport(HTTP2Input(row))
			if err != nil {
				l.logger.Ctx(ctx).Warnf("apitree learn: skip http2 transport, err=%v", err)
				return nil, nil
			}
			return tran, nil
		}, emit)
}

// learnerWindowSources 返回一个学习窗口要依次消费的流量来源。
// 顺序固定为 h1 → h2，保证同一窗口的学习结果与来源遍历顺序无关（协议层已隔离两者）。
func learnerWindowSources() []windowSource {
	return []windowSource{http1WindowSource{}, http2WindowSource{}}
}

// readWindowRows 按 created_at 窗口分批读取模型 T 对应的表，逐行经 convert 转换为树输入后提交。
// convert 返回 nil 表示该行不参与建树（如无响应状态码或转换失败）；emit 返回的错误直接中断读取。
// 泛型让 h1 / h2 两个来源复用同一套分批读取、排序与错误包装逻辑。
func readWindowRows[T any](
	ctx context.Context,
	l *Learner,
	columns []string,
	from, to time.Time,
	convert func(*T) (*apithttp.Transport, error),
	emit func(*apithttp.Transport) error,
) (int64, error) {
	var total int64
	var rows []*T
	err := l.raw.WithContext(ctx).
		Select(columns).
		Where(
			"created_at >= ? AND created_at < ?",
			database.ToUTCDatetime64(from, 6),
			database.ToUTCDatetime64(to, 6),
		).
		Order("created_at ASC").
		FindInBatches(&rows, l.cfg.BatchSize, func(_ *database.DB, _ int) error {
			for _, row := range rows {
				tran, err := convert(row)
				if err != nil {
					return err
				}
				if tran == nil {
					continue
				}
				if err := emit(tran); err != nil {
					return err
				}
				atomic.AddInt64(&total, 1)
			}
			return nil
		}).Error
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return total, nil
}

// broadcast 经统一配置变更总线发布快照变更信号，通知其它实例尽快加载新批次。
// 未注入总线（离线进程）时跳过；发布失败只记录告警：各实例仍可经周期兜底对齐，
// 学习结果不受影响。
func (l *Learner) broadcast(ctx context.Context, batch uint32) {
	if l.bus == nil {
		return
	}
	// 平台级变更（API 树快照全局重建），租户留空
	if err := l.bus.Publish(ctx, hotsync.ScopeAPITree, "", ChangeKey(batch), "apitree-learn"); err != nil {
		l.logger.Ctx(ctx).Warnf("apitree learn: publish snapshot change failed, batch=%d, err=%v", batch, err)
	}
}
