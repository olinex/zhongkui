// Package main 提供 zhongkui 的代码生成与辅助命令行：依据 search.toml 与模板生成搜索模型、
// 枚举字段绑定代码，并支持生成兜底 pcap 文件。
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"text/template"

	"github.com/go-playground/validator/v10"
	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	bench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
)

var (
	validate                  = validator.New(validator.WithRequiredStructEnabled())
	funcMaps template.FuncMap = template.FuncMap(map[string]any{
		"join":       strings.Join,
		"capitalize": serializer.Capitalize,
		// hasRequired 判断过滤字段集合中是否存在必选字段（binding 含 required）。
		// 存在时生成的 SearchIn.FilterBy 为非指针值类型，使必选校验在请求省略 filterBy 时同样生效。
		"hasRequired": func(fields []searchGenerateConfigFilterBy) bool {
			for _, field := range fields {
				if field.IsRequired() {
					return true
				}
			}
			return false
		},
	})
	// StringActions 定义字符串类型字段支持的过滤动作。
	StringActions map[string]any = map[string]any{
		"nil":   struct{}{},
		"nnil":  struct{}{},
		"eq":    struct{}{},
		"neq":   struct{}{},
		"pfx":   struct{}{},
		"npfx":  struct{}{},
		"ipfx":  struct{}{},
		"inpfx": struct{}{},
		"sfx":   struct{}{},
		"nsfx":  struct{}{},
		"isfx":  struct{}{},
		"insfx": struct{}{},
		"ctn":   struct{}{},
		"nctn":  struct{}{},
		"ictn":  struct{}{},
		"inctn": struct{}{},
	}
	// NumberActions 定义数值类型字段支持的过滤动作。
	NumberActions map[string]any = map[string]any{
		"nil":  struct{}{},
		"nnil": struct{}{},
		"eq":   struct{}{},
		"neq":  struct{}{},
		"lt":   struct{}{},
		"lte":  struct{}{},
		"gt":   struct{}{},
		"gte":  struct{}{},
	}
	// BooleanActions 定义布尔类型字段支持的过滤动作。
	BooleanActions = map[string]any{
		"nil":  struct{}{},
		"nnil": struct{}{},
		"eq":   struct{}{},
	}
	// HexUUIDActions 定义 serializer.HexUUID 类型支持的过滤动作。
	// UUID 为等值标识，仅支持精确匹配与不匹配。
	HexUUIDActions = map[string]any{
		"eq":  struct{}{},
		"neq": struct{}{},
	}
	// IPAddrActions 定义 serializer.IPv4Addr / IPv6Addr / IPAddr 类型支持的过滤动作。
	// IP 地址为等值标识，仅支持精确匹配与不匹配。
	IPAddrActions = map[string]any{
		"eq":  struct{}{},
		"neq": struct{}{},
	}
	// DatetimeActions 定义 time.Time 类型字段支持的过滤动作（复用数值动作）。
	DatetimeActions = NumberActions
	// DateActions 定义 serializer.DateOnly 类型字段支持的过滤动作（复用数值动作）。
	DateActions = NumberActions
	// TimeActions 定义 serializer.TimeOnly 类型字段支持的过滤动作（复用数值动作）。
	TimeActions = NumberActions
)

type searchGenerateConfigFilterBy struct {
	FieldName string   `toml:"fieldName" validate:"required"`
	FieldType string   `toml:"fieldType" validate:"required,oneof=string int uint int8 uint8 int16 uint16 int32 uint32 int64 uint64 float32 float64 bool time.Time serializer.TimeOnly serializer.DateOnly serializer.HexUUID serializer.IPv4Addr serializer.IPv6Addr serializer.IPAddr"`
	Column    string   `toml:"column"`
	Actions   []string `toml:"actions" validate:"required,oneof=eq neq pfx npfx ipfx inpfx sfx nsfx isfx insfx ctn nctn ictn inctn nil nnil lt lte gt gte"`
	Binding   string   `toml:"binding" validate:"required"`
	// TextValue 是否以文本形式传值：为 true 时生成的 GetValue 返回值的 String() 文本。
	// 用于 ClickHouse 原生 IPv4/IPv6 类型列的字符串隐式比较（列存二进制，比较时自动提升/转换）
	TextValue bool `toml:"textValue"`
}

