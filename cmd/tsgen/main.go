// tsgen 依据后端契约生成前端类型声明：事件 / 内容块协议类型
// （web/src/apis/@types/ai-protocol.gen.ts）与动作 / 回合错误码常量
// （web/src/apis/@types/ai-enums.gen.ts）。协议类型与枚举只在后端声明一处，前端不再手写副本。
//
// 用法：
//
//	go run cmd/tsgen/main.go            # 生成并写入默认输出
//	go run cmd/tsgen/main.go -check     # 只校验生成物是否与注册表一致（漂移即失败）
//	go run cmd/tsgen/main.go -out path  # 写入指定文件
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"

	// 触发 models 的枚举注册，使契约注册表与枚举类在生成前已就绪。
	_ "zhongkuisec.com/zhongkui/internal/models"
)

// defaultOutput 是协议类型生成物的默认落点（相对仓库根目录）。
const defaultOutput = "web/src/apis/@types/ai-protocol.gen.ts"

// defaultEnumsOutput 是枚举常量生成物的默认落点（相对仓库根目录）。
const defaultEnumsOutput = "web/src/apis/@types/ai-enums.gen.ts"

// defaultSource 是协议声明文件，生成器据此补齐字段注释。
const defaultSource = "internal/domain/ai/contract/protocol.go"

// timeType 是 time.Time 的反射类型：前端按 RFC3339 字符串接收。
var timeType = reflect.TypeOf(time.Time{})

// generator 把注册表渲染为 TS 声明。
type generator struct {
	// named 是需要独立声明的 Go 结构体类型与其前端类型名。
	named map[reflect.Type]string
	// enums 是协议枚举类型。
	enums map[reflect.Type]contract.ProtocolEnum
	// docs 是「Go 结构体名 → 字段名 → 注释」索引。
	docs map[string]map[string]string
	// queue 是待声明的结构体类型，按注册顺序排列。
	queue []reflect.Type
	// declared 记录已排入队列的类型，避免重复声明。
	declared map[reflect.Type]bool
}

// main 解析参数并执行生成或漂移检查。
func main() {
	out := flag.String("out", defaultOutput, "协议类型生成物输出路径")
	enumsOut := flag.String("enums-out", defaultEnumsOutput, "枚举常量生成物输出路径")
	src := flag.String("src", defaultSource, "协议声明文件路径（用于补齐字段注释）")
	check := flag.Bool("check", false, "只校验生成物是否与注册表一致")
	flag.Parse()

	protocolContent, err := generate(*src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tsgen:", err)
		os.Exit(2)
	}
	enumsContent, err := generateEnums()
	if err != nil {
		fmt.Fprintln(os.Stderr, "tsgen:", err)
		os.Exit(2)
	}
	if *check {
		if !compare(*out, protocolContent) {
			os.Exit(1)
		}
		if !compare(*enumsOut, enumsContent) {
			os.Exit(1)
		}
		return
	}
	for path, content := range map[string][]byte{*out: protocolContent, *enumsOut: enumsContent} {
		if err := os.WriteFile(path, content, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "tsgen:", err)
			os.Exit(2)
		}
	}
}

// compare 校验某个生成物是否与注册表渲染结果一致，返回是否通过。
func compare(path string, content []byte) bool {
	existing, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tsgen: 读取生成物失败（请先运行 go run cmd/tsgen/main.go）：%v\n", err)
		return false
	}
	if !bytes.Equal(existing, content) {
		fmt.Fprintf(os.Stderr, "tsgen: %s 与契约注册表不一致，请运行 go run cmd/tsgen/main.go 重新生成\n", path)
		return false
	}
	return true
}

