package capture

import "zhongkuisec.com/zhongkui/internal/pkg/errors"

// FatalReason 是采集端不可恢复错误的分类，决定指标 reason 维度与处置方式。
type FatalReason string

const (
	// FatalReasonHeartbeatTimeout 心跳间隔超过容忍阈值，链路已不可信。
	FatalReasonHeartbeatTimeout FatalReason = "heartbeat_timeout"
	// FatalReasonGlobalVersion 本地全局版本没有落后于服务端，说明错过了配置事件。
	FatalReasonGlobalVersion FatalReason = "global_version"
	// FatalReasonConfigVersion 配置版本不连续，说明中间的事件丢失。
	FatalReasonConfigVersion FatalReason = "config_version"
)

// FatalError 是采集端的不可恢复错误：配置错位会让采集端按过期参数抓包并上传错位的会话数据，
// 因此既不重试也不降级，由 CaptureClient.Run 上抛后以非零码退出，交由编排层重启并重建会话。
type FatalError struct {
	// Reason 错误分类。
	Reason FatalReason
	// Err 具体原因。
	Err error
}

// Error 实现 error 接口。
func (e *FatalError) Error() string {
	return string(e.Reason) + ": " + e.Err.Error()
}

// Unwrap 返回被包装的错误，保持 errors.Is / errors.As 可用。
func (e *FatalError) Unwrap() error {
	return e.Err
}

// newFatalError 构造不可恢复错误。
func newFatalError(reason FatalReason, format string, args ...any) error {
	return &FatalError{Reason: reason, Err: errors.Newf(format, args...)}
}

// IsFatal 报告错误链中是否包含不可恢复的采集错误。
func IsFatal(err error) bool {
	var fatal *FatalError
	return errors.As(err, &fatal)
}
