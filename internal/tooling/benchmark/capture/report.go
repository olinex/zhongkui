// 本文件定义抓包基准的 JSON 报告结构：CLI 以 --out 输出一次运行的全部用例结果，
// 包含 skipped 条目与跳过原因，便于在 CI 或对比脚本中消费。

package bench

import (
	// 标准库
	"encoding/json"
	"os"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// Report 是一次抓包基准运行的完整报告。
type Report struct {
	// Platform 运行平台（runtime.GOOS）
	Platform string `json:"platform"`
	// Outcomes 按执行顺序的用例结果
	Outcomes []Outcome `json:"outcomes"`
	// Gate 本次基线门禁结论（未涉及基线时为 nil）
	Gate *corpus.Gate `json:"gate,omitempty"`
}

// WriteReport 把报告写入 path（缩进 JSON）；父目录不存在或写入失败时返回错误。
func WriteReport(path string, report Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "bench: marshal report")
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return errors.Wrapf(err, "bench: write report %s", path)
	}
	return nil
}
