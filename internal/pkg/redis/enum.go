package redis

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// redisTypeValues 是 redisType 枚举类的取值空间，复用 Redis 连接类型常量。
var redisTypeValues = []RedisType{NormalType, SentinelType}

// init 注册 Redis 连接类型枚举类。
func init() {
	enum.Register(enum.Type{Name: "redisType", Entries: enum.EntriesOf(redisTypeValues)})
}