// IsRequired 判断过滤字段是否为必选：由 binding 中的 required 标签表达，
// 不单独声明 required 键。必选字段生成的 FilterBy 字段为非指针并带 binding:"required"。
func (f searchGenerateConfigFilterBy) IsRequired() bool {
	for _, tag := range strings.Split(f.Binding, ",") {
		if strings.TrimSpace(tag) == "required" {
			return true
		}
	}
	return false
}

type searchGenerateConfigOrderBy struct {
	FieldName string `toml:"fieldName" validate:"required"`
	Column    string `toml:"column"`
	// Default 缺省排序的优先级与方向：0 表示不参与缺省排序；正数升序、负数降序；
	// 绝对值即排序优先级（1 最高），支持多级缺省排序，生成时按绝对值升序输出。
	// 同一搜索类型内 |Default| 不得重复（1 与 -1 视为重复），校验由 validateOrderByDefaults
	// 负责，违规时生成阶段报错退出（错误信息含搜索类型与冲突字段）。
	Default int `toml:"default"`
}

// searchGenerateConfigSelect 定义字段投影（selectFields）配置。
// FieldName 为输出 JSON 键（camelCase，与列表 Out 结构体字段一致），
// Column 为对应的数据库列名；两者共同构成字段投影的白名单。
type searchGenerateConfigSelect struct {
	FieldName string `toml:"fieldName" validate:"required"`
	Column    string `toml:"column"`
}

type searchGenerateItem struct {
	OrderByFields  []searchGenerateConfigOrderBy  `toml:"orderByFields"`
	FilterByFields []searchGenerateConfigFilterBy `toml:"filterByFields"`
	SelectFields   []searchGenerateConfigSelect   `toml:"selectFields"`
	// KeywordFields 可参与关键词（多列 OR）检索的白名单列，由 FilterByFields 中
	// fieldType 为 string 的字段派生，不作为 TOML 输入项。
	KeywordFields []searchGenerateConfigKeyword
}

// searchGenerateDefaultOrderBy 模板渲染用的缺省排序项：
// FieldName 为请求侧字段名，Order 为生成代码中排序方向编码（1 升序 / -1 降序），
// Priority 为声明的优先级（即 |default|，1 最高）。
type searchGenerateDefaultOrderBy struct {
	FieldName string
	Order     int
	Priority  int
}

// DefaultOrderBy 解析本搜索类型的缺省排序项：取 OrderByFields 中 default 非 0 的字段，
// 按 |default| 绝对值升序（优先级由高到低）返回；未声明缺省排序时返回空切片，
// 生成的 GetOrderBy 保持「未指定排序即不排序」的行为。
func (i searchGenerateItem) DefaultOrderBy() []searchGenerateDefaultOrderBy {
	defaults := make([]searchGenerateDefaultOrderBy, 0, len(i.OrderByFields))
	for _, field := range i.OrderByFields {
		if field.Default == 0 {
			continue
		}
		order, priority := 1, field.Default
		if field.Default < 0 {
			order, priority = -1, -field.Default
		}
		defaults = append(defaults, searchGenerateDefaultOrderBy{
			FieldName: field.FieldName,
			Order:     order,
			Priority:  priority,
		})
	}
	sort.Slice(defaults, func(a, b int) bool {
		return defaults[a].Priority < defaults[b].Priority
	})
	return defaults
}

