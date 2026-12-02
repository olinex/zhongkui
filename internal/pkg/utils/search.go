package utils

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// FilterByOptionItem 定义了枚举过滤条件的可选值结构
// Title 为展示名的 i18n 键，由前端渲染时翻译
type FilterByOptionItem struct {
	Title string `json:"title"` // 展示名 i18n 键
	Value string `json:"value"` // 枚举值（与数据库存储值一致）
}

// FilterByOption 定义了过滤选项的配置结构
// 用于描述前端可以使用的过滤条件
type FilterByOption struct {
	Name    string                `json:"name"`              // 过滤条件名称，用于显示
	Type    string                `json:"type"`              // 数据类型，如 string、number、date、enum 等
	Actions []string              `json:"actions"`           // 支持的操作列表，如 eq、neq、ctn 等
	Options []*FilterByOptionItem `json:"options,omitempty"` // 枚举字段的下拉可选值列表（仅 Type 为 enum 时提供）
}

// SearchOptions 定义了搜索选项的配置结构
// 用于描述前端可以使用的排序和过滤配置
type SearchOptions struct {
	OrderBy       []string          `json:"orderBy"`       // 可排序的字段列表
	FilterBy      []*FilterByOption `json:"filterBy"`      // 可过滤的字段配置列表
	Fields        []string          `json:"fields"`        // 可投影（字段选择）的字段列表
	KeywordFields []string          `json:"keywordFields"` // 可参与关键词（多列 OR）检索的字段列表
}

// KeywordQuery 一次多列关键词检索的请求：Value 为关键字，Fields 为限定的「列 + 动作」列表
// （为空表示全部白名单列，动作取字段缺省动作）。组内条件以 OR 连接，
// 但整体与 filterBy 及调用方固定条件之间恒为 AND。
type KeywordQuery struct {
	// Value 搜索关键字，最长 256 字符
	Value string `json:"value" mapstructure:"value" binding:"max=256"`
	// Fields 限定的「列 + 动作」条件，为空表示全部白名单列，最多 32 项
	Fields []*KeywordFieldQuery `json:"fields" mapstructure:"fields" binding:"max=32,dive"`
}

// KeywordFieldQuery 关键词 OR 组中的单个条件：Name 为白名单列名，Action 为该列允许的过滤动作
// （缺省取字段缺省动作；未在字段 actions 中声明的动作会被忽略）。
type KeywordFieldQuery struct {
	// Name 白名单列名
	Name string `json:"name" mapstructure:"name" binding:"required,max=64"`
	// Action 该列允许的过滤动作，留空取字段缺省动作
	Action string `json:"action" mapstructure:"action" binding:"omitempty,max=16"`
}

// KeywordField 一个可参与关键词检索的白名单列。
// Name 为请求侧字段名（camelCase），Column 为数据库列名，Actions 为该列允许的过滤动作；
// 由生成器从支持包含匹配的 string 类型过滤字段派生。
type KeywordField struct {
	// Name 请求侧字段名（camelCase）
	Name string
	// Column 数据库列名
	Column string
	// Actions 该列允许的过滤动作集合
	Actions []string
}

// defaultKeywordAction 是关键词条件的缺省动作（包含匹配）。
const defaultKeywordAction = "ctn"

// ictnDefaultKeywordAction 缺省动作的兜底：字段只声明不区分大小写的包含匹配时使用。
const ictnDefaultKeywordAction = "ictn"

// OrderByItem 定义了排序项的接口
// 实现此接口的类型可以提供排序所需的字段信息
type OrderByItem interface {
	GetName() string   // 获取排序项名称
	GetColumn() string // 获取数据库列名
	GetOrder() string  // 获取排序方向（ASC/DESC）
}

// FilterByItem 定义了过滤项的接口
// 实现此接口的类型可以提供过滤所需的字段信息
type FilterByItem interface {
	GetName() string   // 获取过滤项名称
	GetColumn() string // 获取数据库列名
	GetAction() string // 获取过滤操作类型（如 eq、neq、ctn 等）
	GetValue() any     // 获取过滤值
}

