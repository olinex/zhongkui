package response

import (
	"net/http"
)

// 基础错误码常量
// 使用 iota 从 1000 开始自增，用于标识系统级别的通用错误。
// 错误码同时也作为国际化消息的键名（如 "code.1000"、"code.1001" 等），
// 在翻译文件中通过对应的键来查找本地化的错误摘要信息。
const (
	CodeUnknown                       = 1000 + iota // 1000: 未知错误，用于未预期的内部错误
	CodeUserNotExist                                // 1001: 用户不存在
	CodeBadBody                                     // 1002: 请求体格式错误（如 JSON 解析失败或字段验证不通过）
	CodeBadQuery                                    // 1003: 查询参数错误
	CodeBadUrlParam                                 // 1004: URL 路径参数错误
	CodeBadJwtToken                                 // 1005: JWT 令牌格式错误或无效
	CodeTimeoutJwtToken                             // 1006: JWT 令牌已过期
	CodeAuthorizeBlankFullPath                      // 1007: 授权时请求路径为空
	CodeAuthorizeFailed                             // 1008: 授权失败（权限不足）
	CodeTenantNotExist                              // 1009: 租户不存在
	CodeCannotDeleteCauseRelateRecord               // 1010: 因存在关联记录而无法删除
)

// 业务错误码常量
//
// 业务错误码按领域划分区间，新增错误码必须落在所属领域区间内，不得继续顺延或跨区间借用：
//   - 1100-1199 通用与账户：认证、用户、访问密钥、密码重置、限流
//   - 1200-1299 标签：标签规则 / 标签事件规则 / 样例输入
//   - 1300-1399 AI 助手：运行现场、驻留运行、会话交互
//   - 1400-1499 平台与运维：前端配置、通知、定时任务、租户、LLM 绑定
//
// 错误码同时作为国际化消息的键名（如 "code.1100"），翻译文件须同步登记。
const (
	// 1100-1199 通用与账户
	CodeUsernamePasswordCheckFailed = 1100 // 1100: 用户名或密码校验失败
	CodeOldPasswordCheckFailed      = 1101 // 1101: 旧密码校验失败
	CodeUsernameOrEmailAlreadyExist = 1102 // 1102: 用户名或邮箱已存在
	CodeTooManyAccessKey            = 1103 // 1103: 访问密钥数量超出限制
	CodePasswordResetUnavailable    = 1104 // 1104: 重置密码功能不可用（系统未启用或未配置 SMTP）
	CodePasswordResetTokenInvalid   = 1105 // 1105: 重置密码令牌无效或已过期
	CodeTooManyRequests             = 1106 // 1106: 请求过于频繁（命中公共接口限流）
	CodeBadAccessKey                = 1107 // 1107: 访问密钥无效或已过期
	CodeAccessKeyDomainForbidden    = 1108 // 1108: 访问密钥不允许用于当前服务（可用领域不覆盖）
	CodeAccessKeyTenantForbidden    = 1109 // 1109: 访问密钥未绑定当前租户（密钥范围不覆盖）

	// 1200-1299 标签
	CodeTagRuleInvalid              = 1200 // 1200: 标签规则校验失败（语法/契约/组级冲突）
	CodeTagEventRuleInvalid         = 1201 // 1201: 标签事件规则校验失败（表达式非法）
	CodeTagRuleRuntimeInvalid       = 1202 // 1202: 标签规则运行期样例校验失败（样例评估报错）
	CodeTagRuleModelNotRegistered   = 1203 // 1203: 标签规则目标模型未注册（引擎不识别，写入被拒绝）
	CodeTagRuleSampleInputInvalid   = 1204 // 1204: 标签规则样例输入无法反序列化为目标模型
	CodeTagRuleRevealForbidden      = 1205 // 1205: 规则引用的敏感字段缺少明文查看权限（crypto.reveal 字段授权失败）
	CodeTagRuleKindConflict         = 1206 // 1206: 同一租户同模型下该类型的标识规则已存在（身份规则在 (租户, 模型, kind) 内至多一条）
	CodeTagEventRuleSubjectConflict = 1207 // 1207: 同一租户下该主体（模型/维度/维度值/细分开关）的标签事件规则已存在

	// 1300-1399 AI 助手
	CodeAgentRunNotFound          = 1300 // 1300: 待恢复的运行现场不存在
	CodeAgentRunConsumed          = 1301 // 1301: 运行现场已被消费（重复恢复）
	CodeAgentLiveRunNotFound      = 1302 // 1302: 驻留运行不存在
	CodeAgentLiveRunExpired       = 1303 // 1303: 驻留运行登记已过期
	CodeAgentLiveRunForbidden     = 1304 // 1304: 驻留运行归属不符
	CodeAgentSessionLocked        = 1305 // 1305: 会话已达轮次上限，拒绝新提问
	CodeAgentInteractionBusy      = 1306 // 1306: 当前交互状态不允许该操作
	CodeAgentSessionQuotaExceeded = 1307 // 1307: 会话数量已达上限，拒绝新建普通会话

	// 1400-1499 平台与运维
	CodeFrontendConfigConflict     = 1400 // 1400: 前端配置更新冲突（上传的哈希或版本号与服务端不一致）
	CodeFrontendConfigSyncDisabled = 1401 // 1401: 前端配置同步未开启（拒绝接收配置上传）
	CodeNotificationSendFailed     = 1402 // 1402: 通知发送失败（test-send 等实际投递动作未成功）
	CodeSchedulerTaskInvalid       = 1403 // 1403: 定时任务配置非法（cronSpec 与 interval 未满足互斥要求、任务已存在或不存在等）
	CodeLlmBindingIncompatible     = 1404 // 1404: 档位绑定与系统当前配置不兼容（如向量维度与知识库索引维度不符）
	CodeSystemTenantProtected      = 1405 // 1405: 内置系统租户受保护，禁止删除
	CodePrivilegeEscalationDenied  = 1406 // 1406: 拒绝越权（不得修改自身关系 / 授予超出自身权限的角色或模板）
	CodeProtectedAccount           = 1407 // 1407: 账号或内置对象受保护（最后一名超级管理员、内置角色 / 用户组）
	CodeReservedTenant             = 1408 // 1408: 目标租户为保留租户，禁止在该租户创建归属对象
	CodeTenantSuspended            = 1409 // 1409: 租户已暂停，请求被拒绝（数据保留，恢复后可用）
	CodeInvitationInvalid          = 1410 // 1410: 邀请码无效（不存在 / 已使用 / 已撤销 / 已过期 / 受邀账号不符）
	CodeTenantMismatch             = 1411 // 1411: 接口只允许在指定租户下调用（固定租户不符）
	CodeTenantMembershipRequired   = 1412 // 1412: 账号不属于当前请求的租户
)

