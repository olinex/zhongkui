package reports

// Endpoint 描述报告运行期调用 Web API 所需的内部端点参数。
//
// 无人值守的报告生成需要以计划属主的访问密钥签名调用 Web API；调用地址与租户请求头名来自
// HTTP 层配置（api.internalBaseURL / api.tenant.headerName）。这两个值以端点契约的形式传入：
// 领域与消费侧只依赖本结构，由装配层从 HTTP 层配置提取后注入，不 import HTTP 层的配置包。
type Endpoint struct {
	// BaseURL 是 Web API 的内部基地址（含协议与端口），自动调用据此拼接路径。
	BaseURL string
	// TenantHeader 是租户请求头名；无人值守调用必须携带该头并取计划租户，
	// 否则服务端回落 default，导致 RBAC 拒绝或跨租户读写。
	TenantHeader string
}
