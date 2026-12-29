// Package reporter 实现上报服务：通过 gRPC 流式接口提供资源状态监听（Watch）与客户端反馈处理（Feedback）。
package reporter

import (
	"context"
	stderrors "errors"
	"io"
	"time"

	"github.com/casbin/casbin/v2"
	"github.com/hibiken/asynq"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/zap"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"gorm.io/gorm"
	"zhongkuisec.com/zhongkui/internal/adapter/grpc/totel"
	"zhongkuisec.com/zhongkui/internal/domain/network/pcap"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/signature"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/grpc"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// reporterWatchObject 是 Watch 接口的权限点（object = grpc:{FullMethod}），
	// 与 Web 接口一致按「接口 + 动作」授权：凭据所属用户必须在采集器所属租户具备该权限点。
	reporterWatchObject = base.GrpcPrefix + ":" + reporter_v1.ReporterService_Watch_FullMethodName
	// reporterFeedbackObject 是 Feedback 接口的权限点（object = grpc:{FullMethod}）。
	reporterFeedbackObject = base.GrpcPrefix + ":" + reporter_v1.ReporterService_Feedback_FullMethodName
	// maxHeartbeatIntervalSeconds 是 Watch 心跳间隔的上限（秒）。
	// 属协议防护而非部署参数：客户端可用任意值，无理上限会让 time.NewTicker panic 或失去活性检测，
	// 故固定为常量，避免服务端与采集端配置漂移导致合法客户端被拒。
	maxHeartbeatIntervalSeconds = 600
)

// ReporterService 实现了 reporter_v1.ReporterServiceServer 接口
// 该服务提供两个主要功能：
//  1. Watch - 流式监听资源（如抓包器配置）的变化
//  2. Feedback - 接收客户端的反馈信息，并触发后续处理流程
//
// 结构体字段：
//   - UnimplementedReporterServiceServer: 嵌入未实现的服务基类，确保向前兼容
//   - client: etcd 客户端，用于存储和监听配置信息
//   - pClient: 管道客户端，用于提交异步处理任务
//   - logger: 结构化的日志记录器
//   - db: core 数据库，用于按资源三元组定位库内采集器
//   - rbac: RBAC 执行器，用于采集器的资源级授权
type ReporterService struct {
	reporter_v1.UnimplementedReporterServiceServer
	// grpc gRPC 服务器实例。
	grpc *grpc.Server
	// client etcd 客户端，用于存储与监听资源配置。
	client *etcd.EtcdClient
	// pClient 管道客户端，用于提交异步处理任务。
	pClient *pipeline.Client
	// logger 结构化日志记录器。
	logger *logging.Logger
	// db core 数据库，用于按 (tenant, name, version) 查询库内采集器。
	db *database.DB
	// rbac RBAC 执行器，用于校验凭据所属用户在采集器租户的权限。
	rbac *casbin.SyncedEnforcer
	// keys 访问密钥池，Feedback 流据此按凭据主体取回密钥，校验逐消息 checksum。
	keys auth.AccessKeyPool
	// feedbackLease 是 Feedback 状态写入 etcd 的租约时长（来自 [reporter.feedback].leaseDuration）。
	feedbackLease time.Duration
	// feedbackTaskTimeout 是 pcap 解析任务的最长执行时间（来自 [reporter.feedback].taskTimeout）。
	feedbackTaskTimeout time.Duration
}

// Deps 是上报 gRPC 服务的显式依赖集合。
//
// 字段由入口层（internal/cmd）从装配层解析后填充；服务只读取，不负责构造或关闭资源
// （etcd 客户端、队列客户端与 gRPC 服务器的生命周期仍由装配层管理）。
type Deps struct {
	// Etcd etcd 客户端，用于存储与监听采集器资源配置。
	Etcd *etcd.EtcdClient
	// PipelineClient 管道客户端，用于提交异步处理任务。
	PipelineClient *pipeline.Client
	// GrpcLogger gRPC 侧结构化日志记录器。
	GrpcLogger *logging.Logger
	// GrpcServer gRPC 服务器实例，服务注册与启动均作用于该实例。
	GrpcServer *grpc.Server
	// Config Reporter 服务端配置（`grpc.server.reporter`），提供 Feedback 租约与任务超时。
	Config *grpc.ServerConfig
	// CoreDB 核心库连接，用于按 (tenant, name, version) 查询库内采集器。
	CoreDB *database.DB
	// Rbac RBAC 执行器，用于采集器的资源级授权。
	Rbac *casbin.SyncedEnforcer
	// AccessKeyPool 访问密钥池，Feedback 流据此按凭据主体取回密钥校验逐消息 checksum。
	AccessKeyPool auth.AccessKeyPool
}