// generateEnums 依据枚举注册表渲染动作与回合错误码常量：前端按钮与错误分支改用这些常量，
// 后端新增取值时前端类型检查即可发现缺失。
func generateEnums() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("// 本文件由 cmd/tsgen 依据 internal/models/enum.go 的枚举注册表生成，禁止手改。\n")
	buf.WriteString("// 重新生成：go run cmd/tsgen/main.go；漂移检查：scripts/check.sh tsgen。\n")
	for _, item := range []struct {
		className string
		constName string
		typeName  string
		comment   string
	}{
		{
			className: "agentAction",
			constName: "AGENT_ACTION",
			typeName:  "AgentAction",
			comment:   "AGENT_ACTION 是 AI 助手动作常量：前端按钮提交的动作名直接引用这里，禁止手写字面量。",
		},
		{
			className: "agentTurnErrorCode",
			constName: "AGENT_TURN_ERROR_CODE",
			typeName:  "AgentTurnErrorCode",
			comment:   "AGENT_TURN_ERROR_CODE 是回合错误码常量：前端据 code 区分重试 / 超限 / 供应商错误等终态。",
		},
	} {
		class, ok := enum.Get(item.className)
		if !ok || len(class.Entries) == 0 {
			return nil, fmt.Errorf("tsgen: enum class %q is not registered", item.className)
		}
		buf.WriteString("\n// " + item.comment + "\n")
		fmt.Fprintf(&buf, "export const %s = {\n", item.constName)
		for _, entry := range class.Entries {
			fmt.Fprintf(&buf, "  %s: %q,\n", camelName(entry.Key), entry.Value)
		}
		buf.WriteString("} as const;\n")
		fmt.Fprintf(&buf, "\n// %s 是 %s 的取值联合。\n", item.typeName, item.constName)
		fmt.Fprintf(&buf, "export type %s = (typeof %s)[keyof typeof %s];\n", item.typeName, item.constName, item.constName)
	}
	return buf.Bytes(), nil
}

// camelName 把枚举 key（点分或下划线分隔）转为常量成员名，如 approval.decide → approvalDecide。
func camelName(key string) string {
	parts := strings.FieldsFunc(key, func(r rune) bool { return r == '.' || r == '_' || r == '-' })
	if len(parts) == 0 {
		return key
	}
	for i := 1; i < len(parts); i++ {
		if parts[i] == "" {
			continue
		}
		parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
	}
	return strings.Join(parts, "")
}

// generate 渲染完整的生成物内容。
func generate(srcPath string) ([]byte, error) {
	docs, err := loadDocs(srcPath)
	if err != nil {
		return nil, err
	}
	g := &generator{
		named:    make(map[reflect.Type]string),
		enums:    make(map[reflect.Type]contract.ProtocolEnum),
		docs:     docs,
		declared: make(map[reflect.Type]bool),
	}
	for _, item := range contract.ProtocolEnums {
		g.enums[reflect.TypeOf(item.Value)] = item
	}
	for _, item := range contract.ProtocolTypes {
		if err := g.enqueue(reflect.TypeOf(item.Value), item.TSName); err != nil {
			return nil, err
		}
	}
	for _, item := range contract.ProtocolEvents {
		if err := g.enqueue(reflect.TypeOf(item.Payload), item.TSName); err != nil {
			return nil, err
		}
	}
	for _, item := range contract.ProtocolBlocks {
		if err := g.enqueue(reflect.TypeOf(item.Payload), item.TSName); err != nil {
			return nil, err
		}
	}

	var buf bytes.Buffer
	buf.WriteString("// 本文件由 cmd/tsgen 依据 internal/domain/ai/contract/protocol.go 的注册表生成，禁止手改。\n")
	buf.WriteString("// 重新生成：go run cmd/tsgen/main.go；漂移检查：scripts/check.sh tsgen。\n")
	g.writeVersion(&buf)
	g.writeEnums(&buf)
	for len(g.queue) > 0 {
		item := g.queue[0]
		g.queue = g.queue[1:]
		if err := g.writeInterface(&buf, item, g.named[item]); err != nil {
			return nil, err
		}
	}
	g.writeBlockUnion(&buf)
	if err := g.writeEventEnvelope(&buf); err != nil {
		return nil, err
	}
	g.writeEventMap(&buf)
	return buf.Bytes(), nil
}

