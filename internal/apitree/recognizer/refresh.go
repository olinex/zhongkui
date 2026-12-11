package recognizer

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// etcd 键布局（均以 etcd.WithPrefix("apitree/") 为根）：
//
//	http/snapshot-change                          快照变更事件，学习完成后发布新批次
//	http/instances/<memberID>                     在线刷新实例注册（租约存活即在线）
//	http/snapshot/<batch>/lock                    批次刷新锁，同一时刻仅持锁者加载
//	http/snapshot/<batch>/refreshed/<memberID>    批次刷新完成标记
//
// snapshotPrefix 是 API 识别相关 etcd 键的根前缀。
// 声明为变量而非常量，便于测试整体替换为隔离前缀，避免与真实运行实例互相干扰。
var snapshotPrefix = "apitree/"

const (
	// snapshotChangeSuffix 是快照变更事件键相对根前缀的后缀
	snapshotChangeSuffix = "http/snapshot-change"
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

// SnapshotChangeEvent 是快照变更事件的负载。
type SnapshotChangeEvent struct {
	// Batch 新增的 API 树批次号
	Batch uint32 `json:"batch"`
	// PublishedAt 事件发布时间
	PublishedAt time.Time `json:"publishedAt"`
}

// snapshotRoot 返回快照相关 etcd 键的根前缀。
func snapshotRoot() string {
	return etcd.WithPrefix(snapshotPrefix)
}

// snapshotChangeKey 返回快照变更事件键。
func snapshotChangeKey() string {
	return snapshotRoot() + snapshotChangeSuffix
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

// broadcastSnapshot 广播快照变更事件，通知所有实例加载新批次。
// etcd 写入失败时返回错误，由调用方决定是否告警；快照一致性另有周期轮询兜底事件丢失。
func broadcastSnapshot(ctx context.Context, client *etcd.EtcdClient, batch uint32) error {
	return etcd.BroadcastChange(ctx, client, snapshotChangeKey(), &SnapshotChangeEvent{
		Batch:       batch,
		PublishedAt: time.Now().UTC(),
	})
}

// BroadcastSnapshotChange 对外发布快照变更事件，供学习之外的写入方（如演示数据注入
// 直接重建 head 树）通知在线实例重载；失败由调用方降级为告警（周期轮询仍会兜底）。
func BroadcastSnapshotChange(ctx context.Context, client *etcd.EtcdClient, batch uint32) error {
	return broadcastSnapshot(ctx, client, batch)
}

// SnapshotRefresher 把数据库中的最新 API 树同步到本实例的内存快照。
//
// 触发路径有两条：学习完成后的 etcd 事件广播（低延迟）与周期兜底轮询（事件丢失兜底）。
// 为避免所有实例同时从数据库全量加载，加载受分布式锁保护——同一时刻只有持锁实例
// 执行加载；每个实例加载完成后写入完成标记，全部在线实例完成标记齐备后锁才被移除。
// 持锁实例崩溃时锁键随租约 TTL 自动失效，等待方观察到删除事件后重新抢锁。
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
	// watcher 快照变更事件监听器；仅测试注入「watch 不可用」场景时为 nil
	watcher *etcd.Watcher
	// mu 串行化本实例内的刷新流程（广播与兜底轮询可能同时触发）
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
	refresher := &SnapshotRefresher{
		core:       db,
		logger:     logger,
		cfg:        cfg,
		recognizer: recognizer,
		client:     client,
		memberID:   newMemberID(),
	}
	refresher.watcher = etcd.NewWatcher(client, snapshotChangeKey(), &snapshotChangeHandler{r: refresher}, logger)
	return refresher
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
// 先注册在线实例，再并行运行租约心跳、变更监听与兜底轮询；
// 兜底轮询只应对事件丢失，不承担 etcd 不可用时的降级。
func (r *SnapshotRefresher) Start(ctx context.Context) error {
	leaseID, err := r.registerInstance(ctx)
	if err != nil {
		return err
	}
	defer r.revokeLease(leaseID)

	wg, ctx := errgroupx.WithContext(ctx)
	wg.GoNamed("keepalive", func() error {
		return r.keepAlive(ctx, leaseID)
	})
	if r.watcher != nil {
		wg.GoNamed("watch", func() error {
			return r.watcher.Start(ctx)
		})
	}
	wg.GoNamed("poll", func() error {
		return r.pollLoop(ctx)
	})
	return wg.Wait()
}

// Shutdown 停止快照同步，实际停止依赖 Start 的 ctx 取消。
func (r *SnapshotRefresher) Shutdown(ctx context.Context) error {
	if r.watcher == nil {
		return nil
	}
	return r.watcher.Shutdown(ctx)
}

// snapshotChangeHandler 快照变更事件处理器，实现 etcd.ChangeHandler。
type snapshotChangeHandler struct {
	// r 所属的快照刷新器
	r *SnapshotRefresher
}

// HandleChange 处理单条快照变更事件负载。
func (h *snapshotChangeHandler) HandleChange(ctx context.Context, value []byte) error {
	event := &SnapshotChangeEvent{}
	if err := json.Unmarshal(value, event); err != nil {
		return errors.WithStack(err)
	}
	if event.Batch == 0 {
		return errors.New("apitree snapshot change event misses batch")
	}
	return h.r.refreshBatch(ctx, event.Batch)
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

// pollLoop 按兜底间隔对齐最新批次，覆盖事件丢失或进程重启后的场景。
func (r *SnapshotRefresher) pollLoop(ctx context.Context) error {
	if err := r.refreshLatest(ctx); err != nil {
		r.logger.Ctx(ctx).Warnf("apitree snapshot refresher: initial refresh failed, err=%v", err)
	}
	ticker := time.NewTicker(r.cfg.RefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := r.refreshLatest(ctx); err != nil {
				r.logger.Ctx(ctx).Warnf("apitree snapshot refresher: refresh latest batch failed, err=%v", err)
			}
		}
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
func (r *SnapshotRefresher) refreshBatch(ctx context.Context, batch uint32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current := r.recognizer.Current(); current != nil && current.Batch >= batch {
		return nil
	}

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