// NewReportService 由显式依赖装配并注册上报服务。
func NewReportService(deps Deps) (*ReporterService, error) {
	totel.InitMetrics()
	cfg := deps.Config
	srv := &ReporterService{
		grpc:          deps.GrpcServer,
		client:        deps.Etcd,
		pClient:       deps.PipelineClient,
		logger:        deps.GrpcLogger,
		db:            deps.CoreDB,
		rbac:          deps.Rbac,
		keys:          deps.AccessKeyPool,
		feedbackLease: cfg.Feedback.LeaseDuration,
		// 任务超时由配置控制：卡死任务在超时后被 asynq 取消，不再无限占用 worker
		feedbackTaskTimeout: cfg.Feedback.TaskTimeout,
	}
	reporter_v1.RegisterReporterServiceServer(deps.GrpcServer, srv)
	return srv, nil
}

// capturerLookup 按资源三元组查询库内采集器，函数型依赖便于单测注入。
type capturerLookup func(ctx context.Context, tenant, name, version string) (*core.Capturer, error)

// policyEnforce 执行 RBAC 校验（主体、权限点、动作、租户），函数型依赖便于单测注入。
type policyEnforce func(sub, obj, act, nsp string) (bool, error)

// authorizeCapturer 执行采集器的资源级授权，成功时返回库内采集器。
//
// 领域门禁只决定「这把凭据能否进 reporter 服务」，这里才决定「能否操作该租户下的采集器」，
// 二者不在同一层：前者在 gRPC 认证器里按 access key 的可用领域判定，后者必须回到用户权限体系，
// 以凭据所属用户在采集器所属租户执行 RBAC，与 Web 接口一样按「object = grpc:{FullMethod} +
// action = INVOKE」授权。租户流量采集者角色（*/traffic-collector）即由这两个权限点组成。
// 此外 access key 自身绑定的租户构成额外上限：密钥未绑定采集器所属租户时直接拒绝，
// 使「凭据范围」与「用户权限」取交集。
//
// 授权失败一律以 gRPC 状态码返回，且不向客户端泄露查库或策略引擎的内部错误细节。
//
// 参数：
//   - ctx: 请求上下文，透传给查库操作，使授权查询可随请求取消/超时终止
//   - principal: 认证通过的凭据主体，nil 表示缺少主体
//   - res: 请求声明的资源三元组
//   - object: 当前 RPC 的权限点（reporterWatchObject / reporterFeedbackObject）
//   - lookup: 按三元组查询库内采集器
//   - enforce: RBAC 校验函数
//
// 返回值：
//   - *core.Capturer: 授权通过时返回库内采集器（后续构造 etcd 键与载荷只能用它）
//   - error: 主体缺失（Unauthenticated）、资源非法（InvalidArgument）、采集器不存在（NotFound）、
//     密钥未绑定该租户或无权限（PermissionDenied）、查库失败（Internal）
func authorizeCapturer(
	ctx context.Context,
	principal *auth.Principal,
	res *reporter_v1.Resource,
	object string,
	lookup capturerLookup,
	enforce policyEnforce,
) (*core.Capturer, error) {
	if principal == nil {
		return nil, status.Error(codes.Unauthenticated, "missing principal")
	}
	if res == nil || res.GetTenant() == "" || res.GetName() == "" || res.GetVersion() == "" {
		return nil, status.Error(codes.InvalidArgument, "resource tenant, name and version are required")
	}
	if lookup == nil || enforce == nil {
		return nil, status.Error(codes.Internal, "capturer authorization is not configured")
	}
	capturer, err := lookup(ctx, res.GetTenant(), res.GetName(), res.GetVersion())
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, status.Error(codes.Internal, "failed to load capturer")
	}
	if capturer == nil {
		return nil, status.Error(codes.NotFound, "capturer not found")
	}
	// 访问密钥的租户上限先于用户权限生效：密钥未绑定该租户时，即使主体在该租户有 RBAC 权限也拒绝。
	// 二者是交集关系——前者限定「这把凭据能进哪些租户」，后者限定「这个人能做什么」。
	if !principal.HasTenant(capturer.TenantName) {
		return nil, status.Error(codes.PermissionDenied, "access key is not scoped to the resource tenant")
	}
	if allowed, err := enforce(
		principal.UserID,
		object,
		base.ActionInvoke,
		capturer.TenantName,
	); err != nil || !allowed {
		return nil, status.Error(codes.PermissionDenied, "permission denied")
	}
	return capturer, nil
}