// loadDocs 解析协议声明文件，建立结构体字段注释索引。
func loadDocs(path string) (map[string]map[string]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s failed: %w", path, err)
	}
	docs := make(map[string]map[string]string)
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
			fields := make(map[string]string)
			for _, field := range structType.Fields.List {
				comment := commentText(field.Doc)
				if comment == "" {
					comment = commentText(field.Comment)
				}
				if comment == "" {
					continue
				}
				for _, name := range field.Names {
					fields[name.Name] = comment
				}
			}
			if len(fields) > 0 {
				docs[typeSpec.Name.Name] = fields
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

// enqueue 登记一个需要独立声明的结构体类型；同名重复登记视为错误配置。
func (g *generator) enqueue(t reflect.Type, tsName string) error {
	if t == nil {
		return errors.New("tsgen: registry entry has no type")
	}
	if existing, ok := g.named[t]; ok && existing != tsName {
		return fmt.Errorf("tsgen: type %s is registered with two TS names: %s / %s", t, existing, tsName)
	}
	g.named[t] = tsName
	if !g.declared[t] {
		g.declared[t] = true
		g.queue = append(g.queue, t)
	}
	return nil
}

// writeVersion 写出协议版本常量。
func (g *generator) writeVersion(buf *bytes.Buffer) {
	buf.WriteString("\n// ASSISTANT_EVENT_VERSION 当前协议版本；破坏性变更时递增。\n")
	fmt.Fprintf(buf, "export const ASSISTANT_EVENT_VERSION = %d as const;\n", contract.ProtocolVersion)
	buf.WriteString("\n// ASSISTANT_UNSUPPORTED_BLOCK_LABEL_KEY 未知内容块的降级提示文案键。\n")
	fmt.Fprintf(buf, "export const ASSISTANT_UNSUPPORTED_BLOCK_LABEL_KEY = %q;\n", contract.UnsupportedBlockLabelKey)
}

// writeEnums 写出枚举的字面量联合类型。
func (g *generator) writeEnums(buf *bytes.Buffer) {
	for _, item := range contract.ProtocolEnums {
		valueType := reflect.TypeOf(item.Value)
		fmt.Fprintf(buf, "\n// %s 是枚举类型 %s 的取值空间。\nexport type %s =\n", item.TSName, valueType.Name(), item.TSName)
		for i, value := range item.Values {
			suffix := ""
			if i == len(item.Values)-1 {
				suffix = ";"
			}
			fmt.Fprintf(buf, "  | %q%s\n", value, suffix)
		}
	}
}

// writeInterface 写出一个结构体类型的 TS interface，并把其中引用的未登记结构体排入队列。
func (g *generator) writeInterface(buf *bytes.Buffer, t reflect.Type, tsName string) error {
	if t.Kind() != reflect.Struct {
		return fmt.Errorf("tsgen: %s is not a struct (%s)", t, t.Kind())
	}
	name := t.Name()
	fields, err := g.renderFields(t, name)
	if err != nil {
		return err
	}
	if len(fields) == 0 {
		// 无字段载荷：用空对象类型表达，避免生成空 interface（其可赋值范围远大于空载荷）。
		fmt.Fprintf(buf, "\n// %s 对应 contract.%s（无字段）。\nexport type %s = Record<string, never>;\n", tsName, name, tsName)
		return nil
	}
	fmt.Fprintf(buf, "\n// %s 对应 contract.%s。\nexport interface %s {\n", tsName, name, tsName)
	for _, field := range fields {
		for _, line := range field.comment {
			fmt.Fprintf(buf, "  // %s\n", line)
		}
		fmt.Fprintf(buf, "  %s%s: %s;\n", field.name, field.optional, field.tsType)
	}
	buf.WriteString("}\n")
	return nil
}

// tsField 是一个待写出的 TS 字段。
type tsField struct {
	// name 是 JSON 字段名。
	name string
	// optional 是可选标记（空串或 "?"）。
	optional string
	// tsType 是该字段的 TS 类型。
	tsType string
	// comment 是该字段的注释行。
	comment []string
}

// renderFields 渲染结构体字段：跳过 json:"-"，展平嵌入结构体的提升字段。
func (g *generator) renderFields(t reflect.Type, structName string) ([]tsField, error) {
	var out []tsField
	for _, field := range reflect.VisibleFields(t) {
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			continue
		}
		if field.PkgPath != "" {
			continue
		}
		name, optional := jsonField(field)
		if name == "" {
			continue
		}
		tsType, err := g.tsType(field.Type, structName+"."+field.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, tsField{
			name:     name,
			optional: optional,
			tsType:   tsType,
			comment:  commentLines(g.docs[structName][field.Name]),
		})
	}
	return out, nil
}

// jsonField 解析 JSON 字段名与可选标记；json:"-" 返回空名。
func jsonField(field reflect.StructField) (string, string) {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", ""
	}
	parts := strings.Split(tag, ",")
	name := parts[0]
	if name == "" {
		name = field.Name
	}
	optional := ""
	for _, flag := range parts[1:] {
		if flag == "omitempty" {
			optional = "?"
		}
	}
	if field.Type.Kind() == reflect.Ptr {
		optional = "?"
	}
	return name, optional
}

// commentLines 把单行注释按句读切成便于阅读的短行。
func commentLines(comment string) []string {
	if comment == "" {
		return nil
	}
	return []string{comment}
}