// 预定义的常用错误实例
// 这些实例在包初始化时创建，可在路由处理函数与中间件中直接使用，
// 避免重复创建相同的错误对象。视图层与中间件不得再各自定义同义错误。
var (
	// 编译期断言：确保 DetailContext 实现了 LocalizedError 接口
	_ LocalizedError = (*DetailContext)(nil)

	// SimpleOK 表示请求成功的响应，HTTP 状态码和业务码均为 200
	SimpleOK = CreateCodeError(http.StatusOK, http.StatusOK, nil)
	// ErrDefaultPageNotFound 表示请求的资源不存在（404）
	ErrDefaultPageNotFound = CreateCodeError(http.StatusNotFound, http.StatusNotFound, nil)
	// ErrDefaultNoMethod 表示请求的 HTTP 方法不被允许（405）
	ErrDefaultNoMethod = CreateCodeError(http.StatusMethodNotAllowed, http.StatusMethodNotAllowed, nil)
	// ErrCannotDeleteCauseRelateRecord 表示因存在关联记录而无法执行删除操作
	ErrCannotDeleteCauseRelateRecord = CreateCodeError(http.StatusBadRequest, CodeCannotDeleteCauseRelateRecord, nil)
	// ErrSystemTenantProtected 表示内置系统租户受保护，禁止删除
	ErrSystemTenantProtected = CreateCodeError(http.StatusBadRequest, CodeSystemTenantProtected, nil)

	// 认证与授权中间件
	// ErrNoCredential 表示请求未携带受支持的认证凭据
	ErrNoCredential = CreateCodeError(http.StatusUnauthorized, CodeBadJwtToken, nil)
	// ErrUserNotExist 表示认证凭据对应的用户不存在
	ErrUserNotExist = CreateCodeError(http.StatusUnauthorized, CodeUserNotExist, nil)
	// ErrJwtBadToken 表示 JWT 令牌无效
	ErrJwtBadToken = CreateCodeError(http.StatusUnauthorized, CodeBadJwtToken, nil)
	// ErrJwtTimeoutToken 表示 JWT 令牌已过期
	ErrJwtTimeoutToken = CreateCodeError(http.StatusUnauthorized, CodeTimeoutJwtToken, nil)
	// ErrBadAccessKey 表示访问密钥无效或已过期
	ErrBadAccessKey = CreateCodeError(http.StatusUnauthorized, CodeBadAccessKey, nil)
	// ErrAccessKeyDomainForbidden 表示访问密钥不允许用于当前服务（凭据有效，但可用领域不覆盖本服务）
	ErrAccessKeyDomainForbidden = CreateCodeError(http.StatusForbidden, CodeAccessKeyDomainForbidden, nil)
	// ErrAccessKeyTenantForbidden 表示访问密钥未绑定当前请求的租户（凭据有效，但密钥范围不覆盖该租户）
	ErrAccessKeyTenantForbidden = CreateCodeError(http.StatusForbidden, CodeAccessKeyTenantForbidden, nil)
	// ErrTenantDoesNotExist 表示请求指定的租户不存在
	ErrTenantDoesNotExist = CreateCodeError(http.StatusBadRequest, CodeTenantNotExist, nil)
	// ErrTenantSuspended 表示请求指定的租户已暂停，禁止访问
	ErrTenantSuspended = CreateCodeError(http.StatusForbidden, CodeTenantSuspended, nil)
	// ErrTenantMismatch 表示接口只允许在指定租户下调用（请求携带的租户与固定值不符）
	ErrTenantMismatch = CreateCodeError(http.StatusForbidden, CodeTenantMismatch, nil)
	// ErrTenantMembershipRequired 表示认证主体不属于当前请求的租户
	ErrTenantMembershipRequired = CreateCodeError(http.StatusForbidden, CodeTenantMembershipRequired, nil)
	// ErrInvitationInvalid 表示邀请码不可用（不存在 / 已使用 / 已撤销 / 已过期 / 受邀账号不符）
	ErrInvitationInvalid = CreateCodeError(http.StatusBadRequest, CodeInvitationInvalid, nil)
	// ErrAuthorizeBlankFullPath 表示授权时请求路径为空
	ErrAuthorizeBlankFullPath = CreateCodeError(http.StatusForbidden, CodeAuthorizeBlankFullPath, nil)
	// ErrBadUrlPath 表示请求路径不是规范形态（含 `.` / `..` 点段）。
	// 路径点段会被浏览器或反向代理在发出/转发前折叠成另一条路径，使「声明要访问的端点」
	// 与「实际执行的端点」不一致；API 边界只接受规范路径，故在进入业务处理前直接拒绝。
	ErrBadUrlPath = CreateCodeError(http.StatusBadRequest, CodeBadUrlParam, nil)
	// ErrAuthorizeFailed 表示授权失败（权限不足）
	ErrAuthorizeFailed = CreateCodeError(http.StatusForbidden, CodeAuthorizeFailed, nil)

	// 账户与自助接口
	// ErrUsernamePasswordCheckFailed 表示用户名或密码校验失败
	ErrUsernamePasswordCheckFailed = CreateCodeError(http.StatusBadRequest, CodeUsernamePasswordCheckFailed, nil)
	// ErrOldPasswordCheckFailed 表示旧密码校验失败
	ErrOldPasswordCheckFailed = CreateCodeError(http.StatusBadRequest, CodeOldPasswordCheckFailed, nil)
	// ErrUsernameOrEmailAlreadyExist 表示用户名或邮箱已存在
	ErrUsernameOrEmailAlreadyExist = CreateCodeError(http.StatusBadRequest, CodeUsernameOrEmailAlreadyExist, nil)
	// ErrTooManyAccessKey 表示访问密钥数量超出限制
	ErrTooManyAccessKey = CreateCodeError(http.StatusBadRequest, CodeTooManyAccessKey, nil)
	// ErrFrontendConfigConflict 表示前端配置更新冲突
	ErrFrontendConfigConflict = CreateCodeError(http.StatusConflict, CodeFrontendConfigConflict, nil)
	// ErrFrontendConfigSyncDisabled 表示前端配置同步未开启
	ErrFrontendConfigSyncDisabled = CreateCodeError(http.StatusBadRequest, CodeFrontendConfigSyncDisabled, nil)
	// ErrPasswordResetUnavailable 表示重置密码功能不可用
	ErrPasswordResetUnavailable = CreateCodeError(http.StatusBadRequest, CodePasswordResetUnavailable, nil)
	// ErrPasswordResetTokenInvalid 表示重置密码令牌无效或已过期
	ErrPasswordResetTokenInvalid = CreateCodeError(http.StatusBadRequest, CodePasswordResetTokenInvalid, nil)
	// ErrTooManyRequests 表示请求过于频繁（命中公共接口限流）
	ErrTooManyRequests = CreateCodeError(http.StatusTooManyRequests, CodeTooManyRequests, nil)
	// ErrTagRuleSampleInputInvalid 表示标签规则样例输入无法反序列化为目标模型
	ErrTagRuleSampleInputInvalid = CreateCodeError(http.StatusBadRequest, CodeTagRuleSampleInputInvalid, nil)
	// ErrAgentRunNotFound 表示待恢复的运行现场不存在
	ErrAgentRunNotFound = CreateCodeError(http.StatusNotFound, CodeAgentRunNotFound, nil)
	// ErrAgentSessionLocked 表示会话已达轮次上限，拒绝新提问
	ErrAgentSessionLocked = CreateCodeError(http.StatusBadRequest, CodeAgentSessionLocked, nil)
	// ErrAgentInteractionBusy 表示当前交互状态不允许该操作
	ErrAgentInteractionBusy = CreateCodeError(http.StatusConflict, CodeAgentInteractionBusy, nil)
	// ErrAgentSessionQuotaExceeded 表示会话数量已达上限，拒绝新建普通会话
	ErrAgentSessionQuotaExceeded = CreateCodeError(http.StatusBadRequest, CodeAgentSessionQuotaExceeded, nil)
	// ErrUserNotFound 表示管理接口按 unionID 查询用户时目标不存在
	ErrUserNotFound = CreateCodeError(http.StatusNotFound, CodeUserNotExist, nil)

	// RBAC 管理
	// ErrPrivilegeEscalationDenied 表示拒绝越权操作
	ErrPrivilegeEscalationDenied = CreateCodeError(http.StatusForbidden, CodePrivilegeEscalationDenied, nil)
	// ErrProtectedAccount 表示账号或内置对象受保护
	ErrProtectedAccount = CreateCodeError(http.StatusBadRequest, CodeProtectedAccount, nil)
	// ErrReservedTenant 表示目标租户为保留租户
	ErrReservedTenant = CreateCodeError(http.StatusBadRequest, CodeReservedTenant, nil)
)

