// Package recognizer 把 HTTP API 识别引擎接入运行时：
// 提供流量匹配（入库前回填 API 归属）、批次学习（API 树随流量反馈生长）
// 与多实例快照同步（事件广播 + 分布式锁 + 完成屏障）。
package recognizer

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// reqHeaderNames、rspHeaderNames 在包初始化时解析一次：结构体字段名 → 头名。
// 键取 Go 字段名（如 ReqHdrConnection），值取去掉 ReqHdr/RspHdr 前缀后的头名；
// 头名只参与变体位图哈希，大小写与连字符不影响匹配，
// 只要求学习侧与匹配侧派生规则一致（树会跨批次复用，规则改动需重建树）。
var (
	reqHeaderNames = collectHeaderNames(reflect.TypeOf(network.HttpRequestHeaders{}), "ReqHdr")
	rspHeaderNames = collectHeaderNames(reflect.TypeOf(network.HttpResponseHeaders{}), "RspHdr")
)

// collectHeaderNames 从头宽表结构体解析出「字段名 → 头名」。
// 只收集字符串字段：数值字段（ContentLength、Age 等）的「未出现」与「值为 0」无法区分；
// 加密字段（Authorization、Cookie、SetCookie 等）读库后拿不到明文、无法判断是否为空，
// 若参与会让学习侧（读库）与匹配侧（内存明文）对同一流量得到不同的头名集合。
func collectHeaderNames(typ reflect.Type, prefix string) map[string]interface{} {
	names := make(map[string]interface{}, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !strings.HasPrefix(field.Name, prefix) || field.Type.Kind() != reflect.String {
			continue
		}
		names[field.Name] = strings.TrimPrefix(field.Name, prefix)
	}
	return names
}

// headerColumns 返回头宽表中参与头名派生的字段对应的数据库列名。
// 过滤条件与 collectHeaderNames 完全一致（仅字符串字段），保证学习窗口 SELECT 的列
// 与匹配侧建树所用的头名集合同源；字段缺少 gorm column 标签属编程错误，直接 panic 暴露。
func headerColumns(typ reflect.Type, prefix string) []string {
	columns := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !strings.HasPrefix(field.Name, prefix) || field.Type.Kind() != reflect.String {
			continue
		}
		column := gormColumnOf(field)
		if column == "" {
			panic(fmt.Sprintf("apitree recognizer: header field %s.%s has no gorm column tag", typ.Name(), field.Name))
		}
		columns = append(columns, column)
	}
	return columns
}

// gormColumnOf 返回字段 gorm 标签中的列名（column:xxx）；未声明时返回空串。
// 头宽表字段一律显式声明列名，避免 GORM 默认命名与本处推导分叉。
func gormColumnOf(field reflect.StructField) string {
	for part := range strings.SplitSeq(field.Tag.Get("gorm"), ";") {
		if column, ok := strings.CutPrefix(strings.TrimSpace(part), "column:"); ok {
			return strings.TrimSpace(column)
		}
	}
	return ""
}

// learnerQueryColumns 是 h1 批次学习窗口查询的列：匹配所需的基础字段 + 全部字符串头列。
// 头列由 headerColumns 从模型标签全量推导，与 headerNames 的头名集合同源：学习侧与实时匹配侧
// （内存全量头）看到同一组头名，同一 API 的相似度不会因头名缺失被结构性压低。
// 加密头列（含 req_extra_headers / rsp_extra_headers）不参与：类型非字符串，
// 且加密头本就不进入建树特征（见 collectHeaderNames 的过滤条件），学习与匹配两侧一致。
var learnerQueryColumns = func() []string {
	columns := []string{
		"tenant", "method", "scheme", "host", "path", "queries",
		"rsp_status_code", "timestamp", "created_at",
	}
	columns = append(columns, headerColumns(reflect.TypeOf(network.HttpRequestHeaders{}), "ReqHdr")...)
	columns = append(columns, headerColumns(reflect.TypeOf(network.HttpResponseHeaders{}), "RspHdr")...)
	return columns
}()

// headerNames 返回该条流量实际出现的头名：字段值非空即视为该头出现，
// 因此不区分「未捕获」与「空取值」。
func headerNames(headers any, fields map[string]interface{}) []string {
	value := reflect.ValueOf(headers).Elem()
	names := make([]string, 0, len(fields))
	for fieldName, headerName := range fields {
		if value.FieldByName(fieldName).String() != "" {
			names = append(names, headerName.(string))
		}
	}
	return names
}

// decodeQueries 把持久化的查询参数 JSON 还原为 url.Values。
// 内容非法时返回 nil（匹配/学习按无查询参数处理，不阻断主流程）。
func decodeQueries(raw []byte) url.Values {
	if len(raw) == 0 {
		return nil
	}
	var queries map[string][]string
	if err := json.Unmarshal(raw, &queries); err != nil {
		return nil
	}
	return url.Values(queries)
}