// SearcherIn 定义了搜索输入参数的接口
// 实现此接口的类型可以提供搜索所需的所有参数
type SearcherIn interface {
	GetPage() uint                        // 获取页码（从1开始）
	GetPageSize() uint                    // 获取每页大小
	GetOrderBy() []OrderByItem            // 获取排序项列表
	GetFilterBy() map[string]FilterByItem // 获取过滤项映射表
	GetKeyword() *KeywordQuery            // 获取关键词检索请求（可为 nil）
	KeywordFields() []KeywordField        // 获取关键词检索白名单列
	GetOptions() *SearchOptions           // 获取搜索选项配置
}

// FieldProjector 可选接口：列表请求支持字段投影
// 实现此接口的类型可指定查询返回的字段列表
type FieldProjector interface {
	GetFields() []string            // 获取请求的投影字段（camelCase JSON 键，可为空）
	ResolveSelectColumns() []string // 解析为数据库列（白名单过滤、去重；fields 为空时返回 nil）
}

// ProjectorSearcher 字段投影搜索入参
// 组合 SearcherIn 与 FieldProjector，为 ProjectSearchItems 的入参契约：
// 列表接口入参必须同时具备搜索参数与字段投影能力。
type ProjectorSearcher interface {
	SearcherIn
	FieldProjector
}

// convertFilterClause 将过滤项转换为数据库查询条件
// item: 过滤项接口
// f: 数据库查询构建函数（Where 或 Or）
// 返回值：构建的数据库查询对象和可能的错误
// buildFilterExpression 把过滤项翻译为 SQL 片段与参数（不含 AND / OR 连接符）。
// 片段中的列名来自生成的过滤白名单，值一律走占位符绑定；由 convertFilterClause
// 与关键词 OR 组共用，避免动作语义在两条链路上出现第二份实现。
func buildFilterExpression(item FilterByItem) (string, []any, error) {
	column := item.GetColumn()
	action := item.GetAction()
	value := item.GetValue()

	switch action {
	case "eq": // 等于
		return column + " = ?", []any{value}, nil
	case "neq": // 不等于
		return column + " != ?", []any{value}, nil

	// 前缀匹配相关操作
	case "pfx", "npfx", "ipfx", "inpfx":
		v, ok := value.(string)
		if !ok {
			return "", nil, errors.Newf("Invalid value type: %T for action: %s", value, action)
		}
		switch action {
		case "pfx": // 前缀匹配（区分大小写）
			return column + " LIKE ?", []any{v + "%"}, nil
		case "npfx": // 非前缀匹配（区分大小写）
			return column + " NOT LIKE ?", []any{v + "%"}, nil
		case "ipfx": // 前缀匹配（不区分大小写）
			return column + " ILIKE ?", []any{v + "%"}, nil
		default: // inpfx：非前缀匹配（不区分大小写）
			return column + " NOT ILIKE ?", []any{v + "%"}, nil
		}

	// 后缀匹配相关操作
	case "sfx", "nsfx", "isfx", "insfx":
		v, ok := value.(string)
		if !ok {
			return "", nil, errors.Newf("Invalid value type: %T for action: %s", value, action)
		}
		switch action {
		case "sfx": // 后缀匹配（区分大小写）
			return column + " LIKE ?", []any{"%" + v}, nil
		case "nsfx": // 非后缀匹配（区分大小写）
			return column + " NOT LIKE ?", []any{"%" + v}, nil
		case "isfx": // 后缀匹配（不区分大小写）
			return column + " ILIKE ?", []any{"%" + v}, nil
		default: // insfx：非后缀匹配（不区分大小写）
			return column + " NOT ILIKE ?", []any{"%" + v}, nil
		}

	// 包含匹配相关操作
	case "ctn", "nctn", "ictn", "inctn":
		v, ok := value.(string)
		if !ok {
			return "", nil, errors.Newf("Invalid value type: %T for action: %s", value, action)
		}
		switch action {
		case "ctn": // 包含匹配（区分大小写）
			return column + " LIKE ?", []any{"%" + v + "%"}, nil
		case "nctn": // 不包含匹配（区分大小写）
			return column + " NOT LIKE ?", []any{"%" + v + "%"}, nil
		case "ictn": // 包含匹配（不区分大小写）
			return column + " ILIKE ?", []any{"%" + v + "%"}, nil
		default: // inctn：不包含匹配（不区分大小写）
			return column + " NOT ILIKE ?", []any{"%" + v + "%"}, nil
		}

	// 全文检索：column 须为 tsvector 列，按 plainto_tsquery('simple', ?) 匹配（多词按 AND 语义）
	case "fts":
		v, ok := value.(string)
		if !ok {
			return "", nil, errors.Newf("Invalid value type: %T for action: %s", value, action)
		}
		return column + " @@ plainto_tsquery('simple', ?)", []any{v}, nil

	case "nil": // 为空
		return column + " IS NULL", nil, nil
	case "nnil": // 不为空
		return column + " IS NOT NULL", nil, nil
	case "lt": // 小于
		return column + " < ?", []any{value}, nil
	case "lte": // 小于等于
		return column + " <= ?", []any{value}, nil
	case "gt": // 大于
		return column + " > ?", []any{value}, nil
	case "gte": // 大于等于
		return column + " >= ?", []any{value}, nil
	default:
		return "", nil, errors.Newf("Invalid action: %s", action)
	}
}

