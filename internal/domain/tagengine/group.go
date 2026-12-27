package tagengine

import (
	"context"
	"time"

	"github.com/open-policy-agent/opa/ast"
	"github.com/open-policy-agent/opa/rego"

	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// GroupDetailResult 一个规则组的识别结果，含去重标签集合、耗时、错误与逐规则详情。
type GroupDetailResult struct {
	// Tags 组内所有规则识别到的去重排序后的标签集合。
	Tags []string `json:"tags"`
	// Duration 组级合并查询耗时。
	Duration serializer.DurationNS `json:"duration"`
	// Error 组级合并查询错误。
	Error error `json:"error"`
	// Rules 组内所有规则的识别结果。
	Rules map[string]*RuleDetailResult `json:"rules"`
}

// compiledGroup 一个（目标类型）分组的已编译查询集合。
type compiledGroup struct {
	rules map[string]*compiledRule
	group *rego.PreparedEvalQuery // 组级合并查询
	// revealFields 组内规则声明的 crypto.reveal 字段并集（写入期已按租户授权），
	// 求值期作为该组的解密范围；空集合表示本组未获任何明文授权。
	revealFields []string
}

// CompileGroup 将一组标签规则（kind=tag）编译为查询集合。
// 组内无规则时返回空组（组级查询为 nil，调用方直接返回空结果）。
// 同时生成组级合并查询与逐规则查询，供引擎识别与 dry-run/组级校验复用。
// extraOpts 允许调用方追加 rego 编译选项（如运行期样例校验启用
// rego.StrictBuiltinErrors(true)，将 builtin 类型错误浮出为评估错误）。
// 注意：OPA v1.19.0 的 rego 默认按 Rego v0 语法编译，契约的 tags contains
// 属于 v1 语法，必须显式指定 RegoV1。
func CompileGroup(ctx context.Context, rules []*tag.TagRule, extraOpts ...func(*rego.Rego)) (*compiledGroup, error) {
	return CompileGroupWithQuery(ctx, rules, regoQuery, extraOpts...)
}

// CompileGroupWithQuery 按指定查询路径将一组同 kind 的规则编译为查询集合。
// 查询路径由规则类别决定（标签规则为 data.zki.tags，身份规则为 data.zki.identity）；
// 调用方须保证组内规则同属一个 kind，组级合并查询才有意义。
// 其余语义（空组返回空组、逐规则编译、reveal 字段并集、extraOpts）同 CompileGroup。
func CompileGroupWithQuery(ctx context.Context, rules []*tag.TagRule, query string, extraOpts ...func(*rego.Rego)) (*compiledGroup, error) {
	if len(rules) == 0 {
		return &compiledGroup{rules: make(map[string]*compiledRule)}, nil
	}
	opts := make([]func(*rego.Rego), 0, len(rules)+2+len(extraOpts))
	opts = append(opts, rego.Query(query), rego.SetRegoVersion(ast.RegoV1))
	opts = append(opts, extraOpts...)
	compiled := make(map[string]*compiledRule)
	revealFields := make([][]string, 0, len(rules))
	for _, r := range rules {
		moduleName, cr, err := CompileRuleWithQuery(ctx, r, query, extraOpts...)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		opts = append(opts, rego.Module(moduleName, r.Rego))
		compiled[r.Name] = cr
		revealFields = append(revealFields, r.RevealFields)
	}
	prepared, err := rego.New(opts...).PrepareForEval(ctx)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &compiledGroup{rules: compiled, group: &prepared, revealFields: MergeRevealFields(revealFields)}, nil
}

// RevealFields 返回组内规则声明的 crypto.reveal 字段并集。
// 供识别路径把它绑定为求值期的解密范围（空集合即全拒绝）。
func (g *compiledGroup) RevealFields() []string {
	if g == nil {
		return nil
	}
	return g.revealFields
}

// Recognize 执行组级合并查询并返回去重排序后的标签集合。
// 空组（组内无规则，组级查询为 nil）直接返回空标签集，不做求值。
func (g *compiledGroup) Recognize(ctx context.Context, options ...rego.EvalOption) ([]string, error) {
	if g == nil || g.group == nil {
		return nil, nil
	}
	results, err := g.group.Eval(ctx, options...)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return extractTags(results), nil
}

// RecognizeIdentity 执行组级合并查询并把 identity 结果取为标识值。
// 未定义 / 空串 / 非字符串均视为未命中，返回空串与 nil 错误；空组同样返回空串。
func (g *compiledGroup) RecognizeIdentity(ctx context.Context, options ...rego.EvalOption) (string, error) {
	if g == nil || g.group == nil {
		return "", nil
	}
	return evalIdentity(ctx, g.group, options...)
}

// RecognizeWithDetail 执行组级合并查询，并汇总每条规则的识别详情。
func (g *compiledGroup) RecognizeWithDetail(ctx context.Context, options ...rego.EvalOption) *GroupDetailResult {
	start := time.Now()
	tags, err := g.Recognize(ctx, options...)
	duration := time.Since(start)
	rules := make(map[string]*RuleDetailResult, len(g.rules))
	for name, rule := range g.rules {
		rules[name] = rule.RecognizeWithDetail(ctx, options...)
	}
	return &GroupDetailResult{
		Tags:     tags,
		Duration: serializer.DurationNS(duration),
		Error:    err,
		Rules:    rules,
	}
}
