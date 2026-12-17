package tagengine

import (
	// 标准库
	"context"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
)

// 标签规则配置域在统一变更总线（internal/pkg/hotsync）上的收敛契约：
// Engine 自身实现 hotsync.Reconciler，收到 ScopeTagRule 的变更信号后失效本地
// 按（Tenant, Model）分组的编译缓存，下次识别时按 DB 最新规则懒重编译。
// 本包只负责缓存收敛：etcd 监听与广播均由统一变更总线承载。

// Name 返回收敛器名称，用于总线日志与状态上报标识。
func (e *Engine) Name() string {
	return "tagrule"
}

// Reconcile 收敛指定键的本地编译缓存。
// key 为空表示全量信号，失效全部缓存（InvalidateAll）；key 形如 "tenant:model"
// 表示精准信号，只失效该分组缓存（Invalidate）；键无法解析时记录告警并回退全量失效，
// 保证任何异常信号都不会遗漏收敛。
func (e *Engine) Reconcile(ctx context.Context, key string) error {
	if key == "" {
		e.InvalidateAll()
		return nil
	}
	tenant, model, ok := splitChangeKey(key)
	if !ok {
		e.logger.Ctx(ctx).Warnf("tagrule reconcile key %q unparsable, fallback to invalidate all", key)
		e.InvalidateAll()
		return nil
	}
	e.Invalidate(tenant, model)
	return nil
}

// ChangeKey 返回标签规则的精准收敛键，形如 "tenant:model"。
// 写路径在 DB 提交后以该键发布变更信号，订阅端据此只失效单个分组的编译缓存。
// 分隔符必须取 ":"：model 是完整类型键（如
// zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），内部含 "/"。
func ChangeKey(tenant string, model models.TaggableModelKey) string {
	return tenant + ":" + string(model)
}

// splitChangeKey 把精准收敛键解析为租户与模型键。
// 键来自统一变更总线（不保证发布方一定写入子集取值），故按全局模型键解析，
// 交由缓存失效侧按字符串精确匹配；缺少分隔符或任一段为空时返回 false，由调用方回退全量失效。
func splitChangeKey(key string) (string, models.ModelKey, bool) {
	tenant, model, ok := strings.Cut(key, ":")
	if !ok || tenant == "" || model == "" {
		return "", "", false
	}
	return tenant, models.ModelKey(model), true
}
