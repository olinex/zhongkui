// paramsgen 依据 AI 参数注册表（internal/domain/ai/config 的 Settings / Specs）同步出厂 fixture 与
// 双语 i18n 骨架：出厂值行按注册表顺序重排并保留既有取值，缺失参数补占位行；语言文件补齐缺失的
// param.<Key>.label / param.<Key>.comment 骨架。新增参数后运行本命令，而不是手抄三处。
//
// 用法：
//
//	go run cmd/paramsgen/main.go           # 同步 fixture 与两份语言文件
//	go run cmd/paramsgen/main.go -check    # 只校验三者是否与注册表一致（漂移即失败）
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
)

const (
	// defaultFixture 是参数出厂值种子文件。
	defaultFixture = "internal/migrations/core/002_fixtures.sql"
	// defaultZhLocale 是中文文案文件。
	defaultZhLocale = "internal/pkg/translate/locales/zh-Hans.toml"
	// defaultEnLocale 是英文文案文件。
	defaultEnLocale = "internal/pkg/translate/locales/en.toml"
	// defaultSource 是参数注册表声明文件，用于补齐文案骨架。
	defaultSource = "internal/domain/ai/config/settings.go"
)

// skeletonMarker 标记由本命令追加的文案骨架段，便于人工定位补全。
const skeletonMarker = "# 参数文案骨架（由 cmd/paramsgen 依据注册表生成，正文需人工补全）"

// singleRowPattern 匹配单行取值行：('key', 'value')。
var singleRowPattern = regexp.MustCompile(`^\s*\('([^']+)',\s*'(.*)'\)?,?$`)

// keyPattern 从行内取出参数键。
var keyPattern = regexp.MustCompile(`'([^']+)'`)

// localeKeyPattern 匹配语言文件中的 param 文案表头。
var localeKeyPattern = regexp.MustCompile(`(?m)^\[param\.([^\]]+)\]$`)

// main 解析参数并执行同步或漂移检查。
func main() {
	fixture := flag.String("fixture", defaultFixture, "参数出厂值种子文件")
	zh := flag.String("zh", defaultZhLocale, "中文文案文件")
	en := flag.String("en", defaultEnLocale, "英文文案文件")
	src := flag.String("source", defaultSource, "参数注册表声明文件（用于补齐文案骨架）")
	check := flag.Bool("check", false, "只校验三份产物是否与注册表一致")
	flag.Parse()

	docs, err := loadDocs(*src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "paramsgen:", err)
		os.Exit(2)
	}
	targets := []struct {
		path string
		sync func([]byte, map[string]string) ([]byte, error)
	}{
		{path: *fixture, sync: func(content []byte, _ map[string]string) ([]byte, error) { return syncFixture(content) }},
		{path: *zh, sync: func(content []byte, docs map[string]string) ([]byte, error) {
			return syncLocale(content, docs, true)
		}},
		{path: *en, sync: func(content []byte, docs map[string]string) ([]byte, error) {
			return syncLocale(content, docs, false)
		}},
	}
	for _, target := range targets {
		content, err := os.ReadFile(target.path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "paramsgen:", err)
			os.Exit(2)
		}
		synced, err := target.sync(content, docs)
		if err != nil {
			fmt.Fprintf(os.Stderr, "paramsgen: %s: %v\n", target.path, err)
			os.Exit(2)
		}
		if *check {
			if !bytes.Equal(content, synced) {
				fmt.Fprintf(os.Stderr, "paramsgen: %s 与参数注册表不一致，请运行 go run cmd/paramsgen/main.go\n", target.path)
				os.Exit(1)
			}
			continue
		}
		if bytes.Equal(content, synced) {
			continue
		}
		if err := os.WriteFile(target.path, synced, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "paramsgen:", err)
			os.Exit(2)
		}
		fmt.Printf("paramsgen: 已同步 %s\n", target.path)
	}
}

// syncFixture 按注册表顺序重排 agent_params 的 VALUES 行：既有取值原样保留，缺失参数补占位值，
// 注册表未声明的多余键视为错误（避免静默丢弃脏数据）。
func syncFixture(content []byte) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	start, end := -1, -1
	// 先定位 agent_params 的 INSERT 头，再取其后的 VALUES 块，避免命中文件内其他 VALUES 段。
	for i, line := range lines {
		if strings.TrimSpace(line) == "INSERT INTO agent_params (key, value, default_value)" {
			for j := i + 1; j < len(lines); j++ {
				if strings.TrimSpace(lines[j]) == "FROM (VALUES" {
					start = j
					break
				}
			}
			break
		}
	}
	if start >= 0 {
		for i := start + 1; i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), ") AS v(key, value)") {
				end = i
				break
			}
		}
	}
	if start < 0 || end < 0 {
		return nil, fmt.Errorf("agent_params VALUES block not found")
	}
	rows, err := parseRows(lines[start+1 : end])
	if err != nil {
		return nil, err
	}
	values := make(map[string]row, len(rows))
	for _, item := range rows {
		if _, dup := values[item.key]; dup {
			return nil, fmt.Errorf("duplicate fixture key %q", item.key)
		}
		values[item.key] = item
	}
	declared := make(map[string]struct{}, len(config.Specs))
	ordered := make([]row, 0, len(config.Specs))
	for _, spec := range config.Specs {
		declared[spec.Key] = struct{}{}
		item, ok := values[spec.Key]
		if !ok {
			item = row{key: spec.Key, rawValue: placeholderValue(spec)}
		}
		ordered = append(ordered, item)
	}
	for key := range values {
		if _, ok := declared[key]; !ok {
			return nil, fmt.Errorf("fixture seeds undeclared parameter %q", key)
		}
	}
	rebuilt := make([]string, 0, len(ordered)*4)
	rebuilt = append(rebuilt, lines[:start+1]...)
	rebuilt = append(rebuilt, renderRows(ordered)...)
	rebuilt = append(rebuilt, lines[end:]...)
	return []byte(strings.Join(rebuilt, "\n")), nil
}