// authorizeResource 取出认证主体并对请求资源做资源级授权，返回库内采集器。
func (srv *ReporterService) authorizeResource(
	ctx context.Context,
	res *reporter_v1.Resource,
	object string,
) (*core.Capturer, error) {
	principal, err := grpc.ExtractPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	return authorizeCapturer(ctx, principal, res, object, srv.findCapturer, srv.enforcePolicy)
}

// findCapturer 按 (tenant, name, version) 查询库内采集器，未命中时返回 gorm.ErrRecordNotFound。
func (srv *ReporterService) findCapturer(
	ctx context.Context,
	tenant, name, version string,
) (*core.Capturer, error) {
	capturer := &core.Capturer{}
	err := srv.db.WithContext(ctx).
		Where("tenant_name = ? AND name = ? AND version = ?", tenant, name, version).
		First(capturer).Error
	if err != nil {
		return nil, err
	}
	return capturer, nil
}

// enforcePolicy 以凭据所属用户在采集器所属租户执行 RBAC 校验。
func (srv *ReporterService) enforcePolicy(sub, obj, act, nsp string) (bool, error) {
	return srv.rbac.Enforce(sub, obj, act, nsp)
}

// validateHeartbeatSeconds 校验 Watch 心跳间隔：必须落在 (0, maxHeartbeatIntervalSeconds] 内。
// 非正间隔会让 time.NewTicker panic，超长间隔则使连接失去活性检测。
func validateHeartbeatSeconds(seconds int32) error {
	if seconds <= 0 || seconds > maxHeartbeatIntervalSeconds {
		return status.Errorf(
			codes.InvalidArgument,
			"heartbeat_interval_seconds must be in (0, %d]",
			maxHeartbeatIntervalSeconds,
		)
	}
	return nil
}

// leaseSeconds 返回 Feedback 租约的秒数：租约时长来自 [reporter.feedback].leaseDuration，
// 由配置校验保证落在 1s~1h，故这里不对客户端声明值做夹取。
func (srv *ReporterService) leaseSeconds() int64 {
	return int64(srv.feedbackLease / time.Second)
}

// validateSessionID 校验会话标识为合法 UUID：pcap 任务的对象键依赖该约束。
func validateSessionID(sessionID string) error {
	if _, err := serializer.HexUUIDv4FromString(sessionID); err != nil {
		return status.Error(codes.InvalidArgument, "session_id must be a valid uuid")
	}
	return nil
}

// isDuplicateTaskErr 判定入队错误是否表示任务已存在：TaskID 冲突或 Unique 窗口内重复。
func isDuplicateTaskErr(err error) bool {
	return stderrors.Is(err, asynq.ErrDuplicateTask) || stderrors.Is(err, asynq.ErrTaskIDConflict)
}

// validAESKey 校验 AES-GCM 密钥长度：仅 16/24/32 字节（AES-128/192/256）可用于加密器，
// 其余长度会让 pcap 任务必然失败，应在入队前拒绝。
func validAESKey(key string) bool {
	switch len(key) {
	case 16, 24, 32:
		return true
	default:
		return false
	}
}

// sameResource 判断请求声明的资源三元组是否与已授权采集器一致。
func sameResource(res *reporter_v1.Resource, capturer *core.Capturer) bool {
	if res == nil || capturer == nil {
		return false
	}
	return res.GetTenant() == capturer.TenantName &&
		res.GetName() == capturer.Name &&
		res.GetVersion() == capturer.Version
}

