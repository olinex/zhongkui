package recognizer

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// etcd 键布局（均以 etcd.WithPrefix("apitree/") 为根）：
//
//	http/instances/<memberID>                     在线刷新实例注册（租约存活即在线）
//	http/snapshot/<batch>/lock                    批次刷新锁，同一时刻仅持锁者加载
//	http/snapshot/<batch>/refreshed/<memberID>    批次刷新完成标记
//
// 「快照已更新」事件由统一配置变更总线（internal/pkg/hotsync，scope=apitree）发布，key 为新批次号：
// 学习完成与演示数据注入都经该总线广播；周期兜底同样由总线的 ResyncEvery 承担（见 ResyncInterval），
// 本包只提供 Reconcile 收敛能力。
//
// snapshotPrefix 是 API 识别相关 etcd 键的根前缀。
// 声明为变量而非常量，便于测试整体替换为隔离前缀，避免与真实运行实例互相干扰。
var snapshotPrefix = "apitree/"

const (
	// instanceKeyPrefix 是在线刷新实例注册键的共同前缀
	instanceKeyPrefix = "http/instances/"
	// lockKeyFormat 是批次刷新锁键的格式
	lockKeyFormat = "http/snapshot/%d/lock"
	// refreshedKeyFormat 是批次刷新完成标记键的格式
	refreshedKeyFormat = "http/snapshot/%d/refreshed/%s"
	// refreshedPrefixFormat 是批次刷新完成标记的键前缀格式
	refreshedPrefixFormat = "http/snapshot/%d/refreshed/"
	// instanceTTLSeconds 是在线实例注册租约的存活秒数
	instanceTTLSeconds = 30
)

// snapshotRoot 返回快照相关 etcd 键的根前缀。
func snapshotRoot() string {
	return etcd.WithPrefix(snapshotPrefix)
}

// lockKey 返回指定批次的刷新锁键。
func lockKey(batch uint32) string {
	return snapshotRoot() + fmt.Sprintf(lockKeyFormat, batch)
}

// refreshedKey 返回指定批次、指定实例的刷新完成标记键。
func refreshedKey(batch uint32, memberID string) string {
	return snapshotRoot() + fmt.Sprintf(refreshedKeyFormat, batch, memberID)
}

// refreshedPrefix 返回指定批次刷新完成标记的键前缀。
func refreshedPrefix(batch uint32) string {
	return snapshotRoot() + fmt.Sprintf(refreshedPrefixFormat, batch)
}

// ChangeKey 返回 API 树快照域的精准收敛键，即新的批次号。
// 学习完成或演示数据重建 head 后，写路径以该键发布变更信号，
// 订阅端据此只加载指定批次，避免无谓的全量对齐。
func ChangeKey(batch uint32) string {
	return strconv.FormatUint(uint64(batch), 10)
}

// SnapshotRefresher 把数据库中的最新 API 树同步到本实例的内存快照。
//
// 触发路径有两条：统一配置变更总线的 apitree 事件（低延迟，key 为批次号）与
// 总线的周期兜底 Resync（事件丢失兜底）。为避免所有实例同时从数据库全量加载，
// 加载受分布式锁保护——同一时刻只有持锁实例执行加载；每个实例加载完成后写入完成标记，
// 全部在线实例完成标记齐备后锁才被移除。持锁实例崩溃时锁键随租约 TTL 自动失效，
// 等待方观察到删除事件后重新抢锁。
type SnapshotRefresher struct {
	// core core 库（PostgreSQL），加载 head 快照表
	core *database.DB
	// logger 日志记录器
	logger *logging.Logger
	// cfg 识别与快照同步配置
	cfg *Config
	// recognizer 被刷新的一方，加载完成后原子替换其快照
	recognizer *Recognizer
	// client etcd 客户端，项目强依赖 etcd，构造时必须非空
	client *etcd.EtcdClient
	// memberID 本实例唯一标识，用于实例注册与完成标记
	memberID string
	// mu 串行化本实例内的刷新流程（事件收敛与周期兜底可能同时触发）
	mu sync.Mutex
}

