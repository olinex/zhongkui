// Package tag 提供标签事件相关的持久化模型：标签事件规则（TagEventRule）及其版本、事件记录，
// 以及基于标签聚合的统计（tag_summing）。
//
// 本文件集中注册标签事件相关的枚举类，并声明标签维度的取值空间：
//   - tagEventDimension：取值为 tag_summings.dimension 与标签事件条件的维度取值，
//     由 Dimension 常量派生，是聚合写入、事件条件与指纹聚合视图共享的单一来源；
//   - tagAlertStatus：标签事件记录的告警状态，取值空间取自本包 EventStatus* 常量。
//
// 两个类的取值空间在本包均有唯一来源，故此处只按来源派生条目并在包内 init 注册，不重复声明取值常量；
// 类名须与 search.toml 字段绑定的引用一致。
package tag

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// Dimension 标签维度类型：tag_summings.dimension 的存储值。
// 维度取值为可打标目标模型的字段标识（camelCase，与 ClickHouse 物化视图展开列一致）。
type Dimension string

const (
	// DimensionAPI 以 API 元信息作为标签聚合维度；维度值为「请求方法 + 空格 + API 路径模板」。
	DimensionAPI Dimension = "api"
	// DimensionFPTcpClientSig 客户端 TCP 被动指纹签名维度。
	DimensionFPTcpClientSig Dimension = "fpTcpClientSig"
	// DimensionFPTcpServerSig 服务端 TCP 被动指纹签名维度。
	DimensionFPTcpServerSig Dimension = "fpTcpServerSig"
)

// tagEventDimensionValues 是 tagEventDimension 枚举类的取值空间，
// 声明顺序（按取值升序）即枚举类条目顺序与前端下拉的展示顺序。
var tagEventDimensionValues = []string{
	string(DimensionAPI),
	string(DimensionFPTcpClientSig),
	string(DimensionFPTcpServerSig),
}

// tagAlertStatusValues 是 tagAlertStatus 枚举类的取值空间，取自标签事件状态常量（EventStatus*），
// 声明顺序即枚举类条目顺序与前端下拉的展示顺序。
var tagAlertStatusValues = []string{
	EventStatusPending,
	EventStatusAlerting,
	EventStatusSuppressed,
	EventStatusClosed,
}

// init 注册标签事件相关的枚举类（取值空间固定，条目在注册时快照）。
// tagEventDimension 的类名沿用既有引用（标签规则条件 / 事件记录 / 通知模板），
// 注册下沉到维度常量的归属层，使维度取值与枚举类条目共享同一份定义。
func init() {
	enum.Register(enum.Type{Name: "tagEventDimension", Entries: enum.EntriesOf(tagEventDimensionValues)})
	enum.Register(enum.Type{Name: "tagAlertStatus", Entries: enum.EntriesOf(tagAlertStatusValues)})
}