// validateOrderByDefaults 校验缺省排序声明：同一搜索类型内 |default| 不得重复
// （1 与 -1 视为重复，否则多级排序的先后顺序无法确定）。
// 错误信息包含搜索类型与冲突字段，便于定位配置。
func validateOrderByDefaults(typeName string, fields []searchGenerateConfigOrderBy) error {
	declared := make(map[int]string, len(fields))
	for _, field := range fields {
		if field.Default == 0 {
			continue
		}
		priority := field.Default
		if priority < 0 {
			priority = -priority
		}
		if name, dup := declared[priority]; dup {
			return errors.Newf("search %s: duplicate default orderBy priority %d (%s, %s)",
				typeName, priority, name, field.FieldName)
		}
		declared[priority] = field.FieldName
	}
	return nil
}

// searchGenerateConfigKeyword 关键词检索白名单列：FieldName 为请求侧字段名，Column 为数据库列名，
// Actions 为该列在 search.toml 中声明的过滤动作（关键词条件只能使用其中一种）。
type searchGenerateConfigKeyword struct {
	FieldName string
	Column    string
	Actions   []string
}

type searchGenerateConfig struct {
	PackageName string
	TimeModule  bool                          `toml:"timeModule"`
	Searchs     map[string]searchGenerateItem `toml:"searchs"`
	// EnumFields 结构体字段与枚举类的绑定声明（search.toml 顶层 [[enums]] 数组）。
	// 按结构体类型名组织，其字段通过 set 引用枚举注册表已注册的类名（可选项由该来源定义）。
	// 与 Searchs 同属视图层声明式配置：经 enum_bindings.tmpl 渲染为 enum_bindings.go，
	// 输出字段绑定表（enumBindings），供 meta 自省（enumType）使用。
	EnumFields []enumGenerateConfigType `toml:"enums" validate:"dive"`
}

// enumGenerateConfigField 声明结构体中某个枚举字段与枚举类的绑定关系。
// Set 引用枚举注册表已注册的类名（取值空间固定的枚举由归属包就地声明并注册；业务注册表
// 来源的枚举由所属业务包经 RegisterSource 声明），可选项由 enum 注册表统一定义，本处仅作
// "字段 → 枚举类名"绑定。
type enumGenerateConfigField struct {
	Field string `toml:"field" validate:"required"`
	Set   string `toml:"set" validate:"required"`
}

// enumGenerateConfigType 声明某个视图层结构体类型的全部枚举字段。
// TypeName 必须与视图层结构体 reflect.Type.Name() 精确一致（含匿名嵌入字段
// 递归展开时也按外层结构体类型名匹配）。
type enumGenerateConfigType struct {
	TypeName string                    `toml:"typeName" validate:"required"`
	Fields   []enumGenerateConfigField `toml:"fields" validate:"required,min=1,dive"`
}

// enumGenerateTemplateData 是 enum_bindings.tmpl 的渲染数据：[[enums]] 声明展开为
// 字段绑定表，模板只负责输出而无需感知引用关系。
type enumGenerateTemplateData struct {
	PackageName string
	Types       []enumGenerateTemplateType
}

// enumGenerateTemplateType 模板渲染用的结构体类型声明。
type enumGenerateTemplateType struct {
	TypeName string
	Fields   []enumGenerateTemplateField
}

// enumGenerateTemplateField 模板渲染用的字段绑定声明，Set 为枚举类名。
type enumGenerateTemplateField struct {
	Field string
	Set   string
}

// hasContainsAction 判断过滤字段是否支持文本包含匹配（ctn / ictn）。
// 关键词白名单只收录这类字段：fts 的 tsvector 列不适用 LIKE，
// 仅支持 eq 的枚举 / 状态类字符串也不应进入自由文本检索。
func hasContainsAction(actions []string) bool {
	for _, action := range actions {
		if action == "ctn" || action == "ictn" {
			return true
		}
	}
	return false
}

