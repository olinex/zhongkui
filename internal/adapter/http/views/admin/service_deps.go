package admin

import (
	"time"

	"github.com/gin-gonic/gin"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/pkg/health"
)

// ServiceItemOut 单个服务实例运行状态输出项。
// 字段为基本类型，逐字段映射自 health.ServiceInfo，不引用模型层结构体。
type ServiceItemOut struct {
	// ServiceName 服务名（web / grpc / worker / capturer）
	ServiceName string `json:"serviceName"`
	// InstanceID 实例 ID（host-pid）
	InstanceID string `json:"instanceID"`
	// Host 所在主机名
	Host string `json:"host"`
	// Version 服务版本
	Version string `json:"version"`
	// PID 进程 ID
	PID int `json:"pid"`
	// StartedAt 启动时刻
	StartedAt time.Time `json:"startedAt"`
	// Live 存活状态
	Live bool `json:"live"`
	// Ready 就绪状态
	Ready bool `json:"ready"`
	// Started 启动完成状态
	Started bool `json:"started"`
}

// ServiceListOut 服务实例状态列表输出。
type ServiceListOut struct {
	// Items 运行中服务实例状态项
	Items []ServiceItemOut `json:"items"`
}

// newServiceItemOut 将 health.ServiceInfo 逐字段转换为视图层独立输出项。
func newServiceItemOut(info health.ServiceInfo) ServiceItemOut {
	return ServiceItemOut{
		ServiceName: info.ServiceName,
		InstanceID:  info.InstanceID,
		Host:        info.Host,
		Version:     info.Version,
		PID:         info.PID,
		StartedAt:   info.StartedAt,
		Live:        info.Live,
		Ready:       info.Ready,
		Started:     info.Started,
	}
}

// ServiceListGet 处理服务状态列表请求：经健康管理器读取 etcd 服务目录，
// 返回运行中服务实例列表；视图层不感知 etcd 键布局与查询超时。
func ServiceListGet(c *gin.Context, deps views.Deps) {
	infos, err := deps.Health.Services(c)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	items := make([]ServiceItemOut, 0, len(infos))
	for _, info := range infos {
		items = append(items, newServiceItemOut(info))
	}
	response.SimpleOK.AbortWithGinW(c, ServiceListOut{Items: items})
}
