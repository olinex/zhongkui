package docs

import "strings"

// mdCell 转义 Markdown 表格单元格中的竖线、换行与左尖括号，空值以短横线占位。
// 左尖括号必须转义：单元格里的 `group:<owner_namespace>/<name>` 这类文本会被
// markdown-it 当作内联 HTML，进而在 VitePress 的 Vue 模板解析阶段报「缺少结束标签」。
func mdCell(value string) string {
	if value == "" {
		return "-"
	}
	value = strings.ReplaceAll(value, "<", "&lt;")
	value = strings.ReplaceAll(value, "|", "\\|")
	return strings.ReplaceAll(value, "\n", " ")
}