// createMessageError 创建一个「业务码 + 可本地化详情」的 CodeError。
// 仅供本文件的逐条失败工厂复用：「HTTP 状态码 + 业务码」的配对属本文件职责，
// 视图层不得自行传入，以免同一业务拒绝在不同站点映射出不同错误码。
// msgID 对应的键须在 en.toml / zh-Hans.toml 的 [error] 表中齐备。
func createMessageError(statusCode, code int, msgID string, args ...any) *CodeError {
	return CreateCodeError(statusCode, code, &DetailContext{
		MsgID: msgID,
		args:  args,
	})
}

// 批量动作逐条失败原因
//
// 这些拒绝既要能作为单条接口的错误响应，也要能作为批量动作（views.BatchResultOut）
// 的逐条失败明细：批量汇总时业务码与本地化摘要由 views.BatchExecute 经
// AsCodeError 取用，故状态码与业务码在此集中声明，调用方只表达业务事实（文档 ID、
// 模型名等）。

// CreateKnowledgeDocumentNotFoundError 表示知识库文档不存在；id 为文档主键，按请求语言本地化。
func CreateKnowledgeDocumentNotFoundError(id uint) *CodeError {
	return createMessageError(http.StatusNotFound, http.StatusNotFound, "knowledgeDocumentNotFound", id)
}

