// 本文件把工具注册表（internal/domain/ai/tools）的元信息投影为本包的工具元信息 ToolSpecs 与按名
// 查表入口：元信息的唯一声明处是工具注册表，本包只保留「名称 + 展示分组」的只读视图，既不含实现
// 也不含出厂值（工具出厂行由 migrate fixture 注入 llm_tools），更不含面向用户的文案（展示名与说明
// 一律经后端 i18n 提供：tool.<Name>.label / tool.<Name>.comment）。
package config

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
)

// ToolSpec 是单个工具的元信息视图，由工具注册表投影而来：本包只持有工具名与分组，不含任何实现
// （实现在 internal/domain/ai/tools，按名解析为 eino tool.BaseTool）。
type ToolSpec struct {
	// Name 工具名（llm_tools.name，全局唯一），复用为 i18n 文案键的一部分
	Name string
	// Group 前端展示分组（builtin / client 等），与参数注册表的 Group 同义
	Group string
}

// ToolSpecs 是全部工具的元信息视图，顺序与工具注册表声明顺序一致（即前端展示顺序）。名称非空、
// 分组非空与同名唯一由工具注册表的 Register 在 init 期 fail fast 保证，本包不再重复校验。
var ToolSpecs = toolSpecsOf(tools.Specs)

// toolSpecsOf 把工具注册表的登记项投影为元信息视图。
func toolSpecsOf(specs []tools.Spec) []ToolSpec {
	out := make([]ToolSpec, 0, len(specs))
	for _, spec := range specs {
		out = append(out, ToolSpec{Name: spec.Name, Group: spec.Group})
	}
	return out
}

// LookupTool 按名查询工具元信息，未声明时返回 ok=false（同名函数 Lookup 已被参数注册表占用，
// 故此处以 LookupTool 区分）。
func LookupTool(name string) (ToolSpec, bool) {
	for _, spec := range ToolSpecs {
		if spec.Name == name {
			return spec, true
		}
	}
	return ToolSpec{}, false
}