// newWatchResponseError 创建一个表示错误的 WatchResponse
// 该函数用于将错误信息封装为 gRPC 流式响应，发送给客户端
//
// 参数：
//   - err: 原始错误对象，包含具体的错误信息
//   - errorType: 错误类型枚举，标识错误的分类
//   - globalVersion: 全局版本号，表示 etcd 集群的当前版本
//
// 返回值：
//   - *reporter_v1.WatchResponse: 包含错误信息的响应对象
//
// 响应结构：
//   - Timestamp: 当前时间戳（毫秒），标识错误发生的时间
//   - Content: 响应内容，此处为 Error 类型
//   - Error.Type: 错误类型，帮助客户端识别错误类别
//   - Error.Detail: 错误详情，包含具体的错误信息
//   - GlobalVersion: 全局版本号，用于客户端同步状态
func newWatchResponseError(err error, errorType reporter_v1.ErrorType, globalVersion int64) *reporter_v1.WatchResponse {
	return &reporter_v1.WatchResponse{
		Timestamp: time.Now().UnixMilli(),
		Content: &reporter_v1.WatchResponse_Error{
			Error: &reporter_v1.Error{
				Type:   errorType,
				Detail: err.Error(),
			},
		},
		GlobalVersion: globalVersion,
	}
}

