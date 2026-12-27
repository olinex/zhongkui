// Package tagengine 提供基于 Open Policy Agent（OPA）的标签识别引擎，以及基于标签聚合统计的
// 标签事件识别能力。
//
// 面向使用者的规则编写与告警验证步骤见 docs/curated/tutorials/03-first-tag.md；本包注释只描述
// 引擎职责、规则契约与边界。
package tagengine

import (
	"context"
	"sort"

	"github.com/open-policy-agent/opa/rego"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// dedupeSorted 对已排序切片去重（要求输入已排序）。
func dedupeSorted(in []string) []string {
	if len(in) < 2 {
		return in
	}
	out := in[:0]
	for i, s := range in {
		if i == 0 || in[i-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// extractTags 从评估结果中提取去重排序后的标签集合。
func extractTags(results rego.ResultSet) []string {
	if len(results) == 0 || len(results[0].Expressions) == 0 {
		return nil
	}
	value, ok := results[0].Expressions[0].Value.([]any)
	if !ok {
		return nil
	}
	tags := make([]string, 0, len(value))
	for _, item := range value {
		if s, ok := item.(string); ok {
			tags = append(tags, s)
		}
	}
	sort.Strings(tags)
	return dedupeSorted(tags)
}

// evalIdentity 执行已编译查询并把 identity 结果取为标识值。
// 身份规则的输出可能是对象 / 数组 / 数字 / 布尔或空串，这些都属于「未命中标识」：
// 返回空串与 nil 错误，由调用方按匿名兜底，不中断入库。
func evalIdentity(ctx context.Context, query *rego.PreparedEvalQuery, options ...rego.EvalOption) (string, error) {
	results, err := query.Eval(ctx, options...)
	if err != nil {
		return "", errors.WithStack(err)
	}
	return extractIdentity(results), nil
}

// extractIdentity 从评估结果中提取字符串标识值；未定义 / 空串 / 非字符串均返回空串。
func extractIdentity(results rego.ResultSet) string {
	if len(results) == 0 || len(results[0].Expressions) == 0 {
		return ""
	}
	value, ok := results[0].Expressions[0].Value.(string)
	if !ok {
		return ""
	}
	return value
}
