package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	// 第三方
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/redis"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

const (
	// AccessKeyPrefix 是访问键在 Redis 缓存中的前缀
	// 用于构建唯一的缓存键，防止与其他缓存键冲突
	AccessKeyPrefix = "akp"
)

var (
	// ErrTooManyAccessKey 表示用户创建的访问密钥数量已达上限
	ErrTooManyAccessKey = errors.New("too many access keys")
	// 编译期断言：确保 AccessKey 实现了 auth.AccessKey 接口
	_ auth.AccessKey = (*AccessKey)(nil)
	// 编译期断言：确保 AccessKeyPool 实现了 auth.AccessKeyPool 接口
	_ auth.AccessKeyPool = (*AccessKeyPool)(nil)
)

// AccessKey 表示一个访问键实体，用于 API 认证和授权
// 每个访问键属于一个用户，包含访问 ID 和密钥对
type AccessKey struct {
	database.BaseModel
	// UserUnionID 是密钥所属用户的 UnionID（users.union_id）
	UserUnionID serializer.HexUUID `gorm:"column:user_union_id;type:UUID"`
	// User 是关联的用户实体
	User User `gorm:"foreignKey:UserUnionID;references:UnionID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
	// Enabled 表示访问键是否启用
	// true: 启用，可以用于认证
	// false: 禁用，不能用于认证
	Enabled bool `gorm:"type:BOOLEAN"`
	// AccessKeyID 是访问键的唯一标识符
	// 长度为 32 字符，用于 API 请求的身份识别
	AccessKeyID string `gorm:"type:VARCHAR(32)"`
	// AccessKeySecret 是访问键的密钥
	// 通过 AES-GCM 加密存储，读取时自动解密
	AccessKeySecret *serializer.Crypto `gorm:"type:BYTEA;serializer:crypto" crypto:"mode=\"aes-gcm\",offset=3027,length=32"`
	// Description 是访问键的可选描述信息
	// 用于标识访问键的用途或所有者
	Description string `gorm:"type:VARCHAR(256)"`
	// DomainsJSON 是访问键的可用领域
	// 取值来自枚举类 accessKeyDomain（auth.Domain），决定该密钥可用于哪些对外服务
	// 字段名带上 JSON 后缀以便同时提供同名的 Domains() 接口方法
	DomainsJSON datatypes.JSONSlice[auth.Domain] `gorm:"column:domains;type:JSONB;not null"`
	// TenantNames 是访问键生效的租户集合（多对多，落 access_key_tenants 表）。
	// 由仓库层显式装载，不参与本表的列映射；空集表示未绑定任何租户（认证侧一律拒绝）。
	TenantNames []string `gorm:"-"`
	// RawExpiredAt 是访问键的过期时间
	// nil 表示永不过期
	// 非 nil 表示在该时间点后访问键将失效
	RawExpiredAt *time.Time `gorm:"column:expired_at;type:TIMESTAMPTZ"`
	// LastAccessAt 记录最后一次使用该访问键的时间
	// 用于监控和审计目的
	LastAccessAt *time.Time `gorm:"type:TIMESTAMPTZ"`
}

// TableName 返回 AccessKey 对应的数据库表名。
func (m *AccessKey) TableName() string {
	return "access_keys"
}

// UserID 返回用户的统一标识符
// 实现 auth.AccessKey 接口
func (a *AccessKey) UserID() string {
	return a.User.UnionID.String()
}

// IsEnabled 返回访问键是否启用
// 实现 auth.AccessKey 接口
func (a *AccessKey) IsEnabled() bool {
	return a.Enabled
}

// Secret 返回访问键的密钥
// 实现 auth.AccessKey 接口
func (a *AccessKey) Secret() string {
	return string(a.AccessKeySecret.Value())
}

// ExpiredAt 返回访问键的过期时间
// 实现 auth.AccessKey 接口
func (a *AccessKey) ExpiredAt() *time.Time {
	return a.RawExpiredAt
}

// Domains 返回访问键的可用领域
// 实现 auth.AccessKey 接口；nil receiver 返回 nil
func (a *AccessKey) Domains() []auth.Domain {
	if a == nil {
		return nil
	}
	return append([]auth.Domain(nil), a.DomainsJSON...)
}

// Tenants 返回访问键生效的租户集合
// 实现 auth.AccessKey 接口；nil receiver 返回 nil
func (a *AccessKey) Tenants() []string {
	if a == nil {
		return nil
	}
	return append([]string(nil), a.TenantNames...)
}

// AccessKeyTenant 表示访问密钥与租户的绑定关系（多对多）。
// 绑定关系是密钥的最小权限上限：web 请求只允许落在这些租户，reporter 只允许上报这些租户。
type AccessKeyTenant struct {
	database.BaseModel
	// AccessKeyID 访问密钥的数据库 ID
	AccessKeyID uint `gorm:"column:access_key_id;type:INT;uniqueIndex:uq_access_key_tenants_access_key_id_tenant_name"`
	// TenantName 绑定的租户名称，与 AccessKeyID 组合唯一
	TenantName string `gorm:"column:tenant_name;type:VARCHAR(32);uniqueIndex:uq_access_key_tenants_access_key_id_tenant_name;index:idx_access_key_tenants_tenant_name"`
}

// TableName 返回 AccessKeyTenant 对应的数据库表名。
func (m *AccessKeyTenant) TableName() string {
	return "access_key_tenants"
}

// NewAccessKey 创建一个新的访问键实例
// 参数:
//   - user: 关联的用户对象
//   - enabled: 是否启用访问键
//   - description: 访问键的描述信息
//   - expiredAt: 过期时间，nil 表示永不过期
//   - domains: 可用领域，必须显式指定且取值合法
//   - tenants: 生效的租户集合，必须显式指定至少一个（存在性由调用方校验）
//
// 返回:
//   - *AccessKey: 新创建的访问键实例
//   - error: 未指定领域时返回 auth.ErrAccessKeyDomainRequired，取值非法时返回 auth.ErrAccessKeyDomainInvalid；
//     未指定租户时返回 auth.ErrAccessKeyTenantRequired
func NewAccessKey(
	user *User,
	enabled bool,
	description string,
	expiredAt *time.Time,
	domains []auth.Domain,
	tenants []string,
) (*AccessKey, error) {
	// 领域决定凭据可用于哪些对外服务，必须由调用方显式指定，避免隐式默认导致越权或凭据不可用
	if len(domains) == 0 {
		return nil, auth.ErrAccessKeyDomainRequired
	}
	if err := auth.ValidateDomains(domains); err != nil {
		return nil, err
	}
	// 租户是密钥的权限上限，必须显式指定：空集会让凭据失去全部租户范围，
	// 若按「空集 = 全部」解释则与最小权限相悖，故直接拒绝。
	// 存在性由调用方在进入本层前校验（Web 视图层 / CLI），本层只保证形状约束；
	// 数据库外键 access_key_tenants.tenant_name → tenants(name) 是最终兜底。
	uniqueTenants := utils.Unique(tenants)
	if len(uniqueTenants) == 0 {
		return nil, auth.ErrAccessKeyTenantRequired
	}
	// 生成 20 字符的随机访问键 ID
	id, err := crypto.GenerateRandomString(20)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 生成 40 字符的随机访问键密钥
	secret, err := crypto.GenerateRandomString(40)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &AccessKey{
		UserUnionID:     user.UnionID,
		User:            *user,
		Enabled:         enabled,
		AccessKeyID:     id,
		AccessKeySecret: serializer.NewCrypto([]byte(secret)),
		Description:     description,
		DomainsJSON:     datatypes.NewJSONSlice(utils.Unique(domains)),
		TenantNames:     uniqueTenants,
		RawExpiredAt:    expiredAt,
		LastAccessAt:    nil,
	}, nil
}

// CreateWithLimit 在事务中创建访问键，并检查用户已有的访问键数量是否超限
// 参数:
//   - db: 数据库连接
//   - maxCount: 用户允许创建的最大访问键数量
//
// 返回:
//   - error: 创建过程中发生的错误，如果超出数量限制返回 ErrTooManyAccessKey
func (a *AccessKey) CreateWithLimit(db *database.DB, maxCount int) error {
	return db.Transaction(func(tx *database.DB) error {
		// 以 FOR UPDATE 行锁锁定用户行，按用户串行化创建，
		// 避免"计数检查通过后被并发创建超限"的竞态
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&User{}, "union_id = ?", a.UserUnionID).Error; err != nil {
			return errors.WithStack(err)
		}
		var count int64
		if err := tx.Model(&AccessKey{}).Where("user_union_id = ?", a.UserUnionID).Count(&count).Error; err != nil {
			return errors.WithStack(err)
		}
		if count >= int64(maxCount) {
			return ErrTooManyAccessKey
		}
		if err := tx.Create(a).Error; err != nil {
			return err
		}
		return createAccessKeyTenants(tx, a.ID, a.TenantNames)
	})
}

// ReplaceTenants 整体替换访问键的租户绑定（先清后插，同一事务内完成）。
// 空集直接拒绝：绑定是密钥的权限上限，不允许退化成「不绑定」。
//
// 参数:
//   - db: 数据库连接
//   - tenants: 新的租户集合，必须非空
//
// 返回:
//   - error: 空集返回 auth.ErrAccessKeyTenantRequired，落库失败返回对应错误
func (a *AccessKey) ReplaceTenants(db *database.DB, tenants []string) error {
	uniqueTenants := utils.Unique(tenants)
	if len(uniqueTenants) == 0 {
		return auth.ErrAccessKeyTenantRequired
	}
	err := db.Transaction(func(tx *database.DB) error {
		if err := tx.Where("access_key_id = ?", a.ID).Delete(&AccessKeyTenant{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := createAccessKeyTenants(tx, a.ID, uniqueTenants); err != nil {
			return err
		}
		a.TenantNames = uniqueTenants
		return nil
	})
	return err
}

// createAccessKeyTenants 批量写入访问键的租户绑定行（调用方负责事务）。
func createAccessKeyTenants(tx *database.DB, accessKeyID uint, tenants []string) error {
	if len(tenants) == 0 {
		return nil
	}
	rows := make([]AccessKeyTenant, 0, len(tenants))
	for _, tenant := range tenants {
		rows = append(rows, AccessKeyTenant{AccessKeyID: accessKeyID, TenantName: tenant})
	}
	return tx.Create(&rows).Error
}

// TenantNamesOfAccessKeys 批量查询访问键绑定的租户，返回「密钥 ID → 租户集合」。
// 供鉴权与列表场景一次取全，避免逐个密钥查询造成 N+1。
//
// 参数:
//   - db: 数据库连接
//   - keyIDs: 访问键的数据库 ID 列表
//
// 返回:
//   - map[uint][]string: 键为访问键 ID；未绑定任何租户的密钥不在 map 中
//   - error: 查询错误
func TenantNamesOfAccessKeys(db *database.DB, keyIDs []uint) (map[uint][]string, error) {
	result := make(map[uint][]string, len(keyIDs))
	if len(keyIDs) == 0 {
		return result, nil
	}
	var rows []AccessKeyTenant
	if err := db.Select("access_key_id", "tenant_name").
		Where("access_key_id IN ?", keyIDs).
		Order("access_key_id ASC, tenant_name ASC").
		Find(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	for _, row := range rows {
		result[row.AccessKeyID] = append(result[row.AccessKeyID], row.TenantName)
	}
	return result, nil
}

// AccessKeyPool 管理访问键的缓存和重复检查
// 用于防止重放攻击和提供访问键的快速查找
type AccessKeyPool struct {
	// db 是数据库连接，用于持久化存储访问键
	db *database.DB
	// cache 是 Redis 客户端，用于缓存访问键和防重放信息
	cache *redis.Client
	// ttl 是缓存条目的生存时间
	// 用于控制防重放检查的有效期
	ttl time.Duration
}

// nonceKey 生成用于防重放检查的 Redis 缓存键
// 格式: akp:{access_key_id}:{nonce}
func nonceKey(id, nonce string) string {
	return fmt.Sprintf("%s:%s:%s", AccessKeyPrefix, id, nonce)
}

// NewAccessKeyPool 创建一个新的访问键池实例
// 参数:
//   - db: 数据库连接
//   - cache: Redis 客户端
//   - ttl: 缓存生存时间
//
// 返回:
//   - *AccessKeyPool: 新创建的访问键池实例
func NewAccessKeyPool(db *database.DB, cache *redis.Client, ttl time.Duration) *AccessKeyPool {
	return &AccessKeyPool{
		db,
		cache,
		ttl,
	}
}

// GetKey 根据访问键 ID 获取访问键信息
// 参数:
//   - ctx: 上下文，用于传递请求级数据和控制超时
//   - id: 访问键 ID
//
// 返回:
//   - auth.AccessKey: 访问键接口实现
//   - error: 查询过程中发生的错误
func (a *AccessKeyPool) GetKey(ctx context.Context, id string) (auth.AccessKey, error) {
	key := AccessKey{}
	if err := a.db.WithContext(ctx).Preload("User").First(&key, "access_key_id = ?", id).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	// 绑定关系单独装载：租户集合是鉴权所需的权限上限，缺省为空即拒绝
	tenants, err := TenantNamesOfAccessKeys(a.db.WithContext(ctx), []uint{key.ID})
	if err != nil {
		return nil, err
	}
	key.TenantNames = tenants[key.ID]
	return &key, nil
}

// FirstUsableByUser 返回指定用户下第一条可用的访问密钥。
//
// 可用条件为：密钥属于该用户、已启用，且未设置过期时间或过期时间晚于当前时刻；
// 同时要求密钥的可用领域覆盖 domains 中的全部领域、且绑定了目标租户。领域过滤用于按调用场景
// 挑选凭据：同一用户可能同时持有 web（管理端自动调用）与 reporter（采集端上报）两类密钥，
// 不做过滤会取到领域不匹配的密钥，被目标服务以领域不符拒绝；租户过滤则保证取到的密钥
// 在调用目标租户内确实有权，否则调用会被访问密钥的租户门禁拒绝。
// domains 或 tenant 为空时直接返回 (nil, nil)：调用方未声明所需领域或目标租户，不应取到任何凭据。
// 按 id 升序取第一条；用户没有任何可用密钥时返回 (nil, nil)，便于调用方区分
// 「没有可用密钥」与「查询出错」。
//
// 参数:
//   - ctx: 上下文，用于传递请求级数据和控制超时
//   - unionID: 用户 UnionID
//   - domains: 要求的可用领域集合（取值见 auth.DomainWeb / auth.DomainReporter），必须全部命中；为空时不查询
//   - tenant: 调用将落入的租户，密钥必须绑定该租户；为空时不查询
//
// 返回:
//   - *AccessKey: 可用的访问密钥（已预加载 User 与租户绑定），不存在时为 nil
//   - error: 查询过程中发生的错误
func (a *AccessKeyPool) FirstUsableByUser(ctx context.Context, unionID serializer.HexUUID, domains []auth.Domain, tenant string) (*AccessKey, error) {
	// 未要求任何领域时不返回凭据，避免调用方误用一把领域不匹配的密钥
	if len(domains) == 0 || tenant == "" {
		return nil, nil
	}
	// JSONB 包含判断是「左侧数组包含右侧数组的全部元素」，正好表达「全部领域都要命中」
	required, err := json.Marshal(domains)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	key := AccessKey{}
	err = a.db.WithContext(ctx).
		Preload("User").
		Where("user_union_id = ? AND enabled = ? AND (expired_at IS NULL OR expired_at > ?)", unionID, true, time.Now()).
		Where("domains @> ?::jsonb", string(required)).
		Where("EXISTS (SELECT 1 FROM access_key_tenants n WHERE n.access_key_id = access_keys.id AND n.tenant_name = ?)", tenant).
		Order("id ASC").
		First(&key).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, errors.WithStack(err)
	}
	key.TenantNames = []string{tenant}
	return &key, nil
}

// IsDuplicated 检查请求是否重复（防重放攻击）
// 参数:
//   - ctx: 上下文
//   - id: 访问键 ID
//   - timestamp: 请求时间戳
//   - nonce: 请求随机数
//
// 返回:
//   - bool: true 表示请求重复或已过期，false 表示请求有效
//   - error: 检查过程中发生的错误
func (a *AccessKeyPool) IsDuplicated(ctx context.Context, id string, timestamp time.Time, nonce string) (bool, error) {
	// 检查时间戳是否已过期
	if time.Now().After(timestamp.Add(a.ttl)) {
		return true, nil
	}
	// 构建缓存键
	key := nonceKey(id, nonce)
	// 检查随机数是否已使用
	rsp := a.cache.Exists(ctx, key)
	if err := rsp.Err(); err != nil {
		return true, errors.WithStack(err)
	} else if exists := rsp.Val(); exists != 0 {
		return true, nil
	} else if err = a.cache.Set(ctx, key, 1, a.ttl).Err(); err != nil {
		return true, errors.WithStack(err)
	} else {
		return false, nil
	}
}

// UpdateLastAccess 更新访问键的最后访问时间
// 参数:
//   - ctx: 上下文
//   - id: 访问键 ID
//
// 返回:
//   - error: 更新过程中发生的错误
func (a *AccessKeyPool) UpdateLastAccess(ctx context.Context, id string) error {
	return a.db.
		WithContext(ctx).
		Model(&AccessKey{}).
		Where("access_key_id = ?", id).
		UpdateColumn("last_access_at", time.Now()).
		Error
}
