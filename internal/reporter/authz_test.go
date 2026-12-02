package reporter

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// TestAuthorizeCapturer 覆盖采集器资源级授权的各类失败与成功分支。
func TestAuthorizeCapturer(t *testing.T) {
	authorized := &core.Capturer{NamespaceName: "acme", Name: "cap-1", Version: "v1"}
	principal := &auth.Principal{
		UserID:     "union-1",
		Domains:    []string{auth.DomainReporter},
		Namespaces: []string{"acme"},
	}

	newResource := func() *reporter_v1.Resource {
		return &reporter_v1.Resource{Namespace: "acme", Name: "cap-1", Version: "v1"}
	}
	lookupFound := func(context.Context, string, string, string) (*core.Capturer, error) {
		return authorized, nil
	}
	lookupNotFound := func(context.Context, string, string, string) (*core.Capturer, error) {
		return nil, gorm.ErrRecordNotFound
	}
	lookupNil := func(context.Context, string, string, string) (*core.Capturer, error) {
		return nil, nil
	}
	lookupFailed := func(context.Context, string, string, string) (*core.Capturer, error) {
		return nil, errors.New("db down")
	}
	enforceAllow := func(string, string, string, string) (bool, error) { return true, nil }
	enforceDeny := func(string, string, string, string) (bool, error) { return false, nil }
	enforceFailed := func(string, string, string, string) (bool, error) {
		return false, errors.New("policy engine down")
	}

	cases := []struct {
		name         string
		principal    *auth.Principal
		res          *reporter_v1.Resource
		lookup       capturerLookup
		enforce      policyEnforce
		wantCode     codes.Code
		wantCapturer bool
	}{
		{
			name:         "有权限时返回库内采集器",
			principal:    principal,
			res:          newResource(),
			lookup:       lookupFound,
			enforce:      enforceAllow,
			wantCode:     codes.OK,
			wantCapturer: true,
		},
		{
			name:      "主体为空返回未认证",
			principal: nil,
			res:       newResource(),
			lookup:    lookupFound,
			enforce:   enforceAllow,
			wantCode:  codes.Unauthenticated,
		},
		{
			name:      "资源为空返回参数错误",
			principal: principal,
			res:       nil,
			lookup:    lookupFound,
			enforce:   enforceAllow,
			wantCode:  codes.InvalidArgument,
		},
		{
			name:      "命名空间为空返回参数错误",
			principal: principal,
			res:       &reporter_v1.Resource{Name: "cap-1", Version: "v1"},
			lookup:    lookupFound,
			enforce:   enforceAllow,
			wantCode:  codes.InvalidArgument,
		},
		{
			name:      "名称为空返回参数错误",
			principal: principal,
			res:       &reporter_v1.Resource{Namespace: "acme", Version: "v1"},
			lookup:    lookupFound,
			enforce:   enforceAllow,
			wantCode:  codes.InvalidArgument,
		},
		{
			name:      "版本为空返回参数错误",
			principal: principal,
			res:       &reporter_v1.Resource{Namespace: "acme", Name: "cap-1"},
			lookup:    lookupFound,
			enforce:   enforceAllow,
			wantCode:  codes.InvalidArgument,
		},
		{
			name:      "采集器不存在返回未找到",
			principal: principal,
			res:       newResource(),
			lookup:    lookupNotFound,
			enforce:   enforceAllow,
			wantCode:  codes.NotFound,
		},
		{
			name:      "查询返回空采集器按未找到处理",
			principal: principal,
			res:       newResource(),
			lookup:    lookupNil,
			enforce:   enforceAllow,
			wantCode:  codes.NotFound,
		},
		{
			name:      "查库失败返回内部错误且不泄露细节",
			principal: principal,
			res:       newResource(),
			lookup:    lookupFailed,
			enforce:   enforceAllow,
			wantCode:  codes.Internal,
		},
		{
			name:      "无权限返回拒绝",
			principal: principal,
			res:       newResource(),
			lookup:    lookupFound,
			enforce:   enforceDeny,
			wantCode:  codes.PermissionDenied,
		},
		{
			name:      "策略执行失败按拒绝处理",
			principal: principal,
			res:       newResource(),
			lookup:    lookupFound,
			enforce:   enforceFailed,
			wantCode:  codes.PermissionDenied,
		},
	}

	for _, tc := range cases {
		tc := tc
		Convey(tc.name, t, func() {
			capturer, err := authorizeCapturer(context.Background(), tc.principal, tc.res, reporterWatchObject, tc.lookup, tc.enforce)
			So(status.Code(err), ShouldEqual, tc.wantCode)
			if tc.wantCapturer {
				So(capturer, ShouldEqual, authorized)
			} else {
				So(capturer, ShouldBeNil)
			}
			So(errString(err), ShouldNotContainSubstring, "down")
		})
	}
}