// convertFilterClause 将过滤项转换为数据库查询条件
// item: 过滤项接口
// f: 数据库查询构建函数（Where 或 Or）
// 返回值：构建的数据库查询对象和可能的错误
func convertFilterClause(item FilterByItem, f func(query any, args ...any) (tx *database.DB)) (*database.DB, error) {
	expr, args, err := buildFilterExpression(item)
	if err != nil {
		return nil, err
	}
	return f(expr, args...), nil
}

// injectAndFilterClauses 注入多个过滤条件，使用 AND 连接。
// 前端 filterBy 条件与调用方已固定在 builder 上的安全 / 业务条件恒为 AND 关系，
// 任何“把 filterBy 平铺成 OR”的写法都会让宽条件挤出窄条件，属越权缺陷。
// builder: 数据库查询构建器
// items: 过滤项映射表
// 返回值：构建的数据库查询对象和可能的错误
func injectAndFilterClauses(builder *database.DB, items map[string]FilterByItem) (*database.DB, error) {
	for _, item := range items {
		temp, err := convertFilterClause(item, builder.Where)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		builder = temp
	}
	return builder, nil
}

// injectKeywordGroup 把关键词按白名单列与逐列动作构造为单个 OR 组，再以 AND 挂到既有条件上。
// 白名单之外的列、未在列 actions 中声明的动作静默忽略（与字段投影对未知字段的处理一致）；
// value 去空白后为空、或没有命中任何合法条件时不注入任何条件。
// 白名单由生成器从 string 类型过滤字段派生，客户端无法指定任意列或动作。
// builder: 数据库查询构建器
// query: 关键词检索请求（可为 nil）
// fields: 该接口的可检索列白名单
// 返回值：构建的数据库查询对象和可能的错误
func injectKeywordGroup(builder *database.DB, query *KeywordQuery, fields []KeywordField) (*database.DB, error) {
	if query == nil {
		return builder, nil
	}
	value := strings.TrimSpace(query.Value)
	if value == "" {
		return builder, nil
	}
	allowed := make(map[string]KeywordField, len(fields))
	for _, field := range fields {
		allowed[field.Name] = field
	}
	wanted := query.Fields
	if len(wanted) == 0 {
		// 未限定列：全部白名单列各取缺省动作
		wanted = make([]*KeywordFieldQuery, 0, len(fields))
		for _, field := range fields {
			wanted = append(wanted, &KeywordFieldQuery{Name: field.Name})
		}
	}
	// 组内条件以 OR 拼接并整体加括号：即使当前 builder 尚无其它条件，也必须保持括号，
	// 否则后续追加的 AND 条件会因 SQL 优先级落到组内最后一个条件上（宽条件挤出窄条件）。
	// 列名来自生成的白名单、动作限定在该字段声明的 actions 内，值走占位符绑定。
	clauses := make([]string, 0, len(wanted))
	args := make([]any, 0, len(wanted))
	for _, want := range wanted {
		if want == nil {
			continue
		}
		field, ok := allowed[want.Name]
		if !ok {
			continue
		}
		action := strings.TrimSpace(want.Action)
		if action == "" {
			action = defaultActionOf(field.Actions)
		}
		// 字段未声明该动作时忽略该条件（与未知列静默忽略一致，避免越权构造组合）
		if action == "" || !hasAction(field.Actions, action) {
			continue
		}
		expr, exprArgs, err := buildFilterExpression(&keywordFilterItem{
			column: field.Column,
			action: action,
			value:  value,
		})
		if err != nil {
			return nil, errors.WithStack(err)
		}
		clauses = append(clauses, expr)
		args = append(args, exprArgs...)
	}
	if len(clauses) == 0 {
		return builder, nil
	}
	expr := strings.Join(clauses, " OR ")
	// 已有 WHERE 时由 GORM 在拼接 AND 时自动为整组加括号；否则必须显式加，
	// 避免“当前只有关键词条件”时生成无括号的顶层 OR，后被追加的 AND 条件抢先结合。
	if _, ok := builder.Statement.Clauses["WHERE"]; ok {
		return builder.Where(expr, args...), nil
	}
	return builder.Where("("+expr+")", args...), nil
}

