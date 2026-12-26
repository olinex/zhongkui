// 本文件负责把页面视图渲染成单文件 HTML：模板与样式在编译期嵌入，输出不含任何外部资源引用，
// 因此可以离线打开，也可以直接作为 CI artifact 归档。
package report

import (
	// 标准库
	_ "embed"
	"html/template"
	"io"
	"sync"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

//go:embed templates/report.html.tmpl
var templateSource string

//go:embed assets/report.css
var styleSheet string

// 模板只解析一次：解析失败时把错误缓存下来，由 Render 返回，不在包初始化阶段 panic。
var (
	templateOnce sync.Once
	pageTemplate *template.Template
	templateErr  error
)

// Render 把聚合报告渲染为单文件 HTML：样式内联、图表为内联 SVG、不引用任何外部资源。
func Render(w io.Writer, doc Document) error {
	tmpl, err := loadTemplate()
	if err != nil {
		return err
	}
	if err := tmpl.Execute(w, BuildPage(doc)); err != nil {
		return errors.Wrapf(err, "report: render html report")
	}
	return nil
}

// loadTemplate 解析并缓存页面模板。
func loadTemplate() (*template.Template, error) {
	templateOnce.Do(func() {
		parsed, err := template.New("report").Parse(templateSource)
		if err != nil {
			templateErr = errors.Wrapf(err, "report: parse html template")
			return
		}
		pageTemplate = parsed
	})
	if templateErr != nil {
		return nil, templateErr
	}
	return pageTemplate, nil
}
