// 本文件实现规则内 crypto.reveal 引用的静态提取与授权范围计算。
//
// 为什么需要静态提取：crypto.reveal 的解密能力不能只由「规则写权限」决定，
// 否则任意能保存规则的用户都能读取本租户内全部敏感字段明文（含 S3 正文），
// 绕过 plaintext:{crypto|s3}:{model}:{field} 字段级明文权限。做法是：
//  1. 写入期从 Rego 源码中提取 crypto.reveal 显式声明的字段名，逐字段按操作人
//     在规则所属租户的明文查看权限授权，授权结果落库（TagRule.RevealFields）；
//  2. 求值期（含后台识别）只允许解密已落库集合内的字段，未声明 / 未授权的字段
//     一律拒绝，存量规则的声明集合为空即 fail-closed。
//
// 字段名必须是字面量：动态字段名无法在写入期完成授权，也无法落库，直接判定非法。

package tagengine

import (
	"sort"

	// 第三方
	"github.com/open-policy-agent/opa/ast"
)

const (
	// revealFieldNotLiteralKey crypto.reveal 参数非字面量字符串时的错误消息键
	revealFieldNotLiteralKey = "tagrule.reveal-field-not-literal"
)

// RevealFields 解析 Rego 源码，返回 crypto.reveal(field) 引用的字段名（去重升序）。
// 语法/契约错误不在此处报告（返回 nil 与空错误，由 InspectRego 统一处理）；
// 参数非字面量字符串时返回结构化错误，禁止动态字段名绕过写入期授权。
func RevealFields(source string) ([]string, []RegoError) {
	module, err := ast.ParseModuleWithOpts(regoModuleName, source, ast.ParserOptions{RegoVersion: ast.RegoV1})
	if err != nil {
		return nil, nil
	}
	return revealFieldsOfModule(module)
}

// revealFieldsOfModule 从已解析模块中收集 crypto.reveal 的字段名并校验参数形态。
// 遍历整个模块的 term（规则体表达式与规则头的键 / 值），使
// `identity := crypto.reveal("x") if { ... }` 这类头部调用同样被收集与校验。
// 参数非字面量时以调用所在位置输出一条结构化错误。
func revealFieldsOfModule(module *ast.Module) ([]string, []RegoError) {
	if module == nil {
		return nil, nil
	}
	fields := make(map[string]struct{})
	var errs []RegoError
	ast.WalkTerms(module, func(term *ast.Term) bool {
		call, ok := term.Value.(ast.Call)
		if !ok || call.Operator().String() != revealName {
			return false
		}
		args := call.Operands()
		literal, isLiteral := astStringOperand(args)
		if !isLiteral {
			errs = append(errs, newRevealFieldNotLiteralError(term))
			return false
		}
		fields[literal] = struct{}{}
		return false
	})
	if len(errs) > 0 {
		return nil, errs
	}
	return sortedFieldNames(fields), nil
}

// astStringOperand 判断 crypto.reveal 的实参是否为「单个字面量字符串」，返回其取值。
func astStringOperand(args []*ast.Term) (string, bool) {
	if len(args) != 1 {
		return "", false
	}
	value, ok := args[0].Value.(ast.String)
	if !ok {
		return "", false
	}
	return string(value), true
}

// newRevealFieldNotLiteralError 构造「crypto.reveal 参数必须是字面量」的结构化错误。
// 位置取调用 term 自身位置：嵌套调用难以拿到所属表达式行列，定位到调用自身即可。
func newRevealFieldNotLiteralError(term *ast.Term) RegoError {
	re := RegoError{
		Type:    "error",
		Message: revealFieldNotLiteralKey,
		Args:    []any{revealName},
	}
	if term != nil && term.Location != nil {
		re.Line = term.Location.Row
		re.Column = term.Location.Col
	}
	return re
}

// sortedFieldNames 把字段名集合转为去重升序切片（空集合返回空切片而非 nil，
// 便于与 JSONB 的 '[]' 空数组语义保持一致）。
func sortedFieldNames(set map[string]struct{}) []string {
	fields := make([]string, 0, len(set))
	for name := range set {
		fields = append(fields, name)
	}
	sort.Strings(fields)
	return fields
}

// RevealScope 把字段名列表转换为集合形态的授权范围，供求值期判定使用。
// 空列表返回空集合（表示「不允许任何字段」，而非「不限制」）。
func RevealScope(fields []string) map[string]struct{} {
	scope := make(map[string]struct{}, len(fields))
	for _, name := range fields {
		scope[name] = struct{}{}
	}
	return scope
}

// MergeRevealFields 返回多组规则声明的 crypto.reveal 字段并集（去重升序）。
// 规则组即「租户 + 目标模型」，组内声明在写入期均已按同一租户授权，
// 求值期以并集作为该组的解密范围。
func MergeRevealFields(ruleFields [][]string) []string {
	set := make(map[string]struct{})
	for _, fields := range ruleFields {
		for _, name := range fields {
			set[name] = struct{}{}
		}
	}
	return sortedFieldNames(set)
}
