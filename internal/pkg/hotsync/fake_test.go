package hotsync

import (
	// 标准库
	"context"
	"sync"
	"testing"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// fakeTransport 总线测试用的 etcd 替身：记录 Put / Watch / 租约调用，并按测试脚本返回结果。
type fakeTransport struct {
	// mu 保护以下字段
	mu sync.Mutex
	// values 记录写入的键值
	values map[string]string
	// putKeys 记录写入的键顺序
	putKeys []string
	// putErr 注入的 Put 错误
	putErr error
	// revision 当前 revision，Put 与 Revision 都据此返回
	revision int64
	// revisionErr 注入的 Revision 错误
	revisionErr error
	// streams 每次 Watch 建立的响应流
	streams []*fakeStream
	// watchRevs 每次 Watch 的起始 revision
	watchRevs []int64
	// leaseID 租约 ID
	leaseID leaseID
	// grantErr 注入的 GrantLease 错误
	grantErr error
	// grants 记录租约创建次数
	grants int
	// revoked 记录撤销的租约
	revoked []leaseID
	// deleted 记录删除的键
	deleted []string
	// keepAliveErr 注入的 KeepAlive 错误
	keepAliveErr error
}

// newFakeTransport 创建 fake transport，初始 revision 为 0。
func newFakeTransport() *fakeTransport {
	return &fakeTransport{
		values:   make(map[string]string),
		leaseID:  1001,
		revision: 0,
	}
}

// Put 记录写入并推进 revision。
func (f *fakeTransport) Put(_ context.Context, key, value string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return 0, f.putErr
	}
	f.values[key] = value
	f.putKeys = append(f.putKeys, key)
	f.revision++
	return f.revision, nil
}

// Watch 建立一个由测试驱动的 watch 响应流，并记录起始 revision。
func (f *fakeTransport) Watch(_ context.Context, _ string, rev int64) watchStream {
	f.mu.Lock()
	defer f.mu.Unlock()
	stream := newFakeStream()
	f.streams = append(f.streams, stream)
	f.watchRevs = append(f.watchRevs, rev)
	return stream
}

// Revision 返回当前 revision。
func (f *fakeTransport) Revision(_ context.Context, _ string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revisionErr != nil {
		return 0, f.revisionErr
	}
	return f.revision, nil
}

// GrantLease 记录租约创建。
func (f *fakeTransport) GrantLease(_ context.Context, _ int64) (leaseID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.grantErr != nil {
		return 0, f.grantErr
	}
	f.grants++
	return f.leaseID, nil
}

// PutWithLease 记录带租约写入。
func (f *fakeTransport) PutWithLease(_ context.Context, key, value string, _ leaseID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = value
	f.putKeys = append(f.putKeys, key)
	return nil
}

// KeepAlive 阻塞到 ctx 取消，模拟持续续约。
func (f *fakeTransport) KeepAlive(ctx context.Context, _ leaseID) error {
	f.mu.Lock()
	err := f.keepAliveErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

// RevokeLease 记录撤销的租约。
func (f *fakeTransport) RevokeLease(_ context.Context, lease leaseID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, lease)
	return nil
}

// Delete 记录删除的键。
func (f *fakeTransport) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, key)
	return nil
}

// value 返回键最近一次写入的负载。
func (f *fakeTransport) value(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	value, ok := f.values[key]
	return value, ok
}

// putCount 返回写入次数。
func (f *fakeTransport) putCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.putKeys)
}

// watchCount 返回已建立的 watch 会话数。
func (f *fakeTransport) watchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.streams)
}

// watchRev 返回第 index 次 watch 会话的起始 revision。
func (f *fakeTransport) watchRev(index int) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.watchRevs[index]
}

// stream 返回第 index 次 watch 会话的响应通道，供测试投递响应。
func (f *fakeTransport) stream(index int) chan watchResponse {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streams[index].responses
}

// failStream 向第 index 次 watch 会话注入一次会话错误（如 errCompacted）。
func (f *fakeTransport) failStream(index int, err error) {
	f.mu.Lock()
	stream := f.streams[index]
	f.mu.Unlock()
	stream.failures <- err
}