// Watch 实现 gRPC 流式监听接口，用于监听资源（如抓包器配置）的变化
// 该方法提供了完整的资源状态监听功能，包括：
//  1. 初始状态获取：客户端连接时立即返回当前资源状态
//  2. 实时变更监听：持续监听资源的创建、修改和删除事件
//  3. 心跳机制：定期发送心跳包，保持连接活跃并检测连接状态
//  4. 错误处理：将各种错误封装为统一的错误响应格式
//
// 参数：
//   - req: WatchRequest - 客户端发起的监听请求
//   - GlobalVersion: 客户端已知的全局版本号，用于增量同步
//   - Resource: 要监听的资源标识
//   - HeartbeatIntervalSeconds: 心跳间隔秒数
//   - stream: g.ServerStreamingServer[WatchResponse] - 服务器端流式响应接口
//
// 返回值：
//   - error: 监听过程中发生的错误，nil 表示正常结束
//
// 工作流程：
//  0. 校验心跳间隔并对请求资源做资源级授权
//  1. 用库内采集器字段构造资源键与全局版本号
//  2. 获取资源的当前状态作为初始响应
//  3. 启动 etcd Watch 监听资源变更
//  4. 启动定时器发送心跳包
//  5. 循环处理：上下文取消、资源变更事件、心跳事件
//  6. 将事件转换为统一的响应格式发送给客户端
func (srv *ReporterService) Watch(req *reporter_v1.WatchRequest, stream g.ServerStreamingServer[reporter_v1.WatchResponse]) (err error) {
	// 获取请求上下文，用于控制整个监听过程的生命周期
	ctx := stream.Context()

	// 参数校验与资源级授权必须在读取 etcd 之前完成，失败直接以 gRPC 状态码拒绝。
	if err := validateHeartbeatSeconds(req.GetHeartbeatIntervalSeconds()); err != nil {
		return err
	}
	capturer, err := srv.authorizeResource(ctx, req.GetResource(), reporterWatchObject)
	if err != nil {
		return err
	}

	// etcd 键一律用库内采集器的三元组构造：请求里的 Resource 只是「想监听谁」的声明，不可信。
	key := core.ReporterConfigKey(&reporter_v1.Resource{
		Tenant:  capturer.TenantName,
		Name:    capturer.Name,
		Version: capturer.Version,
	})
	ctx, span := totel.StartWatchSpan(ctx, key)
	defer totel.EndSpan(span, &err)
	totel.RecordWatchConnection(ctx)

	// 提取客户端已知的全局版本号，用于增量同步
	globalVersion := req.GetGlobalVersion()

	// 首次获取初始值 - 客户端连接时立即获取当前资源状态
	rsp, err := srv.client.Get(
		ctx,
		key,
		clientv3.WithRev(globalVersion), // 使用指定的版本号，支持从特定版本开始同步
	)
	if err != nil {
		// 获取初始状态失败，返回错误响应
		return stream.Send(newWatchResponseError(errors.WithStack(err), reporter_v1.ErrorType_UNKNOWN, globalVersion))
	}

	// 检查资源是否存在
	if len(rsp.Kvs) == 0 {
		// 资源不存在，返回资源未找到错误
		return stream.Send(newWatchResponseError(errors.New("resource not found"), reporter_v1.ErrorType_UNKNOWN, globalVersion))
	}

	// 反序列化配置数据
	config, err := core.UnmarshalAsReporterConfig(rsp.Kvs[0].Value)
	if err != nil {
		// 反序列化失败，返回错误响应
		return stream.Send(newWatchResponseError(errors.WithStack(err), reporter_v1.ErrorType_UNKNOWN, globalVersion))
	}

	// 更新全局版本号为 etcd 响应的最新版本
	globalVersion = rsp.Header.Revision

	// 发送初始状态响应，表示资源已存在（CREATE 事件）
	err = stream.Send(&reporter_v1.WatchResponse{
		Timestamp: time.Now().UnixMilli(),
		Content: &reporter_v1.WatchResponse_Event{
			Event: &reporter_v1.Event{
				Type:        reporter_v1.EventType_CREATED,
				PrvSnapshot: nil, // 初始状态没有前一个快照
				CurSnapshot: &reporter_v1.Snapshot{
					Config:        config,
					ConfigVersion: rsp.Kvs[0].ModRevision,
				},
			},
		},
		GlobalVersion: globalVersion,
	})
	if err != nil {
		// 发送初始响应失败
		return errors.WithStack(err)
	}

	// 创建心跳定时器，定期发送心跳包保持连接活跃
	heartbeater := time.NewTicker(time.Second * time.Duration(req.HeartbeatIntervalSeconds))
	defer heartbeater.Stop() // 确保函数退出时停止定时器

	// 启动 etcd Watch 监听，从当前版本+1开始监听变更
	watchChan := srv.client.Watch(
		ctx,
		key,
		clientv3.WithPrevKV(),             // 包含变更前的键值对，用于 MODIFIED 事件
		clientv3.WithRev(globalVersion+1), // 从下一个版本开始监听，避免重复接收当前版本
	)

	// 主事件循环，处理三种类型的事件：上下文取消、资源变更、心跳
	for {
		select {
		case <-ctx.Done():
			// 上下文被取消（如客户端断开连接、超时等），正常结束监听
			return nil

		case rsp, open := <-watchChan:
			// 接收到资源变更事件
			if !open {
				// Watch 通道意外关闭，返回错误
				return errors.New("watch channel was closed before context done")
			}

			// 更新全局版本号为响应的最新版本
			globalVersion := rsp.Header.Revision

			// 处理所有变更事件（一次响应可能包含多个事件）
			for _, event := range rsp.Events {
				switch event.Type {
				case clientv3.EventTypeDelete:
					// 资源删除事件
					totel.RecordWatchEvent(ctx, "DELETE")
					config, err := core.UnmarshalAsReporterConfig(event.PrevKv.Value)
					if err != nil {
						// 反序列化删除前的配置失败
						return stream.Send(newWatchResponseError(errors.WithStack(err), reporter_v1.ErrorType_UNKNOWN, globalVersion))
					}

					// 发送 DELETE 事件响应
					err = stream.Send(&reporter_v1.WatchResponse{
						Timestamp: time.Now().UnixMilli(),
						Content: &reporter_v1.WatchResponse_Event{
							Event: &reporter_v1.Event{
								Type: reporter_v1.EventType_DELETED,
								PrvSnapshot: &reporter_v1.Snapshot{
									Config:        config,
									ConfigVersion: event.PrevKv.ModRevision,
								},
								CurSnapshot: nil, // 删除后没有当前快照
							},
						},
						GlobalVersion: globalVersion,
					})
					if err != nil {
						return errors.WithStack(err)
					}

				case clientv3.EventTypePut:
					// 资源创建或修改事件
					config, err := core.UnmarshalAsReporterConfig(event.Kv.Value)
					if err != nil {
						// 反序列化当前配置失败
						return stream.Send(newWatchResponseError(errors.WithStack(err), reporter_v1.ErrorType_UNKNOWN, globalVersion))
					}

					if event.IsCreate() {
						// 资源创建事件
						totel.RecordWatchEvent(ctx, "CREATE")
						return stream.Send(&reporter_v1.WatchResponse{
							Timestamp: time.Now().UnixMilli(),
							Content: &reporter_v1.WatchResponse_Event{
								Event: &reporter_v1.Event{
									Type:        reporter_v1.EventType_CREATED,
									PrvSnapshot: nil, // 创建事件没有前一个快照
									CurSnapshot: &reporter_v1.Snapshot{
										Config:        config,
										ConfigVersion: event.Kv.CreateRevision,
									},
								},
							},
							GlobalVersion: globalVersion,
						})
					} else if event.IsModify() {
						// 资源修改事件
						totel.RecordWatchEvent(ctx, "MODIFY")
						prvConfig, err := core.UnmarshalAsReporterConfig(event.PrevKv.Value)
						if err != nil {
							// 反序列化修改前的配置失败
							return stream.Send(newWatchResponseError(errors.WithStack(err), reporter_v1.ErrorType_UNKNOWN, globalVersion))
						}

						curConfig, err := core.UnmarshalAsReporterConfig(event.Kv.Value)
						if err != nil {
							// 反序列化修改后的配置失败
							return stream.Send(newWatchResponseError(errors.WithStack(err), reporter_v1.ErrorType_UNKNOWN, globalVersion))
						}

						// 发送 MODIFIED 事件响应，包含修改前后的快照
						err = stream.Send(&reporter_v1.WatchResponse{
							Timestamp: time.Now().UnixMilli(),
							Content: &reporter_v1.WatchResponse_Event{
								Event: &reporter_v1.Event{
									Type: reporter_v1.EventType_MODIFIED,
									PrvSnapshot: &reporter_v1.Snapshot{
										Config:        prvConfig,
										ConfigVersion: event.PrevKv.ModRevision,
									},
									CurSnapshot: &reporter_v1.Snapshot{
										Config:        curConfig,
										ConfigVersion: event.Kv.ModRevision,
									},
								},
							},
							GlobalVersion: globalVersion,
						})
						if err != nil {
							return errors.WithStack(err)
						}
					}
				}
			}

		case <-heartbeater.C:
			// 心跳定时器触发，发送心跳包
			err := stream.Send(&reporter_v1.WatchResponse{
				Timestamp: time.Now().UnixMilli(),
				Content: &reporter_v1.WatchResponse_Heartbeat{
					Heartbeat: &reporter_v1.Heartbeat{},
				},
				GlobalVersion: globalVersion,
			})
			if err != nil {
				// 发送心跳失败，可能连接已断开
				return errors.WithStack(err)
			}
		}
	}
}