// TestAuthorizeCapturerEnforceArguments 验证授权时使用的权限点、动作与命名空间。
func TestAuthorizeCapturerEnforceArguments(t *testing.T) {
	Convey("授权时以库内采集器命名空间执行 Reporter gRPC 权限点校验", t, func() {
		var (
			lookupNamespace, lookupName, lookupVersion string
			enforcedSub, enforcedObj, enforcedAct      string
			enforcedNamespace                          string
		)
		principal := &auth.Principal{UserID: "union-1", Namespaces: []string{"acme"}}
		res := &reporter_v1.Resource{Namespace: "acme", Name: "cap-1", Version: "v1"}
		lookup := func(_ context.Context, namespace, name, version string) (*core.Capturer, error) {
			lookupNamespace, lookupName, lookupVersion = namespace, name, version
			return &core.Capturer{NamespaceName: namespace, Name: name, Version: version}, nil
		}
		enforce := func(sub, obj, act, nsp string) (bool, error) {
			enforcedSub, enforcedObj, enforcedAct, enforcedNamespace = sub, obj, act, nsp
			return true, nil
		}

		capturer, err := authorizeCapturer(context.Background(), principal, res, reporterWatchObject, lookup, enforce)

		So(err, ShouldBeNil)
		So(capturer, ShouldNotBeNil)
		So(lookupNamespace, ShouldEqual, "acme")
		So(lookupName, ShouldEqual, "cap-1")
		So(lookupVersion, ShouldEqual, "v1")
		So(enforcedSub, ShouldEqual, "union-1")
		So(enforcedObj, ShouldEqual, "grpc:/reporter.v1.ReporterService/Watch")
		So(enforcedAct, ShouldEqual, "INVOKE")
		So(enforcedNamespace, ShouldEqual, "acme")
	})
}

// TestReporterPermissionObjects 验证两个 RPC 各自使用独立的权限点，避免一个权限点复用到两个接口。
func TestReporterPermissionObjects(t *testing.T) {
	Convey("Watch 与 Feedback 的权限点互不相同且以 grpc: 为前缀", t, func() {
		So(reporterWatchObject, ShouldEqual, "grpc:/reporter.v1.ReporterService/Watch")
		So(reporterFeedbackObject, ShouldEqual, "grpc:/reporter.v1.ReporterService/Feedback")
		So(reporterWatchObject, ShouldNotEqual, reporterFeedbackObject)
	})
}

// TestTrafficCollectorRoleEnforce 用真实策略引擎验证「流量采集者」角色的授权语义：
// 内置共享组 */traffic-collector 的 p 行物化在 “*“，成员关系按命名空间绑定，
// 因此用户只在加入成员关系的命名空间（如 default）获得 Reporter 上报权限。
// 测试库不可用时由 testdb 自动跳过。
func TestTrafficCollectorRoleEnforce(t *testing.T) {
	db := testdb.Core(t)
	enforcer, err := rbac.NewEnforcer(db)
	if err != nil {
		t.Fatalf("new enforcer: %v", err)
	}

	unionID := serializer.NewHexUUIDv4().String()
	groupKey := core.GroupKey(base.WideMatchLabel, base.TrafficCollectorGroup)
	if _, err := enforcer.AddGroupingPolicy(unionID, groupKey, base.DefaultNamespace); err != nil {
		t.Fatalf("add grouping policy: %v", err)
	}

	for _, object := range []string{reporterWatchObject, reporterFeedbackObject} {
		allowed, err := enforcer.Enforce(unionID, object, base.ActionInvoke, base.DefaultNamespace)
		if err != nil || !allowed {
			t.Fatalf("default 命名空间应具备 %s 权限：allowed=%v err=%v", object, allowed, err)
		}
		// 同一成员关系不应在未加入的命名空间生效（p 行在 *，但成员关系按命名空间绑定）。
		allowed, err = enforcer.Enforce(unionID, object, base.ActionInvoke, "beta")
		if err != nil {
			t.Fatalf("enforce beta: %v", err)
		}
		if allowed {
			t.Fatalf("未加入的命名空间不应具备 %s 权限", object)
		}
	}
}