// keywordFilterItem 把单个关键词条件适配为 FilterByItem，复用统一的动作 → SQL 翻译。
type keywordFilterItem struct {
	column string
	action string
	value  any
}

// GetName 返回关键词条件名称（与列名一致，仅用于接口实现）。
func (i *keywordFilterItem) GetName() string { return i.column }

// GetColumn 返回关键词条件对应的数据库列名。
func (i *keywordFilterItem) GetColumn() string { return i.column }

// GetAction 返回关键词条件的过滤动作。
func (i *keywordFilterItem) GetAction() string { return i.action }

// GetValue 返回关键词条件的比较值。
func (i *keywordFilterItem) GetValue() any { return i.value }

// defaultActionOf 返回字段的缺省关键词动作：优先区分大小写的包含匹配，其次不区分大小写的包含匹配。
func defaultActionOf(actions []string) string {
	if hasAction(actions, defaultKeywordAction) {
		return defaultKeywordAction
	}
	if hasAction(actions, ictnDefaultKeywordAction) {
		return ictnDefaultKeywordAction
	}
	return ""
}

// hasAction 判断字段声明的动作列表是否包含指定动作。
func hasAction(actions []string, action string) bool {
	for _, a := range actions {
		if a == action {
			return true
		}
	}
	return false
}

// injectOrderClauses 注入排序条件
// db: 数据库查询构建器
// items: 排序项列表
// 返回值：构建的数据库查询对象
func injectOrderClauses(db *database.DB, items []OrderByItem) *database.DB {
	temp := db
	for _, item := range items {
		column := item.GetColumn()
		order := item.GetOrder()
		temp = temp.Order(fmt.Sprintf("%s %s", column, order))
	}
	return temp
}

// resolveProjectionColumns 解析字段投影列
// searcher 未实现 FieldProjector 或投影字段为空时返回 nil（表示不执行投影）
func resolveProjectionColumns(searcher SearcherIn) []string {
	projector, ok := searcher.(FieldProjector)
	if !ok {
		return nil
	}
	return projector.ResolveSelectColumns()
}

