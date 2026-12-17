// 本文件定义指标单位的具名类型与枚举类 metricUnit：单位是跨模块共用的展示词汇，
// 统一放在 base 包供指标注册表、目录接口与前端消费。取值采用英文单位（时间用 ISO 符号
// s / ms，其余为无量纲或计数的英文单位名），展示文案经 i18n 键 enum.metricUnit.<value>
// 按请求语言翻译，代码内不出现中文字面量。
package base

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// Unit 是指标单位的具名类型：取值空间即枚举类 metricUnit。
type Unit string

// 指标单位常量。
const (
	// UnitCount 次：事件发生的次数。
	UnitCount Unit = "count"
	// UnitItem 条：记录或对象的条数。
	UnitItem Unit = "item"
	// UnitPiece 个：实体或标签的个数。
	UnitPiece Unit = "piece"
	// UnitSecond 秒：ISO 时间单位符号 s。
	UnitSecond Unit = "s"
	// UnitMillisecond 毫秒：ISO 时间单位符号 ms。
	UnitMillisecond Unit = "ms"
	// UnitRatio 比例：无量纲的比率或百分比。
	UnitRatio Unit = "ratio"
	// UnitBatch 批次：批次序号之差。
	UnitBatch Unit = "batch"
	// UnitScore 分：评分分值。
	UnitScore Unit = "score"
)

// UnitValues 返回全部指标单位，声明顺序即枚举类条目顺序与前端展示顺序。
func UnitValues() []Unit {
	return []Unit{
		UnitCount,
		UnitItem,
		UnitPiece,
		UnitSecond,
		UnitMillisecond,
		UnitRatio,
		UnitBatch,
		UnitScore,
	}
}

// init 注册枚举类 metricUnit（取值空间固定，条目在注册时快照）。
func init() {
	enum.Register(enum.Type{Name: "metricUnit", Entries: enum.EntriesOf(UnitValues())})
}