// verifyFeedbackChecksum 校验单条 FeedbackRequest 的 HMAC 摘要。
//
// gRPC 的鉴权发生在流建立阶段（只能绑定方法名），无法覆盖之后的消息体；因此客户端用同一
// 访问密钥对每条消息的确定性编码再签一次，服务端按凭据主体取回密钥逐条校验。校验失败
// 直接终止流，避免被篡改的 uploaded / secret_key 等字段进入后续处理。
func (srv *ReporterService) verifyFeedbackChecksum(ctx context.Context, request *reporter_v1.FeedbackRequest) error {
	principal, err := grpc.ExtractPrincipal(ctx)
	if err != nil || principal == nil || principal.KeyID == "" {
		return status.Error(codes.Unauthenticated, "missing principal")
	}
	if srv.keys == nil {
		return status.Error(codes.Internal, "access key pool is unavailable")
	}
	key, err := srv.keys.GetKey(ctx, principal.KeyID)
	if err != nil {
		return status.Error(codes.Internal, "failed to load access key")
	}
	if key == nil {
		return status.Error(codes.Unauthenticated, "access key not found")
	}
	payload, err := auth.FeedbackChecksumPayload(request)
	if err != nil {
		return status.Error(codes.Internal, "failed to build feedback checksum payload")
	}
	ok, err := signature.NewHMACSHA256Signaturer(key.Secret()).Check(string(request.GetChecksum()), string(payload))
	if err != nil {
		return status.Error(codes.Internal, "failed to verify feedback checksum")
	}
	if !ok {
		return status.Error(codes.PermissionDenied, "feedback checksum mismatch")
	}
	return nil
}