// paginate 应用分页限制
// builder: 数据库查询构建器；searcher: 搜索输入参数接口
// 返回值：带分页限制的数据库查询构建器
func paginate(builder *database.DB, searcher SearcherIn) *database.DB {
	page := searcher.GetPage()
	pageSize := searcher.GetPageSize()
	return builder.Offset(int((page - 1) * pageSize)).Limit(int(pageSize))
}

// BuildSearchCondQuery 构建仅含过滤条件的查询前缀（无排序/分页/总数列）。
// 作为 BuildSearchCountQuery 与 BuildSearchDataQuery 共用的共享步骤，
// 供 ClickHouse 等大宽表列表接口使用：先以 count(*) 轻量统计总数，
// 避免 COUNT(*) OVER() 窗口函数在 LIMIT 前强制物化全部命中行的所有列。
//
// 条件之间恒为 AND：前端 filterBy、关键词 OR 组、调用方已固定在 builder 上的
// 命名空间 / 归属等安全条件三者互不覆盖，避免宽条件挤出窄条件造成越权。
//
// 以独立 Session 隔离构建链：GORM 的 clone:0 实例上 Where 会原地追加条件，
// 若调用方复用同一 db 实例先后构建 count 与 data 两条链，条件会被重复注入。
func BuildSearchCondQuery(db *database.DB, searcher SearcherIn) (*database.DB, error) {
	builder := db.Session(&gorm.Session{})
	builder, err := injectAndFilterClauses(builder, searcher.GetFilterBy())
	if err != nil {
		return nil, errors.WithStack(err)
	}
	builder, err = injectKeywordGroup(builder, searcher.GetKeyword(), searcher.KeywordFields())
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return builder, nil
}

// BuildSearchCountQuery 构建合并搜索查询（过滤 + 字段投影 + 排序 + 分页）。
// 单查询同时返回行数据与总数列（SELECT 恒含 COUNT(*) OVER() AS total），
// 供 PostgreSQL 等无窗口函数物化问题的列表接口使用。
func BuildSearchCountQuery(db *database.DB, searcher SearcherIn) (*database.DB, error) {
	builder, err := BuildSearchCondQuery(db, searcher)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 先注入 total 窗口列：无投影时直接返回 * + total
	builder = builder.Select("*, COUNT(*) OVER() AS total")
	// 字段投影：投影命中时替换为 投影列 + total，保持 total 契约不变（投影仅解析一次）
	if columns := resolveProjectionColumns(searcher); len(columns) > 0 {
		builder = builder.Select(append(columns, "COUNT(*) OVER() AS total"))
	}
	// 注入排序条件
	builder = injectOrderClauses(builder, searcher.GetOrderBy())
	// 添加分页限制
	return paginate(builder, searcher), nil
}

// BuildSearchDataQuery 构建数据查询（过滤 + 字段投影 + 排序 + 分页，无总数列）。
// 与 BuildSearchCountQuery 配套（拆分流程）：ORDER BY 命中 ClickHouse 排序键时可倒序读 + LIMIT 早停，
// 仅物化当前页行数据；总数由配套 count 查询提供，避免窗口函数全量物化。
func BuildSearchDataQuery(db *database.DB, searcher SearcherIn) (*database.DB, error) {
	builder, err := BuildSearchCondQuery(db, searcher)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 字段投影：投影命中时仅查询投影列（不含 total，总数由配套 count 查询提供）
	if columns := resolveProjectionColumns(searcher); len(columns) > 0 {
		builder = builder.Select(columns)
	}
	// 注入排序条件
	builder = injectOrderClauses(builder, searcher.GetOrderBy())
	// 添加分页限制
	return paginate(builder, searcher), nil
}

// TotalOut 定义了获取总数的接口
// 实现此接口的类型可以提供查询结果的总数
type TotalOut interface {
	GetTotal() uint // 获取总数
}

// BaseItemOut 定义了基础输出项结构
// 包含所有实体共有的字段
type BaseItemOut struct {
	ID        uint      `json:"id"`        // 主键ID
	CreatedAt time.Time `json:"createdAt"` // 创建时间
	UpdatedAt time.Time `json:"updatedAt"` // 更新时间
}