// Input 是 API 识别引擎的最小输入：一条流量中参与建树与匹配的字段集合。
// h1（http_transports）与 h2（http2_transports）的落库模型分别经 HTTP1Input / HTTP2Input
// 适配成本结构后进入同一套算法，匹配与学习两侧共用 ToTransport，
// 保证同一条流量在两侧得到一致的树结构。
// 协议是 API 身份的一部分：同一路径模板在 http1 与 http2 下成为两个独立 API，
// 协议节点匹配失败即视为未识别，不跨协议回退。
type Input struct {
	// Tenant 流量所属租户；租户由采集入口与数据库约束保证非空，引擎不再重复校验
	Tenant string
	// Protocol 流量所属协议标识，取 models.ProtocolHTTP1 或 models.ProtocolHTTP2
	Protocol models.Protocol
	// Method HTTP 请求方法，如 GET、POST
	Method models.HTTPMethod
	// Scheme 请求协议方案（http / https），缺失时由适配函数按服务端端口回退推断
	Scheme string
	// Host 主机名或 IP，h2 取 :authority 伪头
	Host string
	// Path 请求路径（不含查询串），为空按 "/" 处理
	Path string
	// Queries 查询参数，nil 表示无查询参数
	Queries url.Values
	// StatusCode 响应状态码，0 表示无响应（无法参与状态码层匹配）
	StatusCode uint64
	// ReqHeaderNames 请求头名，参与建树的名称集合节点
	ReqHeaderNames []string
	// RspHeaderNames 响应头名，参与建树的名称集合节点
	RspHeaderNames []string
	// ReqTime 请求发生时间，用于记录节点创建时间与最后命中时间
	ReqTime time.Time
}

// HTTP1Input 把 HTTP/1.x 落库模型适配为引擎输入。
// 协议固定填 http1；请求/响应头名由头宽表的非空字符串字段派生，与学习窗口读取的列同源。
func HTTP1Input(transport *network.HttpTransport) Input {
	if transport == nil {
		return Input{}
	}
	return Input{
		Tenant:         transport.Tenant,
		Protocol:       models.ProtocolHTTP1,
		Method:         transport.Method,
		Scheme:         inferScheme(transport.Scheme, uint16(transport.ServerPort)),
		Host:           transport.Host,
		Path:           transport.Path,
		Queries:        decodeQueries(transport.Queries),
		StatusCode:     uint64(transport.RspStatusCode),
		ReqHeaderNames: headerNames(&transport.HttpRequestHeaders, reqHeaderNames),
		RspHeaderNames: headerNames(&transport.HttpResponseHeaders, rspHeaderNames),
		ReqTime:        transport.Timestamp,
	}
}

// HTTP2Input 把明文 HTTP/2 落库模型适配为引擎输入。
// 协议固定填 http2；:authority 等价于 h1 的 Host，:scheme 缺失时按端口回退推断，
// 查询参数与 h1 同形（同名参数为数组的 JSON），按同一规则解析。
// h2 的头/尾是任意键且可重复的有序 JSON 列，h1 的头宽表范式不成立，且学习侧读库拿不到明文头名，
// 为使学习与匹配两侧口径一致，头名不参与 h2 的建树特征。
func HTTP2Input(transport *network.Http2Transport) Input {
	if transport == nil {
		return Input{}
	}
	return Input{
		Tenant:     transport.Tenant,
		Protocol:   models.ProtocolHTTP2,
		Method:     transport.Method,
		Scheme:     inferScheme(transport.Scheme, uint16(transport.ServerPort)),
		Host:       transport.Authority,
		Path:       transport.Path,
		Queries:    decodeQueries(transport.Queries),
		StatusCode: uint64(transport.RspStatusCode),
		ReqTime:    transport.Timestamp,
	}
}

// inferScheme 在流量缺少 scheme 时按端口回退推断：443 视为 https，其余视为 http。
// origin-form 的 h1 请求与缺失 :scheme 伪头的 h2 流都可能为空。
func inferScheme(scheme string, serverPort uint16) string {
	if scheme != "" {
		return scheme
	}
	if serverPort == 443 {
		return "https"
	}
	return "http"
}

// ToTransport 把引擎输入转换为 API 树可直接消费的流量结构。
// 学习与实时匹配共用本函数，保证同一条流量在两侧得到一致的树结构；
// 租户由采集入口与数据库约束保证非空，本函数不再校验；
// 请求体/响应体在落库模型中以 S3 对象键存储，无法还原为结构体，
// 引擎亦不为其建树，故不参与转换。
func ToTransport(input Input) (*apithttp.Transport, error) {
	if input.Host == "" {
		return nil, errors.New("apitree recognizer: empty host, cannot recognize api")
	}
	// scheme 的端口回退已在适配函数内完成，此处仅兜底空值
	scheme := input.Scheme
	if scheme == "" {
		scheme = "http"
	}
	path := input.Path
	if path == "" {
		path = "/"
	}
	parsed, err := url.Parse(fmt.Sprintf(`%s://%s%s`, scheme, input.Host, path))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if len(input.Queries) > 0 {
		parsed.RawQuery = input.Queries.Encode()
	}
	return &apithttp.Transport{
		Tenant:         input.Tenant,
		Protocol:       input.Protocol,
		Method:         input.Method,
		UrlParsed:      parsed,
		StatusCode:     input.StatusCode,
		ReqHeaderNames: input.ReqHeaderNames,
		RspHeaderNames: input.RspHeaderNames,
		ReqTime:        input.ReqTime,
	}, nil
}