// CreateLlmModelBoundError 表示 LLM 模型已绑定档位、须先解绑才能删除；name 为模型名。
func CreateLlmModelBoundError(name string) *CodeError {
	return createMessageError(http.StatusBadRequest, CodeCannotDeleteCauseRelateRecord, "llmModelBound", name)
}

// CreateNotificationChannelBuiltinError 表示内置占位通知渠道禁止删除；name 为渠道名。
func CreateNotificationChannelBuiltinError(name string) *CodeError {
	return createMessageError(http.StatusBadRequest, CodeProtectedAccount, "notificationChannelBuiltin", name)
}

// CreateTagRuleKindConflictError 表示同一租户同模型下该类型的标识规则已存在。
// 身份规则（kind=client_identity / user_identity）在 (租户, 模型, kind) 内至多一条，
// 标签规则（kind=tag）不受该限制；数据库部分唯一索引是兜底，写路径先查以给出可读拒绝原因。
// msgID 对应的键须在 en.toml / zh-Hans.toml 的 [error] 表中齐备。
func CreateTagRuleKindConflictError() *CodeError {
	return createMessageError(http.StatusBadRequest, CodeTagRuleKindConflict, "tagRuleKindConflict")
}

// CreateTagEventRuleSubjectConflictError 表示同一租户下该主体的标签事件规则已存在。
// 规则即主体：（模型, 维度, 维度值, 两个标识细分开关）完全相同的规则在同租户内至多一条，
// 需要更换主体时只能新建规则。数据库唯一索引 uq_tag_event_rules_tenant_subject 是兜底，
// 写路径先查以给出可读拒绝原因。
// msgID 对应的键须在 en.toml / zh-Hans.toml 的 [error] 表中齐备。
func CreateTagEventRuleSubjectConflictError() *CodeError {
	return createMessageError(http.StatusBadRequest, CodeTagEventRuleSubjectConflict, "tagEventRuleSubjectConflict")
}
