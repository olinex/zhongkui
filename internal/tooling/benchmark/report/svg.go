// 本文件生成报告内联图表：横向条形对比、token 构成堆叠条与注入条数直方图。图表全部以 SVG
// 字符串输出，不依赖前端库与外部资源；标签先做 HTML 转义，再以 template.HTML 交给模板。
package report

import (
	// 标准库
	"html"
	"html/template"
	"math"
	"strconv"
	"strings"
)

// 图表色板：颜色固定，保证同一指标在不同卡片中的观感一致。
const (
	// chartPrimary 主序列（质量、检索）
	chartPrimary = "#2f6fed"
	// chartPositive 正向对照（命中、通过）
	chartPositive = "#2f9e63"
	// chartWarning 需要关注（预算丢弃、耗时）
	chartWarning = "#e0a23b"
	// chartDanger 退化（错误、零相关）
	chartDanger = "#d9534f"
	// chartMuted 次要序列（重排、改写）
	chartMuted = "#7e57c2"
	// chartNeutral 中性序列（成本）
	chartNeutral = "#5b6b73"
)

// 图表布局常量：宽度固定，报告在不同屏幕下按容器宽度缩放。
const (
	// chartWidth 图表画布宽度
	chartWidth = 640
	// chartLabelWidth 标签列宽度
	chartLabelWidth = 150
	// chartValueWidth 数值列宽度
	chartValueWidth = 96
	// chartRowHeight 单行高度
	chartRowHeight = 22
	// chartRowGap 行间距
	chartRowGap = 6
	// histogramHeight 直方图画布高度
	histogramHeight = 160
)

// Bar 是横向条形图的一行。
type Bar struct {
	// Label 行标签
	Label string
	// Value 数值
	Value float64
	// Color 填充色（为空时用主色）
	Color string
}

// StackSegment 是堆叠条的一段。
type StackSegment struct {
	// Label 段标签
	Label string
	// Value 数值
	Value float64
	// Color 填充色
	Color string
}

// HistogramBucket 是直方图的一个桶。
type HistogramBucket struct {
	// Label 桶标签
	Label string
	// Count 计数
	Count int
}

// barChartSVG 渲染横向条形图：按最大值归一化，数值超出正常范围时按 0 处理，避免负宽度与
// NaN 进入 SVG。
func barChartSVG(bars []Bar, format func(float64) string) template.HTML {
	if len(bars) == 0 {
		return ""
	}
	maxValue := 0.0
	for _, bar := range bars {
		if value := safeValue(bar.Value); value > maxValue {
			maxValue = value
		}
	}
	if maxValue <= 0 {
		maxValue = 1
	}
	barMax := chartWidth - chartLabelWidth - chartValueWidth
	height := len(bars) * (chartRowHeight + chartRowGap)
	var builder strings.Builder
	builder.WriteString(`<svg class="chart" viewBox="0 0 `)
	builder.WriteString(strconv.Itoa(chartWidth))
	builder.WriteString(` `)
	builder.WriteString(strconv.Itoa(height))
	builder.WriteString(`" role="img">`)
	for index, bar := range bars {
		y := index * (chartRowHeight + chartRowGap)
		value := safeValue(bar.Value)
		width := int(math.Round(value / maxValue * float64(barMax)))
		if width < 0 {
			width = 0
		}
		color := bar.Color
		if color == "" {
			color = chartPrimary
		}
		builder.WriteString(`<text class="chart-label" x="0" y="`)
		builder.WriteString(strconv.Itoa(y + 15))
		builder.WriteString(`">`)
		builder.WriteString(html.EscapeString(bar.Label))
		builder.WriteString(`</text><rect x="`)
		builder.WriteString(strconv.Itoa(chartLabelWidth))
		builder.WriteString(`" y="`)
		builder.WriteString(strconv.Itoa(y + 3))
		builder.WriteString(`" width="`)
		builder.WriteString(strconv.Itoa(width))
		builder.WriteString(`" height="`)
		builder.WriteString(strconv.Itoa(chartRowHeight - 6))
		builder.WriteString(`" rx="3" fill="`)
		builder.WriteString(color)
		builder.WriteString(`"></rect><text class="chart-value" x="`)
		builder.WriteString(strconv.Itoa(chartLabelWidth + barMax + 6))
		builder.WriteString(`" y="`)
		builder.WriteString(strconv.Itoa(y + 15))
		builder.WriteString(`">`)
		builder.WriteString(html.EscapeString(format(value)))
		builder.WriteString(`</text>`)
	}
	builder.WriteString(`</svg>`)
	return template.HTML(builder.String())
}