// Feedback 实现 gRPC 客户端流式接口，用于接收客户端的反馈信息
// 该方法处理客户端发送的状态报告，并触发相应的后续处理流程：
//  1. 状态存储：将客户端状态存储到 etcd 中，支持带租约的自动过期
//  2. 租约管理：为客户端状态创建和管理 etcd 租约，确保状态自动清理
//  3. 任务触发：当客户端报告数据上传完成时，触发异步处理任务
//
// 参数：
//   - stream: g.ClientStreamingServer[FeedbackRequest, emptypb.Empty] - 客户端流式请求接口
//
// 返回值：
//   - error: 处理过程中发生的错误，nil 表示正常结束
//
// 工作流程：
//  1. 循环接收客户端发送的 FeedbackRequest
//  2. 校验 sessionID 为合法 UUID；首个请求完成采集器资源级授权，后续请求比对资源三元组
//  3. 为第一个请求创建 etcd 租约（时长取配置 [reporter.feedback].leaseDuration），后续请求续租
//  4. 用已授权采集器字段构造状态键，将请求数据序列化并存储到 etcd
//  5. 如果请求标记为已上传且密钥合法，创建异步处理任务
//  6. 客户端发送完成后，返回空的响应
func (srv *ReporterService) Feedback(stream g.ClientStreamingServer[reporter_v1.FeedbackRequest, emptypb.Empty]) (err error) {
	// 确保函数退出时发送并关闭流，返回空的响应
	defer func() {
		// 关闭流失败（客户端已断开）时仍需向上返回，避免调用方误以为反馈已送达。
		if closeErr := stream.SendAndClose(&emptypb.Empty{}); closeErr != nil && err == nil {
			err = errors.WithStack(closeErr)
		}
	}()

	// 获取请求上下文
	ctx := stream.Context()
	ctx, span := totel.StartFeedbackSpan(ctx)
	defer totel.EndSpan(span, &err)

	// 租约对象，用于管理状态数据的生命周期
	var lease *clientv3.LeaseGrantResponse

	// 已授权采集器：流内首个请求完成资源级授权后固定下来，后续请求不再查库，
	// 只校验资源三元组是否一致，避免客户端中途切换资源归属。
	var capturer *core.Capturer

	// 循环接收客户端流式请求
	for {
		// 接收客户端发送的反馈请求
		request, err := stream.Recv()
		if err == io.EOF {
			// 客户端发送完成，正常结束
			return nil
		}
		if err != nil {
			// 接收请求时发生错误
			return errors.WithStack(err)
		}

		// 逐消息校验：流建立时的访问密钥签名只覆盖方法名，消息体由每条消息的 checksum 覆盖。
		if err := srv.verifyFeedbackChecksum(ctx, request); err != nil {
			return err
		}

		// 记录接收到的反馈请求
		totel.RecordFeedbackRequest(ctx)

		// 会话标识必须是合法 UUID：pcap 任务的对象键依赖该约束。
		if err := validateSessionID(request.GetSessionId()); err != nil {
			return err
		}

		// 资源级授权只在流内首个请求执行一次；后续请求必须声明同一资源。
		if capturer == nil {
			authorized, authErr := srv.authorizeResource(ctx, request.GetResource(), reporterFeedbackObject)
			if authErr != nil {
				return authErr
			}
			capturer = authorized
		} else if !sameResource(request.GetResource(), capturer) {
			return status.Error(codes.PermissionDenied, "resource does not match the authorized capturer")
		}

		// 状态键与 pcap 载荷一律取库内采集器字段，忽略请求 Resource 中的声明，防止跨租户写入。
		resource := &reporter_v1.Resource{
			Tenant:  capturer.TenantName,
			Name:    capturer.Name,
			Version: capturer.Version,
		}

		// 租约管理：为第一个请求创建租约，后续请求续租
		if lease == nil {
			// 首次请求，创建 etcd 租约
			// 租约时长取服务端配置 [reporter.feedback].leaseDuration，忽略客户端 timeoutSeconds，
			// 避免客户端任意延长状态数据的存活时间
			lease, err = srv.client.Grant(ctx, srv.leaseSeconds())
			if err != nil {
				return errors.WithStack(err)
			}
		} else {
			// 后续请求，续租以保持状态数据有效
			_, err := srv.client.KeepAliveOnce(ctx, lease.ID)
			if err != nil {
				return errors.WithStack(err)
			}
		}

		// 序列化请求数据为 Protocol Buffers 格式
		value, err := proto.Marshal(request)
		if err != nil {
			return errors.WithStack(err)
		}

		// 将状态数据存储到 etcd，附带租约确保自动过期
		_, err = srv.client.Put(
			ctx,
			core.ReporterStatusDetailKey(resource, request.GetSessionId()),
			string(value),
			clientv3.WithLease(lease.ID), // 附加租约，数据在租约过期后自动删除
		)
		if err != nil {
			return errors.WithStack(err)
		}

		// 检查是否上传完成标记
		if !request.GetUploaded() {
			// 数据未上传完成，继续接收下一个请求
			continue
		}

		// 数据已上传完成，先校验 AES-GCM 密钥长度，避免入队必然失败的任务
		if !validAESKey(request.GetSecretKey()) {
			return status.Error(codes.InvalidArgument, "secret_key must be 16, 24 or 32 bytes")
		}

		// 数据已上传完成，创建异步处理任务
		task, err := pcap.NewPcapS3ObjectTask(&pcap.PcapS3Object{
			SessionID: request.GetSessionId(),
			Timestamp: time.UnixMilli(request.GetTimestamp()),
			Tenant:    capturer.TenantName,
			Name:      capturer.Name,
			Version:   capturer.Version,
			SecretKey: request.GetSecretKey(),
		})
		if err != nil {
			return errors.WithStack(err)
		}

		// 提交异步处理任务到工作流管道：Retention 保证任务在被消费前保留 1 小时，
		// Timeout 约束单次执行时长，避免异常任务长期占用 worker 槽位。
		_, err = srv.pClient.EnqueueContext(ctx, task, asynq.Retention(time.Hour), asynq.Timeout(srv.feedbackTaskTimeout))
		if err != nil {
			// Feedback 是至少一次语义：同一对象键重复上报时任务已存在，按已处理返回，
			// 不能把它判为流错误，否则客户端会重建 Feedback 流并继续重发。
			if isDuplicateTaskErr(err) {
				totel.RecordDuplicateTask(ctx)
				srv.logger.Ctx(ctx).Debugf("skip duplicate pcap import task: %v", err)
				continue
			}
			return errors.WithStack(err)
		}
		totel.RecordFeedbackTaskEnqueued(ctx)
	}
}

