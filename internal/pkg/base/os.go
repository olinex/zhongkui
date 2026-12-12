package base

import (
	"os"
	"strconv"
)

// Hostname 返回本机主机名，获取失败则返回 "unknown"。
func Hostname() string {
	if name, err := os.Hostname(); err == nil {
		return name
	}
	return "unknown"
}

// InstanceID 返回进程实例标识：主机名 + "-" + 进程号。
// 同一主机上的多个进程据此唯一区分，并随进程退出自然失效；
// 服务目录、配置变更总线与健康上报等需要实例标识的场景统一使用该函数。
func InstanceID() string {
	return Hostname() + "-" + strconv.Itoa(os.Getpid())
}