func actionValidate(fieldType string, actions []string) error {
	for _, action := range actions {
		var allowActions map[string]any
		switch fieldType {
		case "string":
			allowActions = StringActions
		case "int", "uint", "int8", "uint8", "int16", "uint16", "int32", "uint32", "int64", "uint64", "float32", "float64":
			allowActions = NumberActions
		case "bool":
			allowActions = BooleanActions
		case "serializer.HexUUID":
			allowActions = HexUUIDActions
		case "serializer.IPv4Addr", "serializer.IPv6Addr", "serializer.IPAddr":
			allowActions = IPAddrActions
		case "time.Time":
			allowActions = DatetimeActions
		case "serializer.TimeOnly":
			allowActions = TimeActions
		case "serializer.DateOnly":
			allowActions = DateActions
		default:
			return errors.Newf("Invalid action: %s for %s type", action, fieldType)
		}
		if value := allowActions[action]; value != nil {
			continue
		}
	}
	return nil
}

var searchGenerateCmd = &cobra.Command{
	Use:   "search-generate",
	Short: "Generate search models",
	Run: func(cmd *cobra.Command, arg []string) {
		flags := cmd.Flags()
		packageName, err := flags.GetString("packageName")
		if err != nil {
			panic(fmt.Sprintf("Invalid package name: %v", err))
		}
		if packageName == "" {
			panic("package name is required")
		}
		tmplPath, err := flags.GetString("templatePath")
		if err != nil {
			panic(fmt.Sprintf("Invalid template path: %v", err))
		}
		if tmplPath == "" {
			panic("template path is required")
		}
		cfgPath, err := flags.GetString("configPath")
		if err != nil {
			panic(fmt.Sprintf("Invalid configs path: %v", err))
		}
		if cfgPath == "" {
			panic("configs path is required")
		}
		outputPath, err := flags.GetString("outputPath")
		if err != nil {
			panic(fmt.Sprintf("Invalid output path: %v", err))
		}
		if outputPath == "" {
			panic("output path is required")
		}
		enumBindingsTmplPath, err := flags.GetString("enumBindingsTemplatePath")
		if err != nil {
			panic(fmt.Sprintf("Invalid enum bindings template path: %v", err))
		}
		enumBindingsOutputPath, err := flags.GetString("enumBindingsOutputPath")
		if err != nil {
			panic(fmt.Sprintf("Invalid enum bindings output path: %v", err))
		}
		// 枚举绑定模板与输出路径须同时提供：仅当两者齐全时才生成 enum_bindings.go
		genEnum := enumBindingsTmplPath != "" && enumBindingsOutputPath != ""

		tempBytes, err := os.ReadFile(tmplPath)
		if err != nil {
			panic(fmt.Sprintf("Invalid template file: %v", err))
		}
		tmpl, err := template.New("search-generate").Funcs(funcMaps).Parse(string(tempBytes))
		if err != nil {
			panic(fmt.Sprintf("Invalid template file: %v", err))
		}
		var enumTmpl *template.Template
		if genEnum {
			enumBytes, err := os.ReadFile(enumBindingsTmplPath)
			if err != nil {
				panic(fmt.Sprintf("Invalid enum template file: %v", err))
			}
			enumTmpl, err = template.New("enum-generate").Parse(string(enumBytes))
			if err != nil {
				panic(fmt.Sprintf("Invalid enum template file: %v", err))
			}
		}
		cfgBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			panic(fmt.Sprintf("Invalid configs file: %v", err))
		}
		cfg := searchGenerateConfig{
			PackageName: packageName,
			TimeModule:  true,
		}
		// Searchs 与 EnumFields 分两次解析：go-toml 无法在同一文档中混排顶层命名表
		// （[XxxListGet]）与 [[enums]] 数组表，故：
		//   - EnumFields 经 wrapper 结构体直接解析（其余顶层表被宽松忽略）
		//   - Searchs 先按通用 map 解码、剔除 enums 键后回写再解析
		var enumsDoc struct {
			Enums []enumGenerateConfigType `toml:"enums"`
		}
		if err = toml.Unmarshal(cfgBytes, &enumsDoc); err != nil {
			panic(fmt.Sprintf("Invalid toml config: %v", err))
		}
		cfg.EnumFields = enumsDoc.Enums
		var doc map[string]any
		if err = toml.Unmarshal(cfgBytes, &doc); err != nil {
			panic(fmt.Sprintf("Invalid toml config: %v", err))
		}
		delete(doc, "enums")
		if searchBytes, err := toml.Marshal(doc); err != nil {
			panic(fmt.Sprintf("Invalid toml config: %v", err))
		} else if err = toml.Unmarshal(searchBytes, &cfg.Searchs); err != nil {
			panic(fmt.Sprintf("Invalid toml config: %v", err))
		}
		if err = validate.Struct(&cfg); err != nil {
			panic(fmt.Sprintf("Invalid configs: %v", err))
		}
		for fieldName, item := range cfg.Searchs {
			for i := range item.FilterByFields {
				field := &item.FilterByFields[i]
				if err = actionValidate(field.FieldType, field.Actions); err != nil {
					panic(fmt.Sprintf("Invalid action for field %s: %v", fieldName, err))
				}
			}
			// selectFields 必填校验：字段投影为接口层必需能力，每个搜索类型必须配置非空白名单
			if len(item.SelectFields) == 0 {
				panic(fmt.Sprintf("Search %s must define selectFields", fieldName))
			}
			// selectFields 校验：fieldName 非空（validate 已保证）且在同一类型内不得重复
			seenSelect := make(map[string]struct{}, len(item.SelectFields))
			for _, field := range item.SelectFields {
				if _, dup := seenSelect[field.FieldName]; dup {
					panic(fmt.Sprintf("Duplicate selectField %s in %s", field.FieldName, fieldName))
				}
				seenSelect[field.FieldName] = struct{}{}
			}
			// 关键词白名单由「文本列 + 支持包含匹配」的过滤字段派生：只有这类列才能安全地
			// 用 LIKE 做多列 OR 检索。排除 fts（tsvector 列不适用 LIKE）与仅支持 eq 的
			// 枚举 / 状态类字符串字段。
			item.KeywordFields = make([]searchGenerateConfigKeyword, 0, len(item.FilterByFields))
			for _, field := range item.FilterByFields {
				if field.FieldType != "string" || !hasContainsAction(field.Actions) {
					continue
				}
				item.KeywordFields = append(item.KeywordFields, searchGenerateConfigKeyword{
					FieldName: field.FieldName,
					Column:    field.Column,
					Actions:   field.Actions,
				})
			}
			// 缺省排序（orderByFields.default）校验：优先级不可重复，违规直接终止生成。
			// 缺省排序项本身由 searchGenerateItem.DefaultOrderBy 从 OrderByFields 解析，
			// 不依赖 map 值回写。
			if defaultErr := validateOrderByDefaults(fieldName, item.OrderByFields); defaultErr != nil {
				panic(fmt.Sprintf("Invalid configs: %v", defaultErr))
			}
			// 回写派生结果：range 得到的是 map 值副本，不回写则模板拿不到 KeywordFields
			cfg.Searchs[fieldName] = item
		}
		// 同一结构体类型内字段名去重，避免生成的枚举绑定表产生歧义；
		// [[enums]] 的 set 仅作为"字段 → 枚举类名"绑定引用，类可来自归属包的就地声明
		// 或业务包经 RegisterSource 声明的运行时类，故此处不校验 set 是否声明。
		templateTypes := make([]enumGenerateTemplateType, 0, len(cfg.EnumFields))
		for _, t := range cfg.EnumFields {
			seen := make(map[string]struct{}, len(t.Fields))
			templateFields := make([]enumGenerateTemplateField, 0, len(t.Fields))
			for _, f := range t.Fields {
				if _, dup := seen[f.Field]; dup {
					panic(fmt.Sprintf("Duplicate enum field %q in type %s", f.Field, t.TypeName))
				}
				seen[f.Field] = struct{}{}
				templateFields = append(templateFields, enumGenerateTemplateField{
					Field: f.Field,
					Set:   f.Set,
				})
			}
			templateTypes = append(templateTypes, enumGenerateTemplateType{
				TypeName: t.TypeName,
				Fields:   templateFields,
			})
		}
		outputFile, err := os.OpenFile(outputPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0644)
		if err != nil {
			panic(fmt.Sprintf("Invalid output file: %v", err))
		}
		err = tmpl.Execute(outputFile, cfg)
		if err != nil {
			outputFile.Close()
			panic(fmt.Sprintf("Failed to execute template: %v", err))
		}
		// 生成器必须确认内容已落盘：Close 失败说明输出可能被截断。
		if err := outputFile.Close(); err != nil {
			panic(fmt.Sprintf("Failed to close output file: %v", err))
		}
		// 可选：渲染枚举字段绑定表 enum_bindings.go（由 search.toml 的 [[enums]] 声明驱动）
		if !genEnum {
			return
		}
		enumOutputFile, err := os.OpenFile(enumBindingsOutputPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0644)
		if err != nil {
			panic(fmt.Sprintf("Invalid enum output file: %v", err))
		}
		defer func() {
			if err := enumOutputFile.Close(); err != nil {
				panic(fmt.Sprintf("Failed to close enum output file: %v", err))
			}
		}()
		err = enumTmpl.Execute(enumOutputFile, enumGenerateTemplateData{
			PackageName: packageName,
			Types:       templateTypes,
		})
		if err != nil {
			panic(fmt.Sprintf("Failed to execute enum bindings template: %v", err))
		}
	},
}

