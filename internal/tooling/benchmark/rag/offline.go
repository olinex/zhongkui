// 本文件调度离线确定性评测：对裁剪后的数据集按确定性切片模式
// （structural / recursive）分别执行「清洗 → 切片 → 指标」，全程不依赖数据库与模型。

package rag

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// EvaluateOffline 对数据集按全部确定性切片模式执行评测，返回与 Modes() 同序的报告；
// 检索指标按前 topK 条计算，topK 非正数时取 DefaultTopK。
func EvaluateOffline(ds Dataset, topK int) ([]ModeReport, error) {
	modes := Modes()
	reports := make([]ModeReport, 0, len(modes))
	for _, mode := range modes {
		report, err := Evaluate(ds, mode, topK)
		if err != nil {
			return nil, errors.Wrapf(err, "rag: evaluate dataset with mode %s", mode)
		}
		reports = append(reports, report)
	}
	return reports, nil
}