// row 是 fixture 中的一行参数出厂值：键与原始取值文本（单行字面量或多行 $$ 块）。
type row struct {
	// key 参数键。
	key string
	// rawValue 取值原文，多行时保留内部换行。
	rawValue string
	// multiline 标记原行是否为展开写法：展开写法保持多行，紧凑写法保持单行。
	multiline bool
}

// parseRows 解析 VALUES 行块：单行取值行与多行取值行两种形态。
func parseRows(lines []string) ([]row, error) {
	var rows []row
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		if trimmed == "(" {
			keyLine := strings.TrimSpace(lines[i+1])
			match := keyPattern.FindStringSubmatch(keyLine)
			if match == nil {
				return nil, fmt.Errorf("row at line %d has no key", i)
			}
			var valueLines []string
			j := i + 2
			for ; j < len(lines); j++ {
				closing := strings.TrimSpace(lines[j])
				if closing == ")" || closing == ")," {
					break
				}
				valueLines = append(valueLines, lines[j])
			}
			if j >= len(lines) {
				return nil, fmt.Errorf("row for %q has no closing parenthesis", match[1])
			}
			rows = append(rows, row{key: match[1], rawValue: strings.Join(valueLines, "\n"), multiline: true})
			i = j
			continue
		}
		match := singleRowPattern.FindStringSubmatch(lines[i])
		if match == nil {
			continue
		}
		rows = append(rows, row{key: match[1], rawValue: "'" + match[2] + "'"})
	}
	return rows, nil
}

// renderRows 渲染 VALUES 行：单行取值保持紧凑写法，多行取值展开。
func renderRows(rows []row) []string {
	out := make([]string, 0, len(rows)*4)
	for i, item := range rows {
		comma := ","
		if i == len(rows)-1 {
			comma = ""
		}
		if item.multiline {
			out = append(out, "    (", "        '"+item.key+"',")
			out = append(out, strings.Split(item.rawValue, "\n")...)
			out = append(out, "    )"+comma)
			continue
		}
		out = append(out, "    ('"+item.key+"', "+item.rawValue+")"+comma)
	}
	return out
}

// placeholderValue 返回新增参数的占位出厂值：按参数类型给出可通过校验的最小字面量。
func placeholderValue(spec config.ParamSpec) string {
	switch spec.Kind {
	case config.ParamKindBool:
		return "'false'"
	case config.ParamKindInt, config.ParamKindFloat:
		return "'0'"
	case config.ParamKindText:
		return "$$$$"
	default:
		if len(spec.Options) > 0 {
			return "'" + spec.Options[0] + "'"
		}
		return "''"
	}
}

// syncLocale 为缺失的参数键追加中英双语文案骨架：中文用注册表字段注释生成，英文留待人工补全。
func syncLocale(content []byte, docs map[string]string, zh bool) ([]byte, error) {
	existing := make(map[string]struct{})
	for _, match := range localeKeyPattern.FindAllStringSubmatch(string(content), -1) {
		existing[match[1]] = struct{}{}
	}
	var missing strings.Builder
	count := 0
	for _, spec := range config.Specs {
		for _, suffix := range []string{"label", "comment"} {
			key := spec.Key + "." + suffix
			if _, ok := existing[key]; ok {
				continue
			}
			if count == 0 {
				missing.WriteString("\n" + skeletonMarker + "\n")
			}
			count++
			text := "TODO"
			if zh {
				comment := docs[fieldNameOf(spec.Key)]
				if suffix == "label" {
					text = shortLabel(comment)
				} else {
					text = comment
				}
				if text == "" {
					text = "TODO"
				}
			}
			fmt.Fprintf(&missing, "\n[param.%s]\nother = %q\n", key, text)
		}
	}
	if count == 0 {
		return content, nil
	}
	out := append(append([]byte(nil), content...), []byte(missing.String())...)
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	return out, nil
}

// fieldNameOf 由参数键尾段还原 Settings 字段名（首字母大写）。
func fieldNameOf(key string) string {
	tail := key[strings.LastIndex(key, ".")+1:]
	if tail == "" {
		return ""
	}
	return strings.ToUpper(tail[:1]) + tail[1:]
}

// shortLabel 取注释的首个短句作为标签骨架，超长时按 rune 截断。
func shortLabel(comment string) string {
	if comment == "" {
		return ""
	}
	label := comment
	for _, sep := range []string{"：", "，", "；", "。", "("} {
		if idx := strings.Index(label, sep); idx > 0 {
			label = label[:idx]
		}
	}
	runes := []rune(label)
	if len(runes) > 24 {
		runes = runes[:24]
	}
	return string(runes)
}

// loadDocs 解析参数注册表声明文件，建立「字段名 → 注释」索引。
func loadDocs(path string) (map[string]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s failed: %w", path, err)
	}
	docs := make(map[string]string)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			typeSpec, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			structType, ok := typeSpec.Type.(*ast.StructType)
			if !ok || structType.Fields == nil {
				continue
			}
			for _, field := range structType.Fields.List {
				comment := commentText(field.Doc)
				if comment == "" {
					comment = commentText(field.Comment)
				}
				if comment == "" {
					continue
				}
				for _, name := range field.Names {
					docs[name.Name] = comment
				}
			}
		}
	}
	return docs, nil
}

// commentText 把注释组压成单行文本。
func commentText(group *ast.CommentGroup) string {
	if group == nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(group.Text()), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, " ")
}
