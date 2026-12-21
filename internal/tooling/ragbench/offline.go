// 本文件调度离线确定性评测：对裁剪后的数据集按 ragquality 的确定性切片模式
// （structural / recursive）分别执行「清洗 → 切片 → 指标」，全程不依赖数据库与模型。

package ragbench

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/ragquality"
)

// EvaluateOffline 对数据集按全部确定性切片模式执行评测，返回与 ragquality.Modes() 同序的报告。
func EvaluateOffline(ds ragquality.Dataset) ([]ragquality.ModeReport, error) {
	modes := ragquality.Modes()
	reports := make([]ragquality.ModeReport, 0, len(modes))
	for _, mode := range modes {
		report, err := ragquality.Evaluate(ds, mode)
		if err != nil {
			return nil, errors.Wrapf(err, "ragbench: evaluate dataset with mode %s", mode)
		}
		reports = append(reports, report)
	}
	return reports, nil
}