// tsType 把 Go 类型映射为 TS 类型。
func (g *generator) tsType(t reflect.Type, context string) (string, error) {
	if item, ok := g.enums[t]; ok {
		return item.TSName, nil
	}
	if tsName, ok := g.named[t]; ok {
		return tsName, nil
	}
	switch t.Kind() {
	case reflect.Ptr:
		return g.tsType(t.Elem(), context)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return "string", nil
		}
		elem, err := g.tsType(t.Elem(), context+"[]")
		if err != nil {
			return "", err
		}
		return elem + "[]", nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return "", fmt.Errorf("tsgen: map key of %s is not a string (%s)", context, t.Key())
		}
		elem, err := g.tsType(t.Elem(), context+"{}")
		if err != nil {
			return "", err
		}
		return "Record<string, " + elem + ">", nil
	case reflect.String:
		return "string", nil
	case reflect.Bool:
		return "boolean", nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "number", nil
	case reflect.Interface:
		return "unknown", nil
	case reflect.Struct:
		if t == timeType {
			return "string", nil
		}
		return g.inlineStruct(t, context)
	default:
		return "", fmt.Errorf("tsgen: unsupported Go type %s (%s)", t, context)
	}
}

// inlineStruct 渲染未登记为独立类型的匿名结构体。
func (g *generator) inlineStruct(t reflect.Type, context string) (string, error) {
	fields, err := g.renderFields(t, t.Name())
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		parts = append(parts, field.name+field.optional+": "+field.tsType)
	}
	return "{ " + strings.Join(parts, "; ") + " }", nil
}

// writeBlockUnion 写出内容块的可辨识联合类型。
func (g *generator) writeBlockUnion(buf *bytes.Buffer) {
	buf.WriteString("\n// AssistantBlock 是一块内容：kind 与 payload 一一对应（见 contract.ProtocolBlocks）。\nexport type AssistantBlock =\n")
	for i, item := range contract.ProtocolBlocks {
		suffix := ""
		if i == len(contract.ProtocolBlocks)-1 {
			suffix = ";"
		}
		fmt.Fprintf(buf, "  | { kind: %q; payload: %s }%s\n", string(item.Kind), item.TSName, suffix)
	}
}

// writeEventEnvelope 写出事件信封：载荷为泛型参数，type 收窄为事件类型联合。
func (g *generator) writeEventEnvelope(buf *bytes.Buffer) error {
	buf.WriteString("\n// AssistantEvent 是单条 SSE 事件信封：data 行的 JSON 形状。\nexport interface AssistantEvent<T = unknown> {\n")
	eventType := reflect.TypeOf(contract.Event{})
	for _, field := range reflect.VisibleFields(eventType) {
		if field.PkgPath != "" {
			continue
		}
		name, optional := jsonField(field)
		if name == "" {
			continue
		}
		var tsType string
		switch name {
		case "v":
			tsType = "typeof ASSISTANT_EVENT_VERSION"
		case "type":
			tsType = "AssistantEventType"
		case "payload":
			// 信封的 payload 在 Go 侧带 omitempty，但每条事件都携带载荷（空载荷为 {}），
			// 故前端按必填声明，避免收窄后仍需处理 undefined。
			tsType = "T"
			optional = ""
		default:
			var err error
			tsType, err = g.tsType(field.Type, "Event."+field.Name)
			if err != nil {
				return err
			}
		}
		for _, line := range commentLines(g.docs["Event"][field.Name]) {
			fmt.Fprintf(buf, "  // %s\n", line)
		}
		fmt.Fprintf(buf, "  %s%s: %s;\n", name, optional, tsType)
	}
	buf.WriteString("}\n")
	return nil
}

// writeEventMap 写出事件类型 → 载荷类型的映射与联合类型。
func (g *generator) writeEventMap(buf *bytes.Buffer) {
	buf.WriteString("\n// AssistantEventPayloadMap 事件类型到载荷类型的映射。\nexport interface AssistantEventPayloadMap {\n")
	for _, item := range contract.ProtocolEvents {
		fmt.Fprintf(buf, "  %q: %s;\n", string(item.Type), item.TSName)
	}
	buf.WriteString("}\n")
	buf.WriteString("\n// AssistantEventOf 指定类型的事件：type 与 payload 同时收窄。\n")
	buf.WriteString("export type AssistantEventOf<T extends AssistantEventType> = AssistantEvent<\n")
	buf.WriteString("  AssistantEventPayloadMap[T]\n> & { type: T };\n")
	buf.WriteString("\n// AssistantEventUnion 全部事件的联合类型，供解析器穷举分派。\n")
	buf.WriteString("export type AssistantEventUnion = {\n  [K in AssistantEventType]: AssistantEventOf<K>;\n}[AssistantEventType];\n")
}