// Run 启动 gRPC 服务，等待上下文取消后优雅关闭或启动失败退出。
func (srv *ReporterService) Run(ctx context.Context) (err error) {
	ctx, span := totel.StartRunSpan(ctx)
	defer totel.EndSpan(span, &err)

	// 在 goroutine 中启动 gRPC 服务
	errCh := make(chan error, 1)
	go func() {
		srv.logger.Ctx(ctx).Info("grpc server listening on")
		if err := srv.grpc.Serve(); err != nil {
			errCh <- errors.WithStack(err)
		}
	}()

	// 等待 context 取消或错误
	select {
	case <-ctx.Done():
		// 收到信号，开始优雅关闭
		srv.logger.Ctx(ctx).Info("grpc received shutdown signal")

		// 设置优雅停止超时定时器
		// 5秒后如果仍未优雅停止，强制停止服务器
		timer := time.AfterFunc(time.Second*5, func() {
			srv.logger.Ctx(ctx).Warn("server graceful stop timeout")
			srv.grpc.Stop() // 强制停止
		})
		defer timer.Stop()

		// 尝试优雅停止，等待正在处理的请求完成
		srv.grpc.GracefulStop()
		return nil
	case err := <-errCh:
		// 服务启动失败
		srv.logger.Fatal("failed to start grpc server", zap.Error(err))
		return errors.WithStack(err)
	}
}
