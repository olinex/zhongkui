// 本文件定义识别埋点的事件词汇：公共信封 Event 与按识别域划分的事件类型。
//
// 公共信封只承载全部域共有的租户、域、阶段与结果；域内属性（模型键、规则定位、协议、
// 快照批次、API 标识）由各域事件类型嵌入 Event 后补充。属性键只在 semconv.go 声明，
// 事件类型只负责把自身字段映射为属性；Attributer 的方法未导出，业务包只能使用本包
// 提供的事件类型，不能就地拼装属性或定义同名键。
package metrics

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"

	"zhongkuisec.com/zhongkui/internal/models"
)

// Attributer 是埋点事件的最小契约：Recorder 经它取本次测量应记录的属性集合。
// 方法未导出：仅本包的事件类型可实现，保证属性键与组合规则单一来源。
type Attributer interface {
	attributes(ctx context.Context) []attribute.KeyValue
}

// Event 是一次识别埋点的公共信封：租户、识别域、阶段与结果。
//
// 除 Tenant 外，空串字段不产生属性，避免高基数空值维度；Tenant 恒作为属性输出，
// 空串表示平台级指标，便于按租户一级分组查询时平台级数据仍可被独立汇总。
type Event struct {
	// Tenant 目标记录所属租户；为空时回退到上下文解析的租户，均缺失记为空串（平台级）。
	Tenant string
	// Domain 识别域，取值见 models.IdentificationDomain*。
	Domain models.IdentificationDomain
	// Stage 识别阶段，取值来自枚举类 identificationStage。
	Stage Stage
	// Outcome 识别结果，取值来自枚举类 identificationOutcome。
	Outcome Outcome
}

// TagEvent 是标签域与风险域的规则识别事件：可打标模型与规则定位。
// Model 用于标签识别与流量处理；RuleID / RuleName 用于风险检测的逐条件埋点。
type TagEvent struct {
	Event
	// Model 识别目标的模型键（枚举类 modelKey 的 value，完整类型键）。
	Model models.ModelKey
	// RuleID 规则标识（标签规则或标签事件规则），空串不产生属性。
	RuleID string
	// RuleName 规则名称，空串不产生属性。
	RuleName string
}

// APIEvent 是 API 域的识别、学习与刷新事件：协议与快照批次。
type APIEvent struct {
	Event
	// Protocol 识别目标协议，取值来自枚举类 apiProtocol（models.Protocol）。
	Protocol models.Protocol
	// APIBatch API 快照批次号，0 表示未知，不产生属性。
	APIBatch int64
	// APIID 命中的 API 元信息标识，空串不产生属性。
	APIID string
}

// FeedbackEvent 是反馈采集事件：反馈记录携带的相关主体模型、协议与规则定位。
type FeedbackEvent struct {
	Event
	// Model 相关主体（识别结果所在数据记录）的模型键。
	Model models.ModelKey
	// Protocol 相关主体的协议标识，取值来自枚举类 apiProtocol。
	Protocol models.Protocol
	// RuleID 规则标识（规则类目标主体的派生标识），空串不产生属性。
	RuleID string
}

// tenantOf 返回埋点应归属的租户：显式租户优先，其次为上下文租户，均缺失时为空串（平台级）。
func (e Event) tenantOf(ctx context.Context) string {
	if e.Tenant != "" {
		return e.Tenant
	}
	return TenantFrom(ctx)
}

// attributes 把公共信封中的非空字段转为指标属性；租户恒输出（允许空串表示平台级）。
func (e Event) attributes(ctx context.Context) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 4)
	attrs = append(attrs, AttributeTenant.String(e.tenantOf(ctx)))
	if e.Domain != "" {
		attrs = append(attrs, AttributeDomain.String(string(e.Domain)))
	}
	if e.Stage != "" {
		attrs = append(attrs, AttributeStage.String(string(e.Stage)))
	}
	if e.Outcome != "" {
		attrs = append(attrs, AttributeOutcome.String(string(e.Outcome)))
	}
	return attrs
}

// attributes 返回公共信封属性 + 模型键与规则定位。
func (e TagEvent) attributes(ctx context.Context) []attribute.KeyValue {
	attrs := e.Event.attributes(ctx)
	if e.Model != "" {
		attrs = append(attrs, AttributeModel.String(string(e.Model)))
	}
	if e.RuleID != "" {
		attrs = append(attrs, AttributeRuleID.String(e.RuleID))
	}
	if e.RuleName != "" {
		attrs = append(attrs, AttributeRuleName.String(e.RuleName))
	}
	return attrs
}

// attributes 返回公共信封属性 + 协议、快照批次与 API 标识。
func (e APIEvent) attributes(ctx context.Context) []attribute.KeyValue {
	attrs := e.Event.attributes(ctx)
	if e.Protocol != "" {
		attrs = append(attrs, AttributeProtocol.String(string(e.Protocol)))
	}
	if e.APIBatch != 0 {
		attrs = append(attrs, AttributeAPIBatch.Int64(e.APIBatch))
	}
	if e.APIID != "" {
		attrs = append(attrs, AttributeAPIID.String(e.APIID))
	}
	return attrs
}

// attributes 返回公共信封属性 + 相关主体模型、协议与规则标识。
func (e FeedbackEvent) attributes(ctx context.Context) []attribute.KeyValue {
	attrs := e.Event.attributes(ctx)
	if e.Model != "" {
		attrs = append(attrs, AttributeModel.String(string(e.Model)))
	}
	if e.Protocol != "" {
		attrs = append(attrs, AttributeProtocol.String(string(e.Protocol)))
	}
	if e.RuleID != "" {
		attrs = append(attrs, AttributeRuleID.String(e.RuleID))
	}
	return attrs
}

// measurementOption 把事件属性与本次测量的特有属性合并为测量选项，供各记录方法复用。
func measurementOption(ctx context.Context, ev Attributer, extra ...attribute.KeyValue) otelmetric.MeasurementOption {
	attrs := append(ev.attributes(ctx), extra...)
	return otelmetric.WithAttributes(attrs...)
}