// BaseSoftDeleteItemOut 定义了软删除基础输出项结构
// 在 BaseItemOut 基础上添加了删除时间字段
type BaseSoftDeleteItemOut struct {
	BaseItemOut
	DeletedAt *time.Time `json:"deletedAt"` // 删除时间（软删除时使用）
}

// BaseTotalOut 定义了基础总数输出结构
// 用于嵌入到其他输出结构中
type BaseTotalOut struct {
	Total uint `json:"-"` // 总数（不序列化到JSON）
}

// GetTotal 获取总数
// 返回值：总数
func (o *BaseTotalOut) GetTotal() uint {
	if o == nil {
		return 0
	}
	return o.Total
}

// SearchOut 定义了搜索输出结构
// M: 实现了 TotalOut 接口的类型
type SearchOut[M TotalOut] struct {
	Total uint `json:"total"` // 总记录数
	Items []M  `json:"items"` // 当前页的记录列表
}

// NewSearchOut 创建新的搜索输出对象
// items: 查询结果列表
// 返回值：搜索输出对象指针
func NewSearchOut[M TotalOut](items []M) *SearchOut[M] {
	var total uint
	if len(items) == 0 {
		total = 0
	} else {
		// 从第一个元素获取总数
		total = items[0].GetTotal()
	}
	return &SearchOut[M]{
		Total: total,
		Items: items,
	}
}

// fieldIndexCache 缓存结构体类型到 JSON 键字段索引链的映射（reflect.Type → map[string][]int）
var fieldIndexCache sync.Map

// fieldIndexMap 获取或构建结构体类型的字段索引缓存
// 首次构建后经 sync.Map 缓存，避免重复遍历结构体字段
func fieldIndexMap(t reflect.Type) map[string][]int {
	if cached, ok := fieldIndexCache.Load(t); ok {
		return cached.(map[string][]int)
	}
	index := make(map[string][]int)
	buildFieldIndex(t, nil, index)
	actual, _ := fieldIndexCache.LoadOrStore(t, index)
	return actual.(map[string][]int)
}

// buildFieldIndex 递归构建 JSON 键到字段索引链的映射
// 匿名嵌入的 struct/指针 struct 字段递归展开；外层键优先，重复键仅保留先注册的浅层路径
// 无 json tag 的字段使用字段名（与 encoding/json 默认行为一致），json:"-" 字段跳过
func buildFieldIndex(t reflect.Type, prefix []int, index map[string][]int) {
	// 第一遍：注册直接字段（最浅层优先，外层键覆盖嵌入层）
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if isEmbeddedStruct(field) {
			continue // 匿名嵌入的 struct 字段留待第二遍展开
		}
		registerFieldKey(field, i, prefix, index)
	}
	// 第二遍：递归展开匿名嵌入的 struct/指针 struct 字段（不覆盖已注册的键）
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !isEmbeddedStruct(field) {
			continue
		}
		path := make([]int, 0, len(prefix)+1)
		path = append(path, prefix...)
		path = append(path, i)
		ft := field.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		buildFieldIndex(ft, path, index)
	}
}

// isEmbeddedStruct 判断字段是否为匿名嵌入的 struct/指针 struct
func isEmbeddedStruct(field reflect.StructField) bool {
	if !field.Anonymous {
		return false
	}
	ft := field.Type
	if ft.Kind() == reflect.Pointer {
		ft = ft.Elem()
	}
	return ft.Kind() == reflect.Struct
}

