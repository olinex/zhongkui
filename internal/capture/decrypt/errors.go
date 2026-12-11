package decrypt

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

var (
	// errNeedMore 表示当前缓冲还不足以组成完整的握手消息或 TLS 记录。
	errNeedMore = errors.New("tlsdecrypt: need more data")
	// errUnsupported 表示遇到本次解密能力不支持的套件、版本或 TLS 形态。
	errUnsupported = errors.New("tlsdecrypt: unsupported")
	// errBroken 表示 TLS 记录认证、填充、序号或协议状态校验失败。
	errBroken = errors.New("tlsdecrypt: broken TLS stream")
	// errBufferLimit 表示单流重组或记录缓冲超过配置上限。
	errBufferLimit = errors.New("tlsdecrypt: reassembly buffer limit exceeded")
	// errUnsupportedLink 表示数据链路类型无法用于明文帧重写。
	errUnsupportedLink = errors.New("tlsdecrypt: unsupported link type")
	// errProbeStop 用于在探测到目标 Hello 后停止继续分帧，不向调用方暴露。
	errProbeStop = errors.New("tlsdecrypt: stop handshake probe")

	// errNoKeyLogEntries 表示 keylog 中没有任何受支持的有效密钥条目。
	errNoKeyLogEntries = errors.New("tlsdecrypt: no supported keylog entries")

	// errAuthFailed 表示记录认证、完整性或填充校验失败。
	// 它同时匹配 errBroken，保证既有按 errBroken 判定失败路径的调用方不受影响。
	errAuthFailed = &authFailedError{}
)

// authFailedError 是认证/填充失败的哨兵错误类型，避免调用方依赖错误文案分类。
type authFailedError struct{}

// Error 返回稳定的认证失败描述，不包含具体套件或记录细节。
func (*authFailedError) Error() string {
	return "tlsdecrypt: authentication failed"
}

// Is 让 errAuthFailed 同时匹配 errBroken，保持错误链语义兼容。
func (*authFailedError) Is(target error) bool {
	return target == errBroken || target == errAuthFailed
}
