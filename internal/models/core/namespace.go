package core

import (
	"context"
	"sync"

	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Cache 是全局的命名空间缓存实例，用于存储所有命名空间名称及其生命周期状态的缓存
var (
	Cache *NamespaceCache = newNamespaceCache()
)

// 命名空间生命周期状态取值（枚举类 namespaceStatus，注册见本包 enum.go）。
//
// 只登记 active / suspended 两态：归档与保留期属运营策略（需先定回收规则），不预置空状态。
// 值域不允许为空：写入侧由 DB 列的非空约束与默认值保证，读取侧统一经 normalizeNamespaceStatus
// 归一（空值按缺省值 active 处理），因此调用方拿到的状态一定是合法取值之一。
const (
	// NamespaceStatusActive 正常可用，请求放行（缺省值）。
	NamespaceStatusActive = "active"
	// NamespaceStatusSuspended 已暂停：HTTP 管理端请求在鉴权前被拒绝（gRPC 采集链路与
	// 后台处理不受影响，语义边界见 AGENTS.md「暂停只停管理端，不停采集」）。
	NamespaceStatusSuspended = "suspended"
)

// normalizeNamespaceStatus 把状态归一到枚举类 namespaceStatus 的合法取值：
// 空值按缺省值 active 处理；其余取值的原样返回——未知取值保持未知，使下游按「非 active」
// 失败关闭，避免数据异常把已暂停的租户误判为启用。
//
// 参数：
//   - status: 原始状态值
//
// 返回值：
//   - string: 非空的状态取值
func normalizeNamespaceStatus(status string) string {
	if status == "" {
		return NamespaceStatusActive
	}
	return status
}

// NamespaceCache 是命名空间缓存结构体，提供线程安全的命名空间名称与状态缓存。
// 缓存作为性能优化层：命中时直接返回，未命中时回源数据库查询，
// 从而在无外部缓存（如 Redis）的情况下也能正确处理多实例部署场景。
type NamespaceCache struct {
	lock  sync.RWMutex      // 读写锁，保证并发安全
	cache map[string]string // 缓存存储，键为命名空间名称，值为生命周期状态
	db    *database.DB      // 数据库连接，用于懒加载和缓存未命中时的回源查询
}

// NewNamespaceCache 创建并返回一个新的 NamespaceCache 实例
// 用于需要独立创建缓存对象的场景（如单元测试）
func NewNamespaceCache() *NamespaceCache {
	return &NamespaceCache{
		lock:  sync.RWMutex{},
		cache: make(map[string]string, 0),
	}
}

// newNamespaceCache 创建并返回一个新的NamespaceCache实例
func newNamespaceCache() *NamespaceCache {
	return &NamespaceCache{
		lock:  sync.RWMutex{},
		cache: make(map[string]string, 0),
	}
}

// SetDB 设置数据库连接引用，使缓存具备懒加载和回源查询的能力。
// 参数：
//   - db: 数据库连接
func (n *NamespaceCache) SetDB(db *database.DB) {
	n.lock.Lock()
	defer n.lock.Unlock()
	n.db = db
}

// Load 从数据库加载所有命名空间名称到缓存中，会完全替换当前缓存内容。
// 参数：
//   - ctx: 上下文
//
// 返回值：
//   - error: 加载过程中发生的错误，如果成功则返回nil
func (n *NamespaceCache) Load(ctx context.Context) error {
	n.lock.Lock()
	defer n.lock.Unlock()
	return n.loadLocked(ctx)
}

// Reload 重新从数据库加载所有命名空间名称到缓存中，是 Load 的别名。
// 参数：
//   - ctx: 上下文
//
// 返回值：
//   - error: 加载过程中发生的错误，如果成功则返回nil
func (n *NamespaceCache) Reload(ctx context.Context) error {
	return n.Load(ctx)
}

// loadLocked 在持有写锁的情况下从数据库加载命名空间（内部方法）
func (n *NamespaceCache) loadLocked(ctx context.Context) error {
	if n.db == nil {
		return errors.New("namespace cache: database not set")
	}
	var namespaces []Namespace
	if err := n.db.WithContext(ctx).Select("name", "status").Find(&namespaces).Error; err != nil {
		return errors.WithStack(err)
	}
	next := make(map[string]string, len(namespaces))
	for _, ns := range namespaces {
		next[ns.Name] = normalizeNamespaceStatus(ns.Status)
	}
	n.cache = next
	return nil
}

// Refresh 尽力而为地重载缓存：未绑定数据库（如纯策略单测）时直接返回 nil。
// 供策略同步等「重载失败不应中断主流程」的场景使用；启动期需要严格校验的场景仍用 Load。
//
// 参数：
//   - ctx: 上下文
//
// 返回值：
//   - error: 已绑定数据库时返回重载错误，未绑定数据库时恒为 nil
func (n *NamespaceCache) Refresh(ctx context.Context) error {
	n.lock.RLock()
	ready := n.db != nil
	n.lock.RUnlock()
	if !ready {
		return nil
	}
	return n.Load(ctx)
}

// Clear 清空缓存
func (n *NamespaceCache) Clear() {
	n.lock.Lock()
	defer n.lock.Unlock()
	n.cache = make(map[string]string)
}

// All 返回缓存中所有的命名空间名称。
// 如果缓存为空且已设置数据库连接，会自动从数据库加载。
// 返回值：
//   - []string: 命名空间名称的切片
func (n *NamespaceCache) All(ctx context.Context) []string {
	n.lock.RLock()
	needLoad := len(n.cache) == 0 && n.db != nil
	n.lock.RUnlock()

	if needLoad {
		// 懒加载：缓存为空时自动从数据库加载
		_ = n.Load(ctx)
	}

	n.lock.RLock()
	defer n.lock.RUnlock()
	namespaces := make([]string, 0, len(n.cache))
	for k := range n.cache {
		namespaces = append(namespaces, k)
	}
	return namespaces
}

// Add 向缓存中添加一个命名空间名称，状态按正常可用登记。
// 参数：
//   - namespace: 要添加的命名空间名称
func (n *NamespaceCache) Add(namespace string) {
	n.set(namespace, NamespaceStatusActive)
}

// SetStatus 更新缓存中已有命名空间的生命周期状态；
// 命名空间不在缓存中时按新增登记，使状态变更与存在性判定保持同源。
// 空值按缺省值 active 归一，保证缓存内的状态恒非空。
// 参数：
//   - namespace: 命名空间名称
//   - status: 生命周期状态（NamespaceStatusActive / NamespaceStatusSuspended）
func (n *NamespaceCache) SetStatus(namespace, status string) {
	n.set(namespace, status)
}

// set 向缓存中写入命名空间名称与状态（内部方法）；状态在此统一归一，是缓存状态的唯一写入口。
// 参数：
//   - namespace: 命名空间名称
//   - status: 生命周期状态（空值归一为 active）
func (n *NamespaceCache) set(namespace, status string) {
	n.lock.Lock()
	defer n.lock.Unlock()
	n.cache[namespace] = normalizeNamespaceStatus(status)
}

// get 读取命名空间状态（内部方法）
// 参数：
//   - namespace: 命名空间名称
//
// 返回值：
//   - string: 生命周期状态
//   - bool: 是否存在于缓存中
func (n *NamespaceCache) get(namespace string) (string, bool) {
	n.lock.RLock()
	defer n.lock.RUnlock()
	status, ok := n.cache[namespace]
	return status, ok
}

// delete 从缓存中删除一个命名空间名称（内部方法）
// 参数：
//   - namespace: 要删除的命名空间名称
func (n *NamespaceCache) delete(namespace string) {
	n.lock.Lock()
	defer n.lock.Unlock()
	delete(n.cache, namespace)
}

// Namespace 表示命名空间模型，命名空间的名称不可修改
type Namespace struct {
	database.BaseModel        // 嵌入基础模型，包含ID、CreatedAt、UpdatedAt等字段
	Name               string `gorm:"type:VARCHAR(32);uniqueIndex"` // 命名空间名称，唯一且不可为空，最大32字符
	Description        string `gorm:"type:VARCHAR(256)"`            // 命名空间描述，可选，最大256字符
	// Status 生命周期状态（枚举类 namespaceStatus）：active（正常可用）/ suspended（已暂停）。
	// 停用是可逆的：数据保留，恢复后立即可用。非空列，缺省 active；零值经
	// normalizeNamespaceStatus 统一按 active 处理，调用方无需再判空。
	Status string `gorm:"type:VARCHAR(16);not null;default:active" json:"status"`
	// CreatedBy 创建者账号，创建后不变，用于追溯租户开通来源；非空，由迁移自身种入的内置行
	// 写全零 UUID（表达「系统自身开通」，与 HexUUID 零值一致）。
	// 与 users.owner_namespace（账号归属哪个租户）方向相反：前者是「谁开通了这个租户」。
	CreatedBy serializer.HexUUID `gorm:"type:UUID;not null" json:"createdBy"`
}

// IsActive 判断命名空间是否处于正常可用状态。
// 依赖状态归一的缺省语义：零值（未赋值）即 active，与 DB 列默认值一致。
func (n *Namespace) IsActive() bool {
	return normalizeNamespaceStatus(n.Status) == NamespaceStatusActive
}

// AfterCreate 在创建命名空间后触发的钩子函数，将命名空间名称与状态添加到缓存中
// 参数：
//   - db: 数据库连接
//
// 返回值：
//   - error: 操作过程中发生的错误，如果成功则返回nil
func (n *Namespace) AfterCreate(_ *database.DB) error {
	// 状态归一在 Cache.set 内统一完成，此处不重复判空
	Cache.set(n.Name, n.Status)
	return nil
}

// AfterDelete 在删除命名空间后触发的钩子函数，从缓存中移除命名空间名称
// 参数：
//   - db: 数据库连接
//
// 返回值：
//   - error: 操作过程中发生的错误，如果成功则返回nil
func (n *Namespace) AfterDelete(_ *database.DB) error {
	Cache.delete(n.Name)
	return nil
}

// AfterUpdate 在更新命名空间后触发的钩子函数，检查命名空间名称是否被修改
// 由于命名空间名称不可修改，如果检测到名称被修改则返回错误
// 参数：
//   - db: 数据库连接
//
// 返回值：
//   - error: 如果名称被修改则返回错误，否则返回nil
func (n *Namespace) AfterUpdate(db *database.DB) error {
	// 使用GORM的Changed方法检查Name字段是否被修改
	// 需要检查db是否为nil，防止panic
	if db != nil && db.Statement != nil && db.Statement.Changed("Name") {
		return errors.New("namespace name cannot be modified")
	}
	return nil
}

// NamespaceStatus 返回命名空间的生命周期状态。
// NamespaceStatus 返回命名空间的生命周期状态。
// 优先查询缓存，缓存未命中时回源数据库查询并回填缓存，与存在性判定同一数据源。
// 契约：ok 为 true 时，返回的状态一定是枚举类 namespaceStatus 的合法取值且非空
// （空值已按缺省值 active 归一），调用方无需再判空。
// 参数：
//   - namespace: 命名空间名称
//
// 返回值：
//   - string: 生命周期状态（NamespaceStatusActive / NamespaceStatusSuspended）
//   - bool: 命名空间是否存在
func NamespaceStatus(namespace string) (string, bool) {
	// 快速路径：检查缓存
	if status, ok := Cache.get(namespace); ok {
		return status, true
	}

	// 缓存未命中，回源数据库查询
	Cache.lock.RLock()
	db := Cache.db
	Cache.lock.RUnlock()

	if db == nil {
		return "", false
	}

	var row Namespace
	if err := db.Select("name", "status").First(&row, "name = ?", namespace).Error; err != nil {
		return "", false
	}
	status := normalizeNamespaceStatus(row.Status)
	// 命中数据库，写入缓存
	Cache.SetStatus(namespace, status)
	return status, true
}

// NamespaceExist 检查指定的命名空间名称是否存在（不区分生命周期状态）。
// 参数：
//   - namespace: 要检查的命名空间名称
//
// 返回值：
//   - bool: 如果命名空间存在则返回true，否则返回false
func NamespaceExist(namespace string) bool {
	_, ok := NamespaceStatus(namespace)
	return ok
}
