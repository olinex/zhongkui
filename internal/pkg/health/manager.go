package health

import (
	"context"
	"encoding/json"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/status"
)

// serviceQueryTimeout 是读取 etcd 服务目录的单次查询超时。
const serviceQueryTimeout = 5 * time.Second

// Manager 是健康观测的查询入口：封装 etcd 服务目录查询与依赖探测登记表，
// 供管理端运维接口消费。配置、etcd 客户端与登记表均在装配期注入，
// 调用方只表达「要什么」，不感知 etcd 键布局与具体探测实现。
type Manager struct {
	// cfg 健康探针配置（服务目录键前缀来源）。
	cfg *Config
	// client etcd 客户端，用于读取服务目录。
	client *etcd.EtcdClient
	// dependencies 依赖状态探测登记表。
	dependencies *status.Registry
}

// NewManager 由装配层用配置、etcd 客户端与探测登记表构造健康管理器。
func NewManager(cfg *Config, client *etcd.EtcdClient, dependencies *status.Registry) *Manager {
	return &Manager{cfg: cfg, client: client, dependencies: dependencies}
}

// Services 读取 etcd 服务目录，返回当前在线的服务实例状态。
// 单条记录反序列化失败视为脏数据，跳过而不影响其余实例。
func (m *Manager) Services(ctx context.Context) ([]ServiceInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, serviceQueryTimeout)
	defer cancel()
	resp, err := m.client.Get(ctx, etcd.WithPrefix(m.cfg.Registry.KeyPrefix), clientv3.WithPrefix())
	if err != nil {
		return nil, errors.WithStack(err)
	}
	infos := make([]ServiceInfo, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		var info ServiceInfo
		if err := json.Unmarshal(kv.Value, &info); err != nil {
			continue
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// Dependencies 触发一次全量外部依赖探测并返回结果（顺序与登记表注册顺序一致）。
func (m *Manager) Dependencies(ctx context.Context) []status.Status {
	return m.dependencies.Run(ctx)
}