// TestValidateHeartbeatSeconds 验证心跳间隔区间校验。
func TestValidateHeartbeatSeconds(t *testing.T) {
	Convey("心跳间隔必须落在 (0, 600] 内", t, func() {
		for _, seconds := range []int32{0, -1, -600, maxHeartbeatIntervalSeconds + 1} {
			So(status.Code(validateHeartbeatSeconds(seconds)), ShouldEqual, codes.InvalidArgument)
		}
		for _, seconds := range []int32{1, 30, maxHeartbeatIntervalSeconds} {
			So(validateHeartbeatSeconds(seconds), ShouldBeNil)
		}
	})
}

// TestLeaseSeconds 验证租约秒数直接取配置的租约时长。
func TestLeaseSeconds(t *testing.T) {
	Convey("租约秒数取配置时长（配置校验保证 1s~1h）", t, func() {
		srv := &ReporterService{feedbackLease: 90 * time.Second}
		So(srv.leaseSeconds(), ShouldEqual, 90)

		srv = &ReporterService{feedbackLease: time.Minute}
		So(srv.leaseSeconds(), ShouldEqual, 60)
	})
}

// TestValidateSessionID 验证会话标识的 UUID 校验。
func TestValidateSessionID(t *testing.T) {
	Convey("会话标识必须是合法 UUID", t, func() {
		So(validateSessionID("0f8fad5b-d9cb-469f-a165-70867728950e"), ShouldBeNil)
		So(status.Code(validateSessionID("")), ShouldEqual, codes.InvalidArgument)
		So(status.Code(validateSessionID("not-a-uuid")), ShouldEqual, codes.InvalidArgument)
	})
}

// TestValidAESKey 验证 AES-GCM 密钥长度校验。
func TestValidAESKey(t *testing.T) {
	Convey("仅 16/24/32 字节的密钥合法", t, func() {
		So(validAESKey(strings.Repeat("a", 16)), ShouldBeTrue)
		So(validAESKey(strings.Repeat("a", 24)), ShouldBeTrue)
		// 采集端以 GenerateRandomBase64String(32) 生成密钥，长度恰为 32 个字符。
		So(validAESKey(strings.Repeat("a", 32)), ShouldBeTrue)
		for _, length := range []int{0, 1, 15, 17, 23, 25, 31, 33, 44} {
			So(validAESKey(strings.Repeat("a", length)), ShouldBeFalse)
		}
	})
}

// TestSameResource 验证流内请求资源与已授权采集器的一致性比较。
func TestSameResource(t *testing.T) {
	Convey("资源三元组一致时返回真", t, func() {
		capturer := &core.Capturer{NamespaceName: "acme", Name: "cap-1", Version: "v1"}
		So(sameResource(&reporter_v1.Resource{Namespace: "acme", Name: "cap-1", Version: "v1"}, capturer), ShouldBeTrue)
	})
	Convey("任一字段不一致或缺失时返回假", t, func() {
		capturer := &core.Capturer{NamespaceName: "acme", Name: "cap-1", Version: "v1"}
		So(sameResource(&reporter_v1.Resource{Namespace: "beta", Name: "cap-1", Version: "v1"}, capturer), ShouldBeFalse)
		So(sameResource(&reporter_v1.Resource{Namespace: "acme", Name: "cap-2", Version: "v1"}, capturer), ShouldBeFalse)
		So(sameResource(&reporter_v1.Resource{Namespace: "acme", Name: "cap-1", Version: "v2"}, capturer), ShouldBeFalse)
		So(sameResource(nil, capturer), ShouldBeFalse)
		So(sameResource(&reporter_v1.Resource{Namespace: "acme", Name: "cap-1", Version: "v1"}, nil), ShouldBeFalse)
	})
}

// errString 返回错误的文本，nil 时返回空串，便于断言错误信息不泄露内部细节。
func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