// stackedBarSVG 渲染单行堆叠条与图例：段值为 0 时跳过，总和为 0 时返回空字符串。
func stackedBarSVG(segments []StackSegment, format func(float64) string) template.HTML {
	total := 0.0
	for _, segment := range segments {
		total += safeValue(segment.Value)
	}
	if total <= 0 {
		return ""
	}
	barWidth := chartWidth
	var builder strings.Builder
	builder.WriteString(`<svg class="chart" viewBox="0 0 `)
	builder.WriteString(strconv.Itoa(chartWidth))
	builder.WriteString(` 56" role="img"><rect x="0" y="0" width="`)
	builder.WriteString(strconv.Itoa(barWidth))
	builder.WriteString(`" height="24" rx="4" fill="#eef1f5"></rect>`)
	offset := 0.0
	for _, segment := range segments {
		value := safeValue(segment.Value)
		if value <= 0 {
			continue
		}
		width := math.Round(value / total * float64(barWidth))
		color := segment.Color
		if color == "" {
			color = chartPrimary
		}
		builder.WriteString(`<rect x="`)
		builder.WriteString(strconv.Itoa(int(offset)))
		builder.WriteString(`" y="0" width="`)
		builder.WriteString(strconv.Itoa(int(width)))
		builder.WriteString(`" height="24" fill="`)
		builder.WriteString(color)
		builder.WriteString(`"></rect>`)
		offset += width
	}
	legendX := 0
	for _, segment := range segments {
		if safeValue(segment.Value) <= 0 {
			continue
		}
		color := segment.Color
		if color == "" {
			color = chartPrimary
		}
		builder.WriteString(`<rect x="`)
		builder.WriteString(strconv.Itoa(legendX))
		builder.WriteString(`" y="34" width="10" height="10" rx="2" fill="`)
		builder.WriteString(color)
		builder.WriteString(`"></rect><text class="chart-label" x="`)
		builder.WriteString(strconv.Itoa(legendX + 14))
		builder.WriteString(`" y="43">`)
		builder.WriteString(html.EscapeString(segment.Label + " " + format(safeValue(segment.Value))))
		builder.WriteString(`</text>`)
		legendX += 20 + len([]rune(segment.Label))*10 + 60
	}
	builder.WriteString(`</svg>`)
	return template.HTML(builder.String())
}

// histogramSVG 渲染直方图：桶计数为负时按 0 处理，最大计数为 0 时返回空字符串。
func histogramSVG(buckets []HistogramBucket) template.HTML {
	if len(buckets) == 0 {
		return ""
	}
	maxCount := 0
	for _, bucket := range buckets {
		if bucket.Count > maxCount {
			maxCount = bucket.Count
		}
	}
	if maxCount <= 0 {
		return ""
	}
	slot := chartWidth / len(buckets)
	barWidth := slot / 2
	plotHeight := histogramHeight - 40
	var builder strings.Builder
	builder.WriteString(`<svg class="chart" viewBox="0 0 `)
	builder.WriteString(strconv.Itoa(chartWidth))
	builder.WriteString(` `)
	builder.WriteString(strconv.Itoa(histogramHeight))
	builder.WriteString(`" role="img">`)
	for index, bucket := range buckets {
		count := bucket.Count
		if count < 0 {
			count = 0
		}
		height := int(math.Round(float64(count) / float64(maxCount) * float64(plotHeight)))
		x := index*slot + (slot-barWidth)/2
		y := plotHeight - height
		builder.WriteString(`<rect x="`)
		builder.WriteString(strconv.Itoa(x))
		builder.WriteString(`" y="`)
		builder.WriteString(strconv.Itoa(y))
		builder.WriteString(`" width="`)
		builder.WriteString(strconv.Itoa(barWidth))
		builder.WriteString(`" height="`)
		builder.WriteString(strconv.Itoa(height))
		builder.WriteString(`" rx="3" fill="`)
		builder.WriteString(chartPrimary)
		builder.WriteString(`"></rect><text class="chart-value" x="`)
		builder.WriteString(strconv.Itoa(x + barWidth/2))
		builder.WriteString(`" y="`)
		builder.WriteString(strconv.Itoa(y - 4))
		builder.WriteString(`" text-anchor="middle">`)
		builder.WriteString(strconv.Itoa(count))
		builder.WriteString(`</text><text class="chart-label" x="`)
		builder.WriteString(strconv.Itoa(x + barWidth/2))
		builder.WriteString(`" y="`)
		builder.WriteString(strconv.Itoa(plotHeight + 16))
		builder.WriteString(`" text-anchor="middle">`)
		builder.WriteString(html.EscapeString(bucket.Label))
		builder.WriteString(`</text>`)
	}
	builder.WriteString(`</svg>`)
	return template.HTML(builder.String())
}

// safeValue 把非有限数值收敛为 0：防止 NaN / Inf 参与归一化后写出非法 SVG。
func safeValue(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return value
}
