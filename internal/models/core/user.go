package core

import (
	"time"

	"gorm.io/gorm"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// User 表示系统用户实体
// 该结构体映射到数据库中的用户表，包含用户的基本信息和认证凭据
type User struct {
	// CreatedAt 是用户的创建时间，由 GORM 在创建时自动写入
	CreatedAt time.Time `gorm:"type:TIMESTAMPTZ"`
	// UpdatedAt 是用户的最后更新时间，由 GORM 在每次更新时自动写入
	UpdatedAt time.Time `gorm:"type:TIMESTAMPTZ"`
	// DeletedAt 是用户的软删除时间，非空表示已删除；软删除行不参与常规查询
	DeletedAt gorm.DeletedAt `gorm:"type:TIMESTAMPTZ;index"`

	// UnionID 是用户的全局唯一标识符，同时是 users 表主键与全部用户外键的引用目标
	// 使用 HexUUID 类型存储，确保在整个系统中的唯一性
	UnionID serializer.HexUUID `gorm:"type:UUID;primaryKey"`

	// OwnerTenant 是账号归属租户
	// system 表示平台账号，租户表示由该租户管理的账号；账号归属与成员关系相互独立
	OwnerTenant string `gorm:"type:VARCHAR(64);index:idx_users_owner_tenant"`

	// NickleName 是用户的昵称
	// 用于显示和个性化标识，长度限制为 64 个字符
	NickleName string `gorm:"type:VARCHAR(64)"`

	// Username 是用户的登录用户名
	// 必须唯一，用于用户登录认证，长度限制为 64 个字符
	Username string `gorm:"type:VARCHAR(64);uniqueIndex"`

	// Password 是用户的加密密码
	// 使用 bcrypt 算法加密后，再通过 AES-GCM 加密存储
	Password *serializer.Crypto `gorm:"type:BYTEA;serializer:crypto" crypto:"mode=\"aes-gcm\",offset=3985,length=32"`

	// Email 是用户的电子邮件地址
	// 必须唯一，用于用户通信和密码重置，长度限制为 128 个字符
	Email string `gorm:"type:VARCHAR(128);uniqueIndex"`

	// Active 表示用户是否处于激活状态
	// 当用户被禁用时，该字段为 false，用户将无法登录系统
	Active bool `gorm:"type:BOOLEAN"`

	// FrontendConfig 是用户的前端页面配置
	// 以 JSON 文本形式存储，由浏览器端在配置变化时自动上传，
	// 便于用户跨主机登录时保持相同的前端页面配置
	FrontendConfig string `gorm:"type:TEXT"`

	// FrontendConfigHash 是前端配置内容的 SHA-256 十六进制摘要
	// 配合 FrontendConfigVersion 实现跨浏览器端更新时的乐观锁并发校验
	FrontendConfigHash string `gorm:"type:CHAR(64)"`

	// FrontendConfigVersion 是前端配置的版本号
	// 每次成功同步递增 1，用于检测多浏览器端登录时的更新竞态
	FrontendConfigVersion uint64 `gorm:"type:BIGINT"`

	// FrontendConfigSyncEnabled 表示是否开启前端配置同步
	// 由用户个人资料页的开关控制，关闭时后端拒绝接收配置上传
	FrontendConfigSyncEnabled bool `gorm:"type:BOOLEAN"`

	// CurrentTenant 是用户最近选择的租户，NULL 表示尚未选择。
	// 登录后前端优先落在该租户（其次才是可见集合里的 default / 首个可用项），
	// 它是服务端权威来源，不依赖可关闭的前端配置同步。
	// 列上带 REFERENCES tenants(name) ON DELETE SET NULL：租户被删除时偏好自动清空，
	// 故字段为指针（用 NULL 表达「无偏好」，区别于空串）。读取侧仍按可见集合校正——租户可能只是被
	// 暂停，或被移出成员关系。
	CurrentTenant *string `gorm:"type:VARCHAR(32)"`

	// AvatarUpdatedAt 是自定义头像的最后更新时间（与 user_avatars.updated_at 同值）。
	// 认证中间件在每个受保护请求上都会加载整行 users，授权信息据此直接下发头像版本，
	// 无需再查头像表；写入由头像上传 / 移除在同一事务内维护，两边保持同值。
	// NULL 表示没有自定义头像。
	AvatarUpdatedAt *time.Time `gorm:"type:TIMESTAMPTZ"`
}

// TableName 返回 User 对应的数据库表名。
func (m *User) TableName() string {
	return "users"
}

// ResetPassword 重置用户密码
//
// 参数:
//   - db: 数据库连接实例，用于执行密码更新操作
//   - password: 新的明文密码，将在方法内部进行加密处理
//
// 返回值:
//   - error: 如果密码加密失败或数据库更新失败，返回错误信息
//
// 功能说明:
//  1. 使用 crypto.HashPassword 函数对新密码进行加密
//  2. 使用数据库事务更新用户的密码字段
//  3. 使用 UpdateColumn 方法直接更新密码字段，避免触发模型钩子
//  4. 错误处理使用 errors.WithStack 包装错误信息，便于调试
func (u *User) ResetPassword(db *database.DB, password string) error {
	if newHashedPassword, err := crypto.HashPassword(password); err != nil {
		return errors.WithStack(err)
	} else {
		u.Password = serializer.NewCrypto(newHashedPassword)
		return errors.WithStack(db.Select("password").Updates(u).Error)
	}
}

// Create 创建新用户记录。
//
// 参数:
//   - db: 数据库连接实例，用于执行创建操作
//
// 返回值:
//   - error: 如果创建用户失败，返回错误信息
//
// 功能说明:
//  1. 只写入 users 行，不直写 RBAC 成员关系，避免绕过内存策略引擎；
//  2. 用户与用户组的成员关系由调用方经 Casbin 引擎分配（AddGroupingPolicy）。
func (u *User) Create(db *database.DB) error {
	if err := db.Create(u).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}
