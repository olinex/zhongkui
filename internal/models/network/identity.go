// 本文件定义 HTTP 流量上的客户端 / 用户标识模型。
// 标识由租户自定义的 Rego 身份规则在入库流水线中提取（tag_rules.kind 为 client_identity /
// user_identity），随流量落库后用于标签聚合维度与标签事件条件的细分统计。
// 本文件只声明列类型与取值契约，不做取值归一：空值兜底、超长判定等校验由最外层
// （采集流水线、视图层、命令行）在写入前完成。
package network

const (
	// IdentityAnonymous 匿名标识：未命中身份规则、提取值非法（非字符串 / 空串）或超长时的缺省值。
	// 匿名也是合法标识值，参与聚合与细分统计（所有匿名流量聚为同一分组），不表示「无值」。
	IdentityAnonymous = "anonymous"
	// IdentityMaxLength 标识值允许的最大长度（按字节计，与 ClickHouse String 列及事件命中明细
	// VARCHAR(255) 的口径一致）。超过该长度的取值按匿名处理，由最外层在写入前判定。
	IdentityMaxLength = 255
)

// IdentityMeta 表示 HTTP 流量的客户端 / 用户标识，落在 http_transports / http2_transports 上。
// 两列恒非空：未命中身份规则时由写入方直接赋 IdentityAnonymous，ClickHouse 侧由 CHECK 约束
// 拒绝空串。
type IdentityMeta struct {
	// ClientID 客户端唯一标识（如客户端指纹、设备号或账号），未命中身份规则时为 anonymous
	ClientID string `gorm:"column:client_id;type:String CODEC(ZSTD(3))" json:"clientId"`
	// UserID 用户唯一标识（如登录用户 ID），未命中身份规则时为 anonymous
	UserID string `gorm:"column:user_id;type:String CODEC(ZSTD(3))" json:"userId"`
}
