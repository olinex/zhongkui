package recognizer

import (
	"context"
	"sync/atomic"
	"time"

	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// errEmptyTenant 表示学习窗口中出现无租户流量。
// 租户由采集入口与数据库约束保证非空，学习侧读到空租户说明数据规范被破坏；
// 该错误不可恢复，由学习流程直接 panic 暴露，避免静默跳过后形成长期盲区。
var errEmptyTenant = errors.New("apitree learn: transport without tenant")

// Learner 按小时批次学习 API 树。
// 一次学习完成：加载 head 快照树 → 追加该窗口内入库的 HTTP 流量 → 合并归纳 →
// 原子替换 head 并追加历史批次 → 刷新本实例快照 → 广播快照变更事件。
// Learner 只应由 etcd 选主成功的调度器实例调用，保证树数据单写。
type Learner struct {
	// core core 库（PostgreSQL），读写 API 树 head 快照（http_api_*_head）
	core *database.DB
	// raw raw 库（ClickHouse），读取 http_transports 并写入历史批次表 http_api_nodes / http_api_meta
	raw *database.DB
	// logger 日志记录器
	logger *logging.Logger
	// cfg 识别与学习配置
	cfg *Config
	// recognizer 本实例的识别器，学习完成后立即用新树刷新
	recognizer *Recognizer
	// client etcd 客户端，用于广播快照变更；nil 时跳过广播（由周期轮询兜底）
	client *etcd.EtcdClient
}

// NewLearner 创建 API 树学习器。
// core 为 head 快照所在库（PostgreSQL），raw 为流量与历史批次所在库（ClickHouse）。
func NewLearner(
	core, raw *database.DB,
	logger *logging.Logger,
	cfg *Config,
	recognizer *Recognizer,
	client *etcd.EtcdClient,
) *Learner {
	return &Learner{
		core:       core,
		raw:        raw,
		logger:     logger,
		cfg:        cfg,
		recognizer: recognizer,
		client:     client,
	}
}

// Learn 以 triggerAt 所在小时为目标批次执行一次学习。
// head 快照已推进到目标批次或更晚时直接跳过（幂等，可安全重试）。
//
// 树以 head 快照为唯一权威来源：直接加载 head，追加窗口内的流量，
// 合并归纳后原子替换 head；head 为空时从空树开始，不回放历史批次。
// 历史批次表只保留短期关联与审计用途，写入失败不影响本次学习结果。
func (l *Learner) Learn(ctx context.Context, triggerAt time.Time) error {
	target := apithttp.BatchOf(triggerAt)
	targetTime := apithttp.BatchTime(target)

	tree, headBatch, err := apithttp.LoadToTree(ctx, l.core, l.cfg.BatchSize)
	if err != nil {
		return err
	}
	if headBatch >= target {
		l.logger.Ctx(ctx).Debugf("apitree learn: head batch %d is not older than %d, skip", headBatch, target)
		return nil
	}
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
	// 历史批次表仅用于短期关联与审计，失败只告警，不回滚也不重试
	if appended > 0 {
		if err := l.dumpHistory(ctx, tree); err != nil {
			l.logger.Ctx(ctx).Warnf("apitree learn: dump history batch %d failed, err=%v", target, err)
		}
	}
	// 本实例立即切换到新树，其它实例依赖广播或兜底轮询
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

// appendWindow 读取 [from, to) 内入库的 HTTP 流量并追加到树中。
// 读取与追加通过通道解耦，内存占用与批次大小而非窗口流量总量相关；
// 无响应状态码的流量无法参与状态码层匹配，读取时直接跳过；
// 无租户流量属于不可恢复的数据规范破坏，返回 errEmptyTenant 并由调用方 panic。
func (l *Learner) appendWindow(ctx context.Context, tree *apithttp.Tree, from, to time.Time) (int64, error) {
	var appended int64
	transports := make(chan *apithttp.Transport, l.cfg.BatchSize)
	wg, ctx := errgroupx.WithContext(ctx)
	wg.GoNamed("load", func() error {
		defer close(transports)
		var rows []*network.HttpTransport
		err := l.raw.WithContext(ctx).
			Select(learnerQueryColumns).
			Where(
				"created_at >= ? AND created_at < ?",
				database.ToUTCDatetime64(from, 6),
				database.ToUTCDatetime64(to, 6),
			).
			Order("created_at ASC").
			FindInBatches(&rows, l.cfg.BatchSize, func(_ *database.DB, _ int) error {
				for _, row := range rows {
					if row.RspStatusCode == 0 {
						continue
					}
					if !TenantValid(row.Tenant) {
						return errors.Newf(
							"%w: created_at=%s host=%s",
							errEmptyTenant,
							row.CreatedAt.Format(time.RFC3339),
							row.Host,
						)
					}
					tran, err := ToTransport(row)
					if err != nil {
						l.logger.Ctx(ctx).Warnf("apitree learn: skip transport, err=%v", err)
						continue
					}
					select {
					case transports <- tran:
						atomic.AddInt64(&appended, 1)
					case <-ctx.Done():
						return nil
					}
				}
				return nil
			}).Error
		if err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
	wg.GoNamed("append", func() error {
		return tree.AppendTransports(transports, l.cfg.Similarity())
	})
	if err := wg.Wait(); err != nil {
		// 不在读取协程内 panic：协程 panic 无法被任务级 recover 捕获，会直接终止进程。
		// 把哨兵错误带回学习主协程再 panic，让任务失败并携带堆栈上报。
		if errors.Is(err, errEmptyTenant) {
			panic(err)
		}
		return 0, err
	}
	return appended, nil
}

// broadcast 广播快照变更事件，通知其它实例尽快加载新批次。
// 广播失败只记录告警：各实例仍可经周期兜底轮询对齐，学习结果不受影响。
func (l *Learner) broadcast(ctx context.Context, batch uint32) {
	if err := broadcastSnapshot(ctx, l.client, batch); err != nil {
		l.logger.Ctx(ctx).Warnf("apitree learn: broadcast snapshot change failed, batch=%d, err=%v", batch, err)
	}
}
