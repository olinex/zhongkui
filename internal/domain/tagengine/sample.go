package tagengine

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/open-policy-agent/opa/v1/rego"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// SampleRuntimeError 描述一条验证样例的运行期评估错误。
type SampleRuntimeError struct {
	// SampleName 出错样例的名称
	SampleName string `json:"sampleName"`
	// Error 错误消息文本（反序列化失败或规则评估报错）
	Error string `json:"error"`
}

// ErrModelNotRegistered 目标模型未在引擎注册表中注册，无法执行运行期样例校验。
// 未注册模型的规则引擎永远不会加载（按实际数据实例的类型键分组），属于死规则，
// 写入路径应在调用本函数前基于 IsRegistered 直接拒绝。
var ErrModelNotRegistered = errors.New("target model is not registered")

// ErrSampleNotProvisioned 目标模型已注册但尚未预置验证样例，运行期校验被跳过。
// 属于降级放行：调用方应记录告警后继续（规则仅有第一层语法/契约保障）。
var ErrSampleNotProvisioned = errors.New("no validation samples provisioned for target model")

// newTargetInstance 基于注册目标元信息创建目标模型的新实例（指针）。
// 兼容指针与值类型注册：指针自动解引用后新建，返回指针实例，供样例反序列化使用。
func newTargetInstance(target *Target) any {
	typ := reflect.TypeOf(target.Type)
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return reflect.New(typ).Interface()
}

// NewTargetInstance 基于可打标模型键创建目标模型的新实例（指针）。
// 供样例反序列化等复用注册目标类型信息的场景使用；未注册模型返回 ErrModelNotRegistered。
func NewTargetInstance(typeKey models.TaggableModelKey) (any, error) {
	target, ok := TargetInfo(typeKey)
	if !ok {
		return nil, errors.WithStack(ErrModelNotRegistered)
	}
	return newTargetInstance(target), nil
}

// ValidateGroupRuntime 对候选标签规则组（kind=tag）执行运行期样例校验（第二层合法性）。
// 依据组内规则的目标模型类型键（model）与所属租户（TenantName，缺失回退
// base.DefaultTenant）从 tag_rule_samples 表读取全部验证样例，
// 将每条样例 JSON 反序列化为目标模型实例，经 BuildInput 构建输入文档后
// 以组级合并查询（与引擎 Recognize 的评估方式一致）逐一评估；
// 任一样例反序列化失败或评估报错，即认为规则运行期不合法，返回对应错误列表。
// 样例按租户隔离：仅使用与规则组同租户的样例做校验。
// 返回值语义：
//   - 规则组为空：返回 nil, nil（无校验对象）；
//   - 目标模型未注册：返回 nil, ErrModelNotRegistered（无法校验）；
//   - 该模型在该租户下无样例数据：返回 nil, ErrSampleNotProvisioned（降级，由调用方决定是否放行）；
//   - 正常校验：返回出错样例列表（空表示全部通过）与 nil 错误。
func ValidateGroupRuntime(ctx context.Context, db *database.DB, rules []*tag.TagRule) ([]SampleRuntimeError, error) {
	return ValidateGroupRuntimeFor(ctx, db, rules, models.TagRuleKindTag)
}

// ValidateGroupRuntimeFor 按规则类别对候选规则组执行运行期样例校验。
// 除组级编译的查询路径由 kind 决定（标签规则为 data.zki.tags，身份规则为 data.zki.identity）外，
// 其余语义同 ValidateGroupRuntime：身份规则复用同一批 tag_rule_samples 输入文档评估，
// 无样例时同样返回 ErrSampleNotProvisioned 降级放行。
// 调用方须保证传入的规则同属一个 kind（组级校验只合并同 kind 的规则）。
func ValidateGroupRuntimeFor(ctx context.Context, db *database.DB, rules []*tag.TagRule, kind models.TagRuleKind) ([]SampleRuntimeError, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	target, ok := TargetInfo(rules[0].Model)
	if !ok {
		return nil, errors.WithStack(ErrModelNotRegistered)
	}
	tenant := rules[0].TenantName
	if tenant == "" {
		tenant = base.DefaultTenant
	}
	var samples []*tag.TagRuleSample
	if err := db.WithContext(ctx).Model(&tag.TagRuleSample{}).
		Where("tenant_name = ? AND model = ?", tenant, rules[0].Model).
		Find(&samples).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	if len(samples) == 0 {
		return nil, errors.WithStack(ErrSampleNotProvisioned)
	}
	// 运行期样例校验启用 StrictBuiltinErrors：OPA 默认将 builtin 类型错误
	// （如 count(42)）视为规则体不满足而吞掉，严格模式让其浮出为评估错误，
	// 从而能捕捉"编译通过但作用到数据时运行期报错"的不合法规则。
	group, err := CompileGroupWithQuery(ctx, rules, RegoQueryFor(kind), rego.StrictBuiltinErrors(true))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 与识别路径同一套安全边界：对象键须属于规则组租户，
	// crypto.reveal 仅允许组内规则已声明的字段（写入期已按操作人权限授权）。
	// 两者都必须在 WithSensitiveTarget 之前绑定（敏感字段上下文会固化当前 ctx）。
	evalBase := WithS3ObjectAuthorizer(ctx, TenantObjectAuthorizer(tenant))
	evalBase = WithRevealFieldScope(evalBase, group.RevealFields())
	// 基于注册目标的类型新建目标实例（指针自动解引用，兼容值类型注册）
	issues := make([]SampleRuntimeError, 0, len(samples))
	for _, sample := range samples {
		instance := newTargetInstance(target)
		if err := json.Unmarshal(sample.Input, instance); err != nil {
			issues = append(issues, SampleRuntimeError{
				SampleName: sample.Name,
				Error:      fmt.Sprintf("sample cannot be deserialized into target model: %v", err),
			})
			continue
		}
		input, err := BuildInput(instance)
		if err != nil {
			issues = append(issues, SampleRuntimeError{
				SampleName: sample.Name,
				Error:      fmt.Sprintf("build input failed: %v", err),
			})
			continue
		}
		// 为样例绑定敏感字段秘密表（含独立解密缓存），使含 crypto.reveal 的规则
		// 在样例校验时可解密；运行时（S3 读取器与上限）由调用方 ctx 提供。
		evalCtx := WithSensitiveTarget(evalBase, models.ModelKey(rules[0].Model), instance)
		// 评估方式与组级编译的契约一致：标签契约取 tags，身份契约取 identity。
		// 身份规则的输出不参与样例校验结论，只关注求值是否报错。
		var evalErr error
		if RegoQueryFor(kind) == regoQuery {
			_, evalErr = group.Recognize(evalCtx, rego.EvalInput(input))
		} else {
			_, evalErr = group.RecognizeIdentity(evalCtx, rego.EvalInput(input))
		}
		if evalErr != nil {
			issues = append(issues, SampleRuntimeError{
				SampleName: sample.Name,
				Error:      evalErr.Error(),
			})
		}
	}
	if len(issues) == 0 {
		return nil, nil
	}
	return issues, nil
}
