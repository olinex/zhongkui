package tagengine

import (
	"context"
	"fmt"
	"time"

	"github.com/open-policy-agent/opa/ast"
	"github.com/open-policy-agent/opa/rego"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// regoQuery 标签规则（kind=tag）评估的查询路径，取合并后的 tags 集合
	regoQuery = regoPackageRef + ".tags"
	// regoIdentityQuery 身份规则（kind=client_identity / user_identity）评估的查询路径，取 identity 值
	regoIdentityQuery = regoPackageRef + ".identity"
)

// RuleDetailResult 单条规则的识别结果，含规则标识、标签集合、评估耗时与评估错误。
type RuleDetailResult struct {
	// RuleID 规则标识，供调用方把命中的标签回链到产生它的规则
	RuleID uint `json:"ruleID"`
	// Tags 规则匹配的标签集合
	Tags []string `json:"tags"`
	// Duration 规则评估耗时
	Duration serializer.DurationNS `json:"duration"`
	// Error 规则评估错误
	Error error `json:"error"`
}

// compiledRule 单条规则的已编译查询。
type compiledRule struct {
	rule  *tag.TagRule
	query *rego.PreparedEvalQuery
}

// RegoQueryFor 返回 kind 对应的评估查询路径：标签规则为 data.zki.tags，
// 身份规则为 data.zki.identity；空值与未登记取值按标签契约处理。
// 供接口层 dry-run 等场景以与引擎一致的查询路径编译单条规则。
func RegoQueryFor(kind models.TagRuleKind) string {
	return regoContractFor(kind).query
}

// CompileRule 将单条标签规则（kind=tag）编译为可复用查询，返回模块名与已编译规则。
// extraOpts 允许调用方追加 rego 编译选项（如 dry-run 启用
// rego.StrictBuiltinErrors(true)，让内置函数错误浮出为评估错误）。
func CompileRule(ctx context.Context, rule *tag.TagRule, extraOpts ...func(*rego.Rego)) (string, *compiledRule, error) {
	return CompileRuleWithQuery(ctx, rule, regoQuery, extraOpts...)
}

// CompileRuleWithQuery 按指定查询路径将单条规则编译为可复用查询，返回模块名与已编译规则。
// 查询路径由规则类别决定（标签规则为 data.zki.tags，身份规则为 data.zki.identity），
// 供身份规则 dry-run 等场景复用同一编译链路；extraOpts 语义同 CompileRule。
func CompileRuleWithQuery(ctx context.Context, rule *tag.TagRule, query string, extraOpts ...func(*rego.Rego)) (string, *compiledRule, error) {
	moduleName := fmt.Sprintf("%s.rego", rule.Name)
	// 逐规则编译，供 RecognizeWithDetail 规则归属与 dry-run 逐规则详情
	opts := []func(*rego.Rego){
		rego.Query(query),
		rego.SetRegoVersion(ast.RegoV1),
		rego.Module(moduleName, rule.Rego),
	}
	opts = append(opts, extraOpts...)
	prepared, err := rego.New(opts...).PrepareForEval(ctx)
	if err != nil {
		return "", nil, errors.WithStack(err)
	}
	return moduleName, &compiledRule{rule: rule, query: &prepared}, nil
}

// Recognize 执行规则查询并返回去重排序后的标签集合。
func (r *compiledRule) Recognize(ctx context.Context, options ...rego.EvalOption) ([]string, error) {
	results, err := r.query.Eval(ctx, options...)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return extractTags(results), nil
}

// RecognizeIdentity 执行规则查询并把 identity 结果取为标识值。
// 未定义 / 空串 / 非字符串均视为未命中，返回空串与 nil 错误。
func (r *compiledRule) RecognizeIdentity(ctx context.Context, options ...rego.EvalOption) (string, error) {
	return evalIdentity(ctx, r.query, options...)
}

// RecognizeWithDetail 执行规则查询并返回含标签、耗时与错误的识别详情。
func (r *compiledRule) RecognizeWithDetail(ctx context.Context, options ...rego.EvalOption) *RuleDetailResult {
	start := time.Now()
	tags, err := r.Recognize(ctx, options...)
	return &RuleDetailResult{
		RuleID:   r.rule.ID,
		Tags:     tags,
		Duration: serializer.DurationNS(time.Since(start)),
		Error:    err,
	}
}