// NewSnapshotRefresher 创建快照刷新器。
// db 为 head 快照所在库（core 库，PostgreSQL）。
func NewSnapshotRefresher(
	db *database.DB,
	logger *logging.Logger,
	cfg *Config,
	recognizer *Recognizer,
	client *etcd.EtcdClient,
) *SnapshotRefresher {
	return &SnapshotRefresher{
		core:       db,
		logger:     logger,
		cfg:        cfg,
		recognizer: recognizer,
		client:     client,
		memberID:   newMemberID(),
	}
}

// newMemberID 生成实例标识：主机名 + 随机后缀，避免同机多进程冲突。
func newMemberID() string {
	suffix, err := crypto.GenerateRandomString(8)
	if err != nil {
		// 随机后缀失败不阻断启动，退化为纯主机名 + 纳秒时间戳
		return fmt.Sprintf("%s-%d", base.Hostname(), time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%s", base.Hostname(), suffix)
}

// Name 返回服务名称。
func (r *SnapshotRefresher) Name() string {
	return "apitree-snapshot-refresher"
}

// Start 阻塞运行快照同步，直到 ctx 取消。实现 runtime.Service 生命周期。
// 只负责在线实例注册与租约续约：注册后本实例计入批次刷新完成屏障的在线实例数，
// 进程退出（ctx 取消）时租约随之撤销，实例键与可能持有的锁键尽快失效。
// 快照收敛的触发统一由配置变更总线承担（事件 → Reconcile，周期兜底 → ResyncEvery）。
func (r *SnapshotRefresher) Start(ctx context.Context) error {
	leaseID, err := r.registerInstance(ctx)
	if err != nil {
		return err
	}
	defer r.revokeLease(leaseID)
	return r.keepAlive(ctx, leaseID)
}

// Shutdown 停止快照同步。实例租约已随 Start 返回而撤销，本方法不持有独立资源；
// 保留实现以满足 runtime.Service 生命周期契约。
func (r *SnapshotRefresher) Shutdown(context.Context) error {
	return nil
}

// Reconcile 收敛指定批次的本地快照，实现 hotsync.Reconciler。
// key 为空表示全量信号，对齐 head 的最新批次（refreshLatest）；
// key 为批次号时只加载该批次（refreshBatch，分布式锁与完成屏障保证同一时刻单实例加载）；
// 键无法解析时记录告警并回退全量对齐，保证任何异常信号都不会遗漏收敛。
func (r *SnapshotRefresher) Reconcile(ctx context.Context, key string) error {
	if key == "" {
		return r.refreshLatest(ctx)
	}
	batch, err := strconv.ParseUint(key, 10, 32)
	if err != nil {
		r.logger.Ctx(ctx).Warnf("apitree reconcile key %q unparsable, fallback to refresh latest: %v", key, err)
		return r.refreshLatest(ctx)
	}
	return r.refreshBatch(ctx, uint32(batch))
}

// ResyncInterval 返回快照域的周期兜底间隔，供入口以 hotsync.WithResyncEvery 覆盖
// 总线默认兜底周期：对齐成本（锁竞争 + 全量加载）由本域配置决定而非总线默认值。
func (r *SnapshotRefresher) ResyncInterval() time.Duration {
	return r.cfg.RefreshInterval
}

// registerInstance 以租约注册本实例，租约存活期间视为在线。
func (r *SnapshotRefresher) registerInstance(ctx context.Context) (clientv3.LeaseID, error) {
	lease, err := r.client.Grant(ctx, instanceTTLSeconds)
	if err != nil {
		return 0, errors.WithStack(err)
	}
	key := snapshotRoot() + instanceKeyPrefix + r.memberID
	if _, err := r.client.Put(ctx, key, base.Hostname(), clientv3.WithLease(lease.ID)); err != nil {
		return 0, errors.WithStack(err)
	}
	return lease.ID, nil
}

// keepAlive 续约实例租约，直到 ctx 取消。
func (r *SnapshotRefresher) keepAlive(ctx context.Context, leaseID clientv3.LeaseID) error {
	ch, err := r.client.KeepAlive(ctx, leaseID)
	if err != nil {
		return errors.WithStack(err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-ch:
			if !ok {
				return nil
			}
		}
	}
}

// revokeLease 撤销租约，使实例键与持锁键尽快失效（进程正常退出路径）。
func (r *SnapshotRefresher) revokeLease(leaseID clientv3.LeaseID) {
	if leaseID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.cfg.LockTTL)
	defer cancel()
	if _, err := r.client.Revoke(ctx, leaseID); err != nil {
		r.logger.Warnf("apitree snapshot refresher: revoke lease failed, err=%v", err)
	}
}

// refreshLatest 查询 head 快照的最新批次，必要时刷新快照。
func (r *SnapshotRefresher) refreshLatest(ctx context.Context) error {
	batch, has, err := apithttp.HeadBatch(ctx, r.core)
	if err != nil {
		return err
	}
	if !has {
		return nil
	}
	if current := r.recognizer.Current(); current != nil && current.Batch >= batch {
		return nil
	}
	return r.refreshBatch(ctx, batch)
}

// refreshBatch 把快照刷新到指定批次。
// 已加载到该批次或更新批次时直接返回；否则在分布式锁保护下加载，
// 并在全部在线实例完成后清理锁与完成标记。
// 刷新不是受检单元（不记 evaluations / 耗时），只记录快照健康度：
// 批次滞后量与匹配器当前相似度阈值。
func (r *SnapshotRefresher) refreshBatch(ctx context.Context, batch uint32) (err error) {
	ev := metrics.APIEvent{
		Event:    metrics.Event{Domain: models.IdentificationDomainAPI, Stage: metrics.StageRefresh},
		APIBatch: int64(batch),
	}
	metrics.APISimilarityThreshold(ctx, ev, r.cfg.ConfidenceThreshold)

	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.recognizer.Current()
	if current != nil && current.Batch >= batch {
		return nil
	}
	metrics.APILag(ctx, ev, batchLag(batch, current))

	r.waitJitter(ctx)
	locked, key, leaseID, err := r.acquireLock(ctx, batch)
	if err != nil {
		return err
	}
	if !locked {
		// 其它实例正在加载：等锁被移除后重试一次，避免并发全量查询
		if err := r.waitLockReleased(ctx, key); err != nil {
			return err
		}
		locked, key, leaseID, err = r.acquireLock(ctx, batch)
		if err != nil {
			return err
		}
		if !locked {
			return errors.Newf("apitree snapshot refresher: cannot acquire lock for batch %d", batch)
		}
	}
	loadCtx, stopKeepAlive := context.WithCancel(ctx)
	go func() {
		if err := r.keepAlive(loadCtx, leaseID); err != nil {
			r.logger.Warnf("apitree snapshot refresher: lock keepalive failed, err=%v", err)
		}
	}()
	err = r.load(ctx)
	stopKeepAlive()
	if err != nil {
		// 加载失败时立即释放锁，让其它实例重试
		r.deleteKeys(ctx, key)
		return err
	}
	if err := r.markRefreshed(ctx, batch); err != nil {
		r.logger.Ctx(ctx).Warnf("apitree snapshot refresher: mark refreshed failed, batch=%d, err=%v", batch, err)
	}
	r.finishBarrier(ctx, batch, key)
	return nil
}

// batchLag 计算目标批次相对已加载快照批次的滞后量；快照未加载或已领先时返回 0。
func batchLag(batch uint32, current *Snapshot) int64 {
	if current == nil || batch <= current.Batch {
		return 0
	}
	return int64(batch) - int64(current.Batch)
}

// load 从 head 快照表加载最新一份树并原子替换本实例快照。
// head 表只保存一份完整快照，直接读取即可；head 尚未建立时保持当前快照不变。
func (r *SnapshotRefresher) load(ctx context.Context) error {
	tree, batch, err := apithttp.LoadToTree(ctx, r.core, r.cfg.BatchSize)
	if err != nil {
		return err
	}
	if tree == nil {
		r.logger.Ctx(ctx).Debugf("apitree snapshot refresher: head snapshot is not ready")
		return nil
	}
	r.recognizer.Replace(&Snapshot{Tree: tree, Batch: batch})
	r.logger.Ctx(ctx).Infof("apitree snapshot refresher: snapshot loaded, batch=%d", batch)
	return nil
}

// waitJitter 按配置的抖动上限随机等待，打散多实例的抢锁时机。
func (r *SnapshotRefresher) waitJitter(ctx context.Context) {
	if r.cfg.LockJitter <= 0 {
		return
	}
	timer := time.NewTimer(time.Duration(rand.Int64N(int64(r.cfg.LockJitter))))
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// acquireLock 以 CAS 方式抢占批次刷新锁。
// 抢到返回 locked=true 与锁键、锁租约；已被占用返回 locked=false。
func (r *SnapshotRefresher) acquireLock(ctx context.Context, batch uint32) (
	locked bool, key string, leaseID clientv3.LeaseID, err error,
) {
	key = lockKey(batch)
	lease, err := r.client.Grant(ctx, int64(r.cfg.LockTTL.Seconds()))
	if err != nil {
		return false, key, 0, errors.WithStack(err)
	}
	txn, err := r.client.Txn(ctx).
		If(clientv3.Compare(clientv3.CreateRevision(key), "=", 0)).
		Then(clientv3.OpPut(key, r.memberID, clientv3.WithLease(lease.ID))).
		Commit()
	if err != nil {
		_, _ = r.client.Revoke(ctx, lease.ID)
		return false, key, 0, errors.WithStack(err)
	}
	if !txn.Succeeded {
		_, _ = r.client.Revoke(ctx, lease.ID)
		return false, key, 0, nil
	}
	return true, key, lease.ID, nil
}

// waitLockReleased 等待锁键被删除，超时返回错误。
func (r *SnapshotRefresher) waitLockReleased(ctx context.Context, key string) error {
	watchCtx, cancel := context.WithTimeout(ctx, r.cfg.BarrierTimeout)
	defer cancel()
	ch := r.client.Watch(watchCtx, key)
	for {
		select {
		case <-watchCtx.Done():
			return errors.Newf("apitree snapshot refresher: wait lock %s released timeout", key)
		case resp, ok := <-ch:
			if !ok {
				return errors.Newf("apitree snapshot refresher: watch lock %s closed", key)
			}
			for _, event := range resp.Events {
				if event.Type == clientv3.EventTypeDelete {
					return nil
				}
			}
		}
	}
}

// markRefreshed 写入本实例的批次刷新完成标记。
func (r *SnapshotRefresher) markRefreshed(ctx context.Context, batch uint32) error {
	_, err := r.client.Put(ctx, refreshedKey(batch, r.memberID), r.memberID)
	if err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// finishBarrier 检查在线实例是否全部完成刷新。
// 全部完成时删除锁与完成标记；否则保留锁（最后一次完成的实例负责清理），
// 若等待方长时间无法推进，锁键随租约到期自动失效，不会永久阻塞。
func (r *SnapshotRefresher) finishBarrier(ctx context.Context, batch uint32, key string) {
	instances, err := r.countKeys(ctx, snapshotRoot()+instanceKeyPrefix)
	if err != nil {
		r.logger.Ctx(ctx).Warnf("apitree snapshot refresher: count instances failed, err=%v", err)
		return
	}
	refreshed, err := r.countKeys(ctx, refreshedPrefix(batch))
	if err != nil {
		r.logger.Ctx(ctx).Warnf("apitree snapshot refresher: count refreshed failed, err=%v", err)
		return
	}
	if instances == 0 || refreshed < instances {
		r.logger.Ctx(ctx).Infof(
			"apitree snapshot refresher: batch %d waiting for other instances (%d/%d)", batch, refreshed, instances,
		)
		return
	}
	r.deleteKeys(ctx, key, refreshedPrefix(batch))
	r.logger.Ctx(ctx).Infof("apitree snapshot refresher: batch %d refreshed by all instances, lock removed", batch)
}

// countKeys 统计指定前缀下的键数量。
func (r *SnapshotRefresher) countKeys(ctx context.Context, prefix string) (int64, error) {
	resp, err := r.client.Get(ctx, prefix, clientv3.WithPrefix(), clientv3.WithCountOnly())
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return resp.Count, nil
}

// deleteKeys 删除指定键；键以 "/" 结尾时按前缀删除。
func (r *SnapshotRefresher) deleteKeys(ctx context.Context, keys ...string) {
	for _, key := range keys {
		opts := make([]clientv3.OpOption, 0, 1)
		if len(key) > 0 && key[len(key)-1] == '/' {
			opts = append(opts, clientv3.WithPrefix())
		}
		if _, err := r.client.Delete(ctx, key, opts...); err != nil {
			r.logger.Ctx(ctx).Warnf("apitree snapshot refresher: delete key %s failed, err=%v", key, err)
		}
	}
}
