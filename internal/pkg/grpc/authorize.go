package grpc

import (
	"context"
	"fmt"
	"sync"

	g "google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// AccessKeyUserId 是上下文(Context)中存储用户ID的键名
// 当身份验证成功后，用户ID会被存储到上下文中，后续处理可以通过该键名获取用户身份信息
//
// AccessKeyPrincipal 是上下文(Context)中存储凭据主体(*auth.Principal)的键名
// 除用户ID外还携带访问密钥的可用领域，供业务层做资源级授权
const (
	AccessKeyUserId    = "access_key_user_id"
	AccessKeyPrincipal = "access_key_principal"
)

// ExtractPrincipal 从上下文中提取认证通过的凭据主体
// 参数:
//   - ctx: 经过身份验证拦截器处理的上下文
//
// 返回:
//   - *auth.Principal: 凭据主体（用户ID 与可用领域）
//   - error: 上下文中没有凭据主体时返回 ErrMissingPrincipal
func ExtractPrincipal(ctx context.Context) (*auth.Principal, error) {
	principal, ok := ctx.Value(AccessKeyPrincipal).(*auth.Principal)
	if !ok || principal == nil {
		return nil, ErrMissingPrincipal
	}
	return principal, nil
}

// ExtractUserID 从上下文中提取用户ID
// 该函数用于在gRPC处理函数中获取经过身份验证的用户ID
// 参数:
//   - ctx: 包含用户ID的上下文
//
// 返回:
//   - string: 从上下文中提取的用户ID字符串；缺少主体或类型不符时返回空串
func ExtractUserID(ctx context.Context) string {
	if userID, ok := ctx.Value(AccessKeyUserId).(string); ok {
		return userID
	}
	return ""
}

// AuthRouter 是gRPC身份验证路由器
// 负责管理和路由不同的身份验证器，支持多种认证协议
type AuthRouter struct {
	// lock 读写锁，保护 authes 映射的并发访问。
	lock sync.RWMutex
	// authes 验证器映射，键为验证器名称，值为 Authenticator 接口实现。
	authes map[string]Authenticator
	// config 身份验证服务器配置，包含认证相关的配置选项。
	config *AuthServerConfig
}

// NewAuthRouter 创建新的身份验证路由器
// 参数:
//   - config: 身份验证服务器配置
//
// 返回:
//   - *AuthRouter: 新创建的身份验证路由器实例
func NewAuthRouter(config *AuthServerConfig) *AuthRouter {
	return &AuthRouter{
		lock:   sync.RWMutex{},
		authes: nil,
		config: config,
	}
}

// Register 注册身份验证器到路由器
// 该方法用于注册一个或多个身份验证器，每个验证器对应一种认证协议
// 参数:
//   - authenticators: 身份验证器映射，键为验证器名称，值为Authenticator接口实现
//
// 返回:
//   - error: 如果验证器已经注册过，则返回错误；否则返回nil
//
// 注意: 该方法只能调用一次，重复调用会返回错误
func (a *AuthRouter) Register(authenticators map[string]Authenticator) error {
	a.lock.Lock()
	defer a.lock.Unlock()
	if a.authes != nil {
		return errors.New("auth handlers already registered")
	}
	a.authes = authenticators
	return nil
}

// Get 根据名称获取身份验证器
// 该方法用于根据验证器名称查找对应的身份验证器实现
// 参数:
//   - name: 身份验证器名称
//
// 返回:
//   - Authenticator: 找到的身份验证器，如果未找到则返回nil
func (a *AuthRouter) Get(name string) Authenticator {
	a.lock.RLock()
	defer a.lock.RUnlock()
	return a.authes[name]
}

// auth 执行身份验证的核心逻辑
// 该方法从gRPC请求的元数据(Metadata)中提取认证信息，验证请求的合法性
// 验证步骤:
//  1. 从上下文中提取元数据(Metadata)
//  2. 检查必须的元数据字段是否存在(:authority, authorize, authorization)
//  3. 根据认证类型获取对应的身份验证器
//  4. 调用验证器的Handle方法进行具体验证
//
// 参数:
//   - ctx: 包含请求元数据的上下文
//   - method: gRPC方法全名，格式为"/package.Service/Method"
//
// 返回:
//   - *auth.Principal: 验证成功后返回凭据主体；访问密钥认证被关闭时返回 nil
//   - error: 验证失败时返回的错误信息
func (a *AuthRouter) auth(ctx context.Context, method string) (*auth.Principal, error) {
	if md, ok := metadata.FromIncomingContext(ctx); !ok {
		return nil, ErrMissingMetadata
	} else if authority := md[":authority"]; len(authority) == 0 {
		return nil, ErrBadMetadata
	} else if authorizes := md[MetadataKeyAuthorize]; len(authorizes) == 0 {
		return nil, ErrBadMetadata
	} else if authorizes[0] == ProtocolAccessKeySecret && !a.config.AccessKeyEnabled {
		return nil, nil
	} else if authorizations := md[MetadataKeyAuthorization]; len(authorizations) == 0 {
		return nil, ErrBadMetadata
	} else if authenticator := a.Get(authorizes[0]); authenticator == nil {
		return nil, ErrInvalidAuthType
	} else if principal, err := authenticator.Handle(ctx, fmt.Sprintf("https://%s%s", authority[0], method), authorizations[0]); err != nil {
		return nil, errors.WithStack(err)
	} else {
		return principal, nil
	}
}

// authUnary 单元式gRPC调用的身份验证拦截器
// 该方法是gRPC UnaryInterceptor的实现，用于验证单元式RPC调用
// 验证流程:
//  1. 调用auth方法验证请求身份
//  2. 验证成功后，将凭据主体注入到上下文中
//  3. 调用原始处理器继续处理请求
//
// 拦截器对认证与处理器实现的 panic 做恢复，按内部错误返回，避免单个请求导致进程退出；
// panic 细节不返回给客户端。
//
// 参数:
//   - ctx: 请求上下文
//   - req: 请求参数
//   - info: gRPC服务和方法信息
//   - handler: 原始请求处理器
//
// 返回:
//   - any: 处理结果
//   - error: 处理过程中发生的错误
func (a *AuthRouter) authUnary(ctx context.Context, req any, info *g.UnaryServerInfo, handler g.UnaryHandler) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			result, err = nil, errors.WithStack(ErrInternal)
		}
	}()
	if principal, authErr := a.auth(ctx, info.FullMethod); authErr != nil {
		return nil, errors.WithStack(authErr)
	} else if principal != nil {
		return handler(context.WithValue(ctx, AccessKeyPrincipal, principal), req)
	} else {
		return handler(ctx, req)
	}
}

// authStream 流式gRPC调用的身份验证拦截器
// 该方法是gRPC StreamInterceptor的实现，用于验证流式RPC调用
// 验证流程:
//  1. 从流上下文中调用auth方法验证请求身份
//  2. 验证成功后，创建包装器流(WrapperServerStream)
//  3. 包装器流会将凭据主体注入到流上下文中
//  4. 调用原始处理器继续处理流
//
// 拦截器对认证与处理器实现的 panic 做恢复，按内部错误返回，避免单个请求导致进程退出；
// panic 细节不返回给客户端。
//
// 参数:
//   - srv: 服务实现
//   - ss: 服务器流
//   - info: gRPC流服务和方法信息
//   - handler: 原始流处理器
//
// 返回:
//   - error: 处理过程中发生的错误
func (a *AuthRouter) authStream(srv any, ss g.ServerStream, info *g.StreamServerInfo, handler g.StreamHandler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.WithStack(ErrInternal)
		}
	}()
	if principal, authErr := a.auth(ss.Context(), info.FullMethod); authErr != nil {
		return errors.WithStack(authErr)
	} else {
		return handler(srv, NewWrapperServerStream(principal, ss))
	}
}
