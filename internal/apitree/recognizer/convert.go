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

	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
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

// learnerQueryColumns 是批次学习窗口查询的列：匹配所需的基础字段 + 全部字符串头列。
// 头列由 headerColumns 从模型标签推导，与 headerNames 的头名集合同源；
// 早期实现只硬编码了 6 个头列，学习侧的头名集合因此远少于实时匹配侧（内存全量头），
// 同一 API 的相似度被结构性地压低。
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

// ToTransport 把持久化的 HTTP 流量模型转换为 API 识别引擎的流量输入。
// 学习与实时匹配共用本函数，保证同一条流量在两侧得到一致的树结构；
// 调用方必须先通过 TenantValid 校验租户非空，本函数不再重复判断；
// 请求体/响应体在落库模型中以 S3 对象键存储，无法还原为结构体，
// 引擎亦不为其建树，故不参与转换。
func ToTransport(transport *network.HttpTransport) (*apithttp.Transport, error) {
	if transport == nil {
		return nil, errors.New("apitree recognizer: nil transport")
	}
	scheme := transport.Scheme
	if scheme == "" {
		// origin-form 请求可能缺少 scheme，按端口回退推断
		if transport.ServerPort == 443 {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	if transport.Host == "" {
		return nil, errors.New("apitree recognizer: empty host, cannot recognize api")
	}
	path := transport.Path
	if path == "" {
		path = "/"
	}
	parsed, err := url.Parse(fmt.Sprintf(`%s://%s%s`, scheme, transport.Host, path))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if queries := decodeQueries(transport.Queries); len(queries) > 0 {
		parsed.RawQuery = queries.Encode()
	}
	return &apithttp.Transport{
		Tenant:         transport.Tenant,
		Method:         transport.Method,
		UrlParsed:      parsed,
		StatusCode:     uint64(transport.RspStatusCode),
		ReqHeaderNames: headerNames(&transport.HttpRequestHeaders, reqHeaderNames),
		RspHeaderNames: headerNames(&transport.HttpResponseHeaders, rspHeaderNames),
		ReqTime:        transport.Timestamp,
	}, nil
}

// TenantValid 判断租户名是否满足 API 树学习与匹配的前置条件。
// 空租户无法归因到任何租户子树，也违反 API 元信息表的非空约束；
// 实时匹配与批次学习两个顶层入口在调用树之前各校验一次，树内部不再重复判断。
func TenantValid(tenant string) bool {
	return tenant != ""
}