// registerFieldKey 解析字段的 JSON 键名并注册字段索引链
// 不可导出字段与 json:"-" 字段跳过；无 json tag 时使用字段名（与 encoding/json 默认行为一致）
func registerFieldKey(field reflect.StructField, i int, prefix []int, index map[string][]int) {
	// 不可导出字段不参与投影
	if field.PkgPath != "" {
		return
	}
	path := make([]int, 0, len(prefix)+1)
	path = append(path, prefix...)
	path = append(path, i)

	// 解析 JSON 键名
	name := field.Name
	if jsonTag, ok := field.Tag.Lookup("json"); ok {
		if idx := strings.Index(jsonTag, ","); idx != -1 {
			jsonTag = jsonTag[:idx]
		}
		switch jsonTag {
		case "-": // 显式忽略
			return
		case "": // 空 tag 名使用字段名（与 encoding/json 一致）
		default:
			name = jsonTag
		}
	}
	if _, exists := index[name]; !exists {
		index[name] = path
	}
}

// jsonMarshalerType json.Marshaler 接口类型
// 供 fieldByPath 末端解引用判断：指针接收器实现 MarshalJSON 的类型
// （如 serializer.Crypto）保留指针交由 encoding/json 触发自定义序列化，
// 避免解引用后退化为默认结构体序列化（unexported 字段被跳过，输出 {}）。
var jsonMarshalerType = reflect.TypeFor[json.Marshaler]()

// fieldByPath 按字段索引链从结构体取值
// 逐层解引用指针；中途或末端为 nil 指针时返回 nil；
// 末端指针类型实现 json.Marshaler 时保留指针原样返回。
func fieldByPath(v reflect.Value, path []int) any {
	for _, idx := range path {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return nil
			}
			v = v.Elem()
		}
		v = v.Field(idx)
	}
	// 末端解引用
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		if v.Type().Implements(jsonMarshalerType) {
			return v.Interface()
		}
		v = v.Elem()
	}
	return v.Interface()
}

// ProjectItemFields 按 JSON 键从列表输出项结构体中提取字段值，返回投影 map
// - 仅提取 fields 命中的 JSON 键；不强制包含 "id" 字段（前端未请求时不输出）
// - 跳过 json:"-" 字段与未知键；支持匿名嵌入结构体字段展开
// - 反射字段索引按 reflect.Type 缓存（sync.Map），避免重复遍历
func ProjectItemFields(out any, fields []string) map[string]any {
	result := make(map[string]any)
	if out == nil {
		return result
	}
	v := reflect.ValueOf(out)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return result
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return result
	}
	index := fieldIndexMap(v.Type())

	// 遍历请求字段（去重），仅放入命中的 JSON 键，未知键静默跳过
	seen := make(map[string]struct{}, len(fields))
	for _, key := range fields {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if path, ok := index[key]; ok {
			result[key] = fieldByPath(v, path)
		}
	}
	return result
}

// ProjectSearchItems 将行列表按请求字段投影为 map 项列表
// rows: 查询行（模型行或 Out 结构体）；searcher: 搜索入参（提供请求字段与投影白名单）
// newOut: 全字段映射函数（行 → 列表 Out，可为恒等函数）
// 请求字段为空时回退到全部白名单字段（GetOptions().Fields），
// 保证前端未指定 fields 时默认返回白名单全集，视图层无需自行判断。
func ProjectSearchItems[T any](rows []T, searcher ProjectorSearcher, newOut func(*T) any) []map[string]any {
	fields := searcher.GetFields()
	if len(fields) == 0 {
		if options := searcher.GetOptions(); options != nil {
			fields = options.Fields
		}
	}
	items := make([]map[string]any, 0, len(rows))
	for i := range rows {
		out := newOut(&rows[i])
		items = append(items, ProjectItemFields(out, fields))
	}
	return items
}

// SearchProjectedOut 定义了投影搜索输出结构（items 为字段投影 map）
type SearchProjectedOut struct {
	Total uint             `json:"total"` // 总记录数
	Items []map[string]any `json:"items"` // 当前页的记录列表（字段投影项）
}

// NewSearchProjectedOut 创建投影搜索输出对象
// total: 总记录数；items: 字段投影项列表
// 返回值：投影搜索输出对象指针
func NewSearchProjectedOut(total uint, items []map[string]any) *SearchProjectedOut {
	return &SearchProjectedOut{
		Total: total,
		Items: items,
	}
}