// snapshotRevision 返回当前 revision。
func (f *fakeTransport) snapshotRevision() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revision
}

// setRevision 覆盖当前 revision，用于模拟压缩回退后的续传起点。
func (f *fakeTransport) setRevision(rev int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revision = rev
}

// fakeStream 测试用 watch 响应流：responses 由测试投递，failures 注入会话错误。
type fakeStream struct {
	// responses 测试投递的 watch 响应
	responses chan watchResponse
	// failures 测试注入的会话错误
	failures chan error
}

// newFakeStream 创建带缓冲的 fake watch 流。
func newFakeStream() *fakeStream {
	return &fakeStream{
		responses: make(chan watchResponse, 16),
		failures:  make(chan error, 4),
	}
}

// Next 实现 watchStream：优先返回注入的会话错误，否则等待测试投递的响应。
func (s *fakeStream) Next(ctx context.Context) (watchResponse, error) {
	select {
	case <-ctx.Done():
		return watchResponse{}, ctx.Err()
	case err := <-s.failures:
		return watchResponse{}, err
	case resp, ok := <-s.responses:
		if !ok {
			return watchResponse{}, errWatchClosed
		}
		return resp, nil
	}
}

// fakeReconciler 记录收敛调用的测试收敛器。
type fakeReconciler struct {
	// mu 保护以下字段
	mu sync.Mutex
	// name 收敛器名称
	name string
	// keys 全部收敛键（含全量信号）
	keys []string
	// errFor 按键返回预设错误，nil 表示全部成功
	errFor func(key string) error
}

// newFakeReconciler 创建记录调用的收敛器。
func newFakeReconciler(name string) *fakeReconciler {
	return &fakeReconciler{name: name}
}

// Name 实现 Reconciler 接口。
func (r *fakeReconciler) Name() string {
	return r.name
}

// Reconcile 实现 Reconciler 接口，记录调用并按键返回预设错误。
func (r *fakeReconciler) Reconcile(_ context.Context, key string) error {
	r.mu.Lock()
	r.keys = append(r.keys, key)
	errFn := r.errFor
	r.mu.Unlock()
	if errFn != nil {
		return errFn(key)
	}
	return nil
}

// calls 返回指定键的收敛次数。
func (r *fakeReconciler) calls(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, got := range r.keys {
		if got == key {
			count++
		}
	}
	return count
}

// all 返回全部收敛键的副本。
func (r *fakeReconciler) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.keys...)
}

// setErrFor 替换按键错误策略。
func (r *fakeReconciler) setErrFor(errFn func(key string) error) {
	r.mu.Lock()
	r.errFor = errFn
	r.mu.Unlock()
}

// fakeAuditSink 记录审计调用的测试审计实现。
type fakeAuditSink struct {
	// mu 保护以下字段
	mu sync.Mutex
	// records 已记录的事件
	records []Envelope
	// roles 与 records 对齐的角色
	roles []string
	// err 注入的返回错误
	err error
}

// Record 实现 AuditSink 接口。
func (s *fakeAuditSink) Record(_ context.Context, e Envelope, role string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.records = append(s.records, e)
	s.roles = append(s.roles, role)
	return nil
}

// count 返回已记录的审计条数。
func (s *fakeAuditSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

// last 返回最近一条审计记录。
func (s *fakeAuditSink) last() (Envelope, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.records[len(s.records)-1], s.roles[len(s.roles)-1]
}

// newTestLogger 创建测试用日志记录器。
func newTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	return logger
}

// waitFor 轮询条件直到满足或超时。
func waitFor(cond func() bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// putEvent 构造携带单个 PUT 事件的 watch 响应。
func putEvent(revision int64, payload []byte) watchResponse {
	return watchResponse{
		rev: revision,
		events: []watchEvent{{
			value: payload,
			rev:   revision,
		}},
	}
}

// encodeEnvelope 把事件负载编码为 watch 事件内容。
func encodeEnvelope(t *testing.T, e Envelope) []byte {
	t.Helper()
	payload, err := e.encode()
	if err != nil {
		t.Fatalf("failed to encode envelope: %v", err)
	}
	return payload
}
