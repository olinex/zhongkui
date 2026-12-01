package grpc

import (
	"context"

	g "google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
)

// WrapperServerStream 是 gRPC ServerStream 的包装器
// 主要作用是在流上下文(Context)中注入凭据主体信息
// 这样在流处理过程中可以通过上下文获取用户身份与访问密钥的可用领域
type WrapperServerStream struct {
	principal *auth.Principal // 认证通过的凭据主体，可能为 nil（访问密钥认证被关闭）
	inner     g.ServerStream  // 底层的 gRPC ServerStream
}

// NewWrapperServerStream 创建新的包装器流
// 参数:
//   - principal: 认证得到的凭据主体，可为 nil
//   - inner: 底层的 gRPC ServerStream
//
// 返回: 包装后的 ServerStream
func NewWrapperServerStream(principal *auth.Principal, inner g.ServerStream) *WrapperServerStream {
	return &WrapperServerStream{
		principal,
		inner,
	}
}

// SetHeader 设置响应头信息
// 这是对底层 ServerStream SetHeader 方法的包装
func (ss *WrapperServerStream) SetHeader(md metadata.MD) error {
	return ss.inner.SendHeader(md)
}

// SendHeader 发送响应头信息
// 这是对底层 ServerStream SendHeader 方法的包装
func (ss *WrapperServerStream) SendHeader(md metadata.MD) error {
	return ss.inner.SendHeader(md)
}

// SetTrailer 设置响应尾信息
// 这是对底层 ServerStream SetTrailer 方法的包装
func (ss *WrapperServerStream) SetTrailer(md metadata.MD) {
	ss.inner.SetTrailer(md)
}

// Context 返回包装后的上下文
// 核心功能：在底层上下文中注入凭据主体信息
// 这样在流处理过程中可以通过 ExtractPrincipal / ExtractUserID 获取用户身份
func (ss *WrapperServerStream) Context() context.Context {
	ctx := ss.inner.Context()
	if ss.principal == nil {
		return ctx
	}
	ctx = context.WithValue(ctx, AccessKeyPrincipal, ss.principal)
	return context.WithValue(ctx, AccessKeyUserId, ss.principal.UserID)
}

// SendMsg 发送消息到客户端
// 这是对底层 ServerStream SendMsg 方法的包装
func (ss *WrapperServerStream) SendMsg(m any) error {
	return ss.inner.SendMsg(m)
}

// RecvMsg 从客户端接收消息
// 这是对底层 ServerStream RecvMsg 方法的包装
func (ss *WrapperServerStream) RecvMsg(m any) error {
	return ss.inner.RecvMsg(m)
}
