// 本文件把埋点的阶段与结果注册为枚举类 identificationStage / identificationOutcome，
// 并把指标注册表中的指标键注册为枚举类 identificationMetricKey（key 与 value 均为完整指标键，
// 不做任何字符串变换，i18n label 直接按指标键定位）。
// 阶段 / 结果的取值空间唯一来源是本包 semconv.go 的类型化常量；指标键的取值空间唯一来源是
// registry.go 的 Specs()，条目在每次读取时实时派生，避免与注册表漂移。
// 类名须与前端 utils/enums.ts 的 EnumClass 成员、i18n 键 enum.<类名>.<key> 以及消费方引用一致。
package metrics

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

var (
	// identificationStageValues 是 identificationStage 枚举类的取值空间，声明顺序即条目顺序。
	identificationStageValues = []Stage{
		StageRecognize,
		StageDetect,
		StageLearn,
		StageRefresh,
		StageFeedback,
		StageEvaluate,
	}

	// identificationOutcomeValues 是 identificationOutcome 枚举类的取值空间，声明顺序即条目顺序。
	identificationOutcomeValues = []Outcome{
		OutcomeHit,
		OutcomeMiss,
		OutcomeError,
		OutcomeSkip,
	}
)

// identificationMetricKeyEntries 从指标注册表派生 identificationMetricKey 枚举条目：
// key 与 value 都取完整指标键，枚举只做「把指标键纳入统一枚举注册表」这一件事，
// 不引入缩放 / 替换等隐式变换；i18n label 键即 enum.identificationMetricKey.<指标键>。
func identificationMetricKeyEntries() []enum.Entry {
	specs := Specs()
	entries := make([]enum.Entry, 0, len(specs))
	for _, spec := range specs {
		entries = append(entries, enum.Entry{Key: string(spec.Key), Value: string(spec.Key)})
	}
	return entries
}

// init 注册枚举类 identificationStage / identificationOutcome / identificationMetricKey
// （前两者取值空间固定，条目在注册时快照；指标键从注册表实时派生）。
func init() {
	enum.Register(enum.Type{Name: "identificationStage", Entries: enum.EntriesOf(identificationStageValues)})
	enum.Register(enum.Type{Name: "identificationOutcome", Entries: enum.EntriesOf(identificationOutcomeValues)})
	enum.RegisterSource("identificationMetricKey", identificationMetricKeyEntries)
}
