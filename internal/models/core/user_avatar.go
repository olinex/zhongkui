package core

import (
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// UserAvatar 表示用户的自定义头像实体。
// 该结构体映射到数据库中的 user_avatars 表：一个用户至多一行，重复上传覆盖同一行。
// 头像单独成表而非作为 users 的二进制列，是因为 JWT 认证中间件在每个受保护请求上
// 都会读取整行 users，二进制列会随每一次请求被读入内存。
type UserAvatar struct {
	// UserUnionID 是头像所属用户的 UnionID，同时是本表主键（1:1 关系），外键级联删除
	UserUnionID serializer.HexUUID `gorm:"column:user_union_id;type:UUID;primaryKey;autoIncrement:false"`
	// Content 是头像的原始字节，体积由 SQL CHECK 约束限定在 1 字节至 256 KiB
	Content []byte `gorm:"type:BYTEA;not null"`
	// ContentType 是头像的内容类型（image/png、image/jpeg、image/webp），读取时原样回填响应头
	ContentType string `gorm:"type:VARCHAR(64);not null"`
	// CreatedAt 是头像首次上传的时间
	CreatedAt time.Time `gorm:"type:TIMESTAMPTZ;not null"`
	// UpdatedAt 是头像最后更新时间，作为前端判断是否需要重新拉取头像字节的版本标识
	UpdatedAt time.Time `gorm:"type:TIMESTAMPTZ;not null"`
}

// TableName 返回 UserAvatar 对应的数据库表名。
func (m *UserAvatar) TableName() string {
	return "user_avatars"
}
