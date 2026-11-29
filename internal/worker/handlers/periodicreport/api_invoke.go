package periodicreport

import (
	// 标准库
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	// 项目内部
	authpkg "zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// apiInvokeTimeout 是单次内部 API 调用的整体超时。
	apiInvokeTimeout = 60 * time.Second
	// apiInvokeMaxResponseBytes 是单次调用读取响应体的上限（1 MiB），超出部分截断。
	apiInvokeMaxResponseBytes = 1 << 20
	// apiInvokeTruncatedNotice 是响应体被截断时追加的提示。
	apiInvokeTruncatedNotice = "\n…（结果已截断）"
)

// apiInvoker 代表周期报告运行中的属主身份，向 Web API 发起带访问密钥签名的无人值守调用。
// 密钥只保存在内存中，不写入日志或数据库；每次调用都按当前时间重新签名，避免令牌过期。
// 除签名身份外，调用还必须携带与计划一致的命名空间：服务端缺失该请求头时会回落到 default，
// 使非 default 命名空间属主的自动调用被 RBAC 拒绝，或让持通配成员关系的属主在 default 中执行
// 却把报告写入计划命名空间，造成跨命名空间读写。
type apiInvoker struct {
	// baseURL 是 Web API 的内部基地址（含协议与端口）。
	baseURL string
	// accessKeyID 是签名使用的访问密钥 ID。
	accessKeyID string
	// secret 是签名使用的访问密钥明文，只在内存中持有。
	secret string
	// namespaceHeader 是命名空间请求头名，取自 api.namespace.headerName 配置，
	// 不能硬编码：头名可配置，且服务端按同一配置读取。
	namespaceHeader string
	// namespace 是本次调用所属命名空间，取计划所属命名空间。
	namespace string
	// client 是内部 API 调用使用的 HTTP 客户端，超时且禁用重定向。
	client *http.Client
}

// newAPIInvoker 创建内部 API 调用器。客户端禁用重定向，防止签名请求头随重定向泄露到其他地址。
// namespaceHeader 与 namespace 用于在每次调用上声明命名空间，二者均原样写入请求头。
func newAPIInvoker(baseURL, accessKeyID, secret, namespaceHeader, namespace string) *apiInvoker {
	return &apiInvoker{
		baseURL:         strings.TrimRight(baseURL, "/"),
		accessKeyID:     accessKeyID,
		secret:          secret,
		namespaceHeader: namespaceHeader,
		namespace:       namespace,
		client: &http.Client{
			Timeout: apiInvokeTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Invoke 执行一次内部 API 调用并返回响应体。method、path、params 均为能力解析后的规范值；
// path 形如 /api/v1/...，签名与实际请求使用同一路径。非 2xx 响应转换为包含状态码与响应体的错误。
func (a *apiInvoker) Invoke(ctx context.Context, method, path string, params json.RawMessage) (string, error) {
	body := []byte(params)
	if len(body) == 0 {
		body = []byte("{}")
	}
	timestampMs := time.Now().UnixMilli()
	token, err := authpkg.SignHTTPAccessKey(a.secret, a.accessKeyID, method, path, timestampMs)
	if err != nil {
		return "", errors.WithStack(err)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return "", errors.WithStack(err)
	}
	req.Header.Set(base.HdrContentType, base.MediaTypeJSON)
	req.Header.Set(authpkg.AccessKeyHeaderName, token)
	// 命名空间与签名身份一同下发：头名为空表示调用器未配置命名空间头（配置缺失的保守退化），
	// 此时不写该头，行为与修复前一致，而不是写入非法头名导致请求构造失败。
	if a.namespaceHeader != "" {
		req.Header.Set(a.namespaceHeader, a.namespace)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return "", errors.WithStack(err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	text, readErr := readAPIResponse(resp.Body)
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if readErr != nil {
			return "", errors.Newf("HTTP %d", resp.StatusCode)
		}
		return "", errors.Newf("HTTP %d %s", resp.StatusCode, text)
	}
	if readErr != nil {
		return "", errors.WithStack(readErr)
	}
	if text == "" {
		return "{}", nil
	}
	return text, nil
}

// readAPIResponse 读取响应体并限制在 1 MiB 内；超限时按 UTF-8 边界截断并追加截断提示。
func readAPIResponse(body io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(body, apiInvokeMaxResponseBytes+1))
	if err != nil {
		return "", errors.WithStack(err)
	}
	if len(data) > apiInvokeMaxResponseBytes {
		return truncateUTF8Bytes(string(data), apiInvokeMaxResponseBytes) + apiInvokeTruncatedNotice, nil
	}
	return string(data), nil
}