// RootCmd 是 api 命令行工具的根命令。
var RootCmd = &cobra.Command{
	Use:   "api",
	Short: "The seismograph api group command lines",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// Execute 执行根命令，出错时打印错误并退出进程。
func Execute() {
	if err := RootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

var genFallbackPcapCmd = &cobra.Command{
	Use:   "gen-fallback-pcap",
	Short: "Generate fallback pcap file",
	Run: func(cmd *cobra.Command, args []string) {
		flags := cmd.Flags()
		outputPath, err := flags.GetString("output")
		if err != nil {
			panic(fmt.Sprintf("Invalid output path: %v", err))
		}
		if outputPath == "" {
			panic("output path is required")
		}
		numPackets, err := flags.GetInt("numPackets")
		if err != nil {
			panic(fmt.Sprintf("Invalid numPackets: %v", err))
		}
		if err := bench.GenerateFallbackPcap(outputPath, numPackets); err != nil {
			panic(err)
		}
	},
}

func init() {
	flags := searchGenerateCmd.Flags()
	flags.String("packageName", "", "Package name")
	flags.String("templatePath", "", "Path to the template file")
	flags.String("configPath", "", "Path to the toml configs file")
	flags.String("outputPath", "", "Path to the directory where the models will be generated")
	// 枚举字段绑定表生成（可选）：同时提供时才渲染 enum_bindings.go，数据源为同一 configPath 的 [[enums]] 声明
	flags.String("enumBindingsTemplatePath", "", "Path to the enum bindings template file")
	flags.String("enumBindingsOutputPath", "", "Path where enum bindings will be generated")

	genFallbackFlags := genFallbackPcapCmd.Flags()
	genFallbackFlags.String("output", "", "Output path for the pcap file")
	genFallbackFlags.Int("numPackets", 0, "Number of packets to generate")

	RootCmd.AddCommand(searchGenerateCmd)
	RootCmd.AddCommand(genFallbackPcapCmd)
}

func main() {
	// 命令失败必须让进程以非零状态退出，避免生成失败被 CI 当成成功。
	if err := RootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
