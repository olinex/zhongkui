// 本文件承载基准租户的绑定文件：把「数据集 + 规模 → 实际租户名」这一事实落盘到 golden 目录，
// 让索引准备与评测共享同一份绑定。租户名随机生成，代码不再根据数据集与档位推导名称，也不再
// 依赖命名规则保证不同语料落在不同租户。
package rag

import (
	// 标准库
	"encoding/json"
	"os"
	"path/filepath"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// TenantBinding 记录一份基准语料与它所在租户的绑定关系，随基线一起提交：评测与后续复跑据此
// 定位索引，避免在代码里维护「名称 → 语料」的映射规则。Documents / Chunks 仅用于审计。
type TenantBinding struct {
	// Dataset 数据集名称
	Dataset string `json:"dataset"`
	// Scale 规模档位
	Scale string `json:"scale"`
	// Tenant 实际使用的基准租户名（随机生成或 --tenant 显式指定）
	Tenant string `json:"tenant"`
	// Documents 该租户内的基准文档数（审计用）
	Documents int `json:"documents"`
	// Chunks 该租户内的分块数（审计用）
	Chunks int `json:"chunks"`
}

// TenantBindingPath 返回绑定文件的默认路径：<数据集>/tenant-<规模>.json，两段先收敛为安全路径段。
func TenantBindingPath(dataset, scale string) string {
	return filepath.Join(DefaultBaselineDir, corpus.PathSegment(dataset), "tenant-"+corpus.PathSegment(scale)+".json")
}

// LoadTenantBinding 读取绑定文件：文件不存在时返回 ok=false（调用方据此决定生成或提示准备），
// 其余读取或解析错误原样返回。
func LoadTenantBinding(path string) (TenantBinding, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return TenantBinding{}, false, nil
		}
		return TenantBinding{}, false, errors.Wrapf(err, "rag: read tenant binding %s", path)
	}
	var binding TenantBinding
	if err := json.Unmarshal(raw, &binding); err != nil {
		return TenantBinding{}, false, errors.Wrapf(err, "rag: parse tenant binding %s", path)
	}
	if binding.Tenant == "" {
		return TenantBinding{}, false, errors.Newf("rag: tenant binding %s has no tenant", path)
	}
	return binding, true, nil
}

// SaveTenantBinding 以两空格缩进写出绑定文件（末尾补一个换行），父目录不存在时自动创建。
func SaveTenantBinding(path string, binding TenantBinding) error {
	data, err := json.MarshalIndent(binding, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "rag: marshal tenant binding")
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return errors.Wrapf(err, "rag: create tenant binding dir %s", filepath.Dir(path))
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return errors.Wrapf(err, "rag: write tenant binding %s", path)
	}
	return nil
}
