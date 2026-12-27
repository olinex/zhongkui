package tagengine

import (
	// 标准库
	"context"
	"strings"

	// 第三方
	"github.com/open-policy-agent/opa/ast"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// regoPackageRef 契约包名对应的完整引用，OPA 解析 package zki 后路径为 data.zki
	regoPackageRef = "data." + base.GlobalPrefix
	// regoTagsRuleName 标签规则（kind=tag）契约要求的输出规则名
	regoTagsRuleName = "tags"
	// regoIdentityRuleName 身份规则（kind=client_identity / user_identity）契约要求的输出规则名
	regoIdentityRuleName = "identity"
	// regoModuleName 校验使用的 Rego 模块文件名
	regoModuleName = "rule.rego"

	// Rego 校验错误消息的 i18n 消息键（接口层按请求语言翻译 RegoError.Message/Hint）。
	// 翻译文案维护在 internal/pkg/translate/locales/ 的 zh-Hans.toml 与 en.toml。
	// regoInvalidKey 规则不符合标签识别契约的消息键
	regoInvalidKey = "tagrule.rego-invalid"
	// regoIdentityInvalidKey 规则不符合身份识别契约（缺 identity 输出规则）的消息键
	regoIdentityInvalidKey = "tagrule.identity-rego-invalid"
	// lintFieldNotExistKey input.<field> 引用字段不存在的告警消息键（翻译模板含 %s 字段名，由 Args 提供）
	lintFieldNotExistKey = "tagrule.lint-field-not-exist"
	// lintFieldHintKey 字段 lint 告警的提示消息键
	lintFieldHintKey = "tagrule.lint-field-hint"
	// lintSensitiveFieldKey 直接引用敏感字段（不出现在 input 中）的告警消息键，
	// 翻译模板含两个 %s（均填字段名），由 Args 提供
	lintSensitiveFieldKey = "tagrule.lint-sensitive-field"
	// lintSensitiveFieldHintKey 敏感字段引用的提示消息键（引导改用 crypto.reveal）
	lintSensitiveFieldHintKey = "tagrule.lint-sensitive-field-hint"
	// tagValueNotLiteralKey tags 规则产出的标签值不是字符串字面量时的错误消息键
	tagValueNotLiteralKey = "tagrule.tag-not-literal"
)

type unwrapper interface{ Unwrap() error }

// regoContract 描述一类规则（models.TagRuleKind）的 Rego 契约：
// 模块必须产出的输出规则名、引擎评估该契约的查询路径、契约不满足时的错误消息键，
// 以及是否要求输出值必须是字符串字面量（仅标签规则有此限制）。
type regoContract struct {
	// ruleName 契约要求模块产出的输出规则名
	ruleName string
	// query 引擎评估该契约的查询路径
	query string
	// invalidKey 契约不满足时的 i18n 消息键
	invalidKey string
	// literalValue 是否要求输出值必须是字符串字面量（标签规则的标签值限制）
	literalValue bool
}

// regoContractFor 返回 kind 对应的 Rego 契约。
// 标签契约同时覆盖空值与未登记取值：kind 列的缺省值为 tag，且 dry-run 等候选规则
// 在写入前可能尚未设置 kind，按标签契约校验与既有行为一致。
func regoContractFor(kind models.TagRuleKind) regoContract {
	switch kind {
	case models.TagRuleKindClientIdentity, models.TagRuleKindUserIdentity:
		// 身份规则的值允许是动态字符串（流量字段 / crypto.reveal / codec.parse / sqlite.query），
		// 故不做字面量限制；crypto.reveal 的字段名仍必须是字面量（见 revealFieldsOfModule）。
		return regoContract{ruleName: regoIdentityRuleName, query: regoIdentityQuery, invalidKey: regoIdentityInvalidKey}
	default:
		return regoContract{ruleName: regoTagsRuleName, query: regoQuery, invalidKey: regoInvalidKey, literalValue: true}
	}
}

// ValidateRego 校验 Rego 规则源码是否符合标签识别契约（等价于 kind=tag 的契约校验）。
//
// 校验内容:
//  1. Rego 语法正确，解析失败返回带行号定位的错误；
//  2. 包名必须为 zki；
//  3. 模块必须产出 tags 规则（contains / 整体赋值 / 部分集赋值均可）；
//  4. 语义合法，例如同一规则名不得同时存在完整赋值与部分定义（CompileModulesWithOpt）；
//  5. 标签值必须是字符串字面量，crypto.reveal 的字段名必须是字面量。
//
// 注意：OPA v1.19.0 的 ast.ParseModule 默认按 Rego v0 语法解析，
// 而契约要求的 tags contains 属于 Rego v1 语法，因此这里显式指定
// RegoV1 模式解析，以支持 contains 规则形式；语义编译同样需显式 RegoV1。
func ValidateRego(source string) error {
	contract := regoContractFor(models.TagRuleKindTag)
	module, err := ast.ParseModuleWithOpts(regoModuleName, source, ast.ParserOptions{RegoVersion: ast.RegoV1})
	if err != nil {
		return errors.WithStack(err)
	}
	if module == nil || module.Package == nil || module.Package.Path.String() != regoPackageRef {
		return ErrInvalidRego
	}
	hasOutput := false
	for _, rule := range module.Rules {
		if rule.Head.Name.String() == contract.ruleName {
			hasOutput = true
			break
		}
	}
	if !hasOutput {
		return ErrInvalidRego
	}
	// 语义编译：捕获解析阶段检测不到的冲突，
	// 如 tags := {...} 与 tags contains ... 同名完整/部分定义并存。
	if _, err := ast.CompileModulesWithOpt(map[string]string{regoModuleName: source}, ast.CompileOpts{
		ParserOptions: ast.ParserOptions{RegoVersion: ast.RegoV1},
	}); err != nil {
		return errors.WithStack(err)
	}
	// crypto.reveal 的字段名必须是字面量：动态字段名无法在写入期按操作人权限授权，
	// 也无法落入规则声明集合，属非法用法。
	if contract.literalValue {
		if errs := tagValueErrors(module); len(errs) > 0 {
			return errors.WithStack(ErrInvalidRego)
		}
	}
	if _, errs := revealFieldsOfModule(module); len(errs) > 0 {
		return errors.WithStack(ErrInvalidRego)
	}
	return nil
}

// RegoError 描述 Rego 规则源码中的一处校验错误，带行号/列号定位。
// tagengine 生成的条目 Message/Hint 为 i18n 消息键（如 tagrule.lint-field-not-exist），
// 文案维护在 internal/pkg/translate/locales/ 下，由接口层按请求语言统一翻译；
// OPA 原生消息（如解析/编译错误原文）不是消息键，翻译不命中时原样保留。
type RegoError struct {
	// Line 错误所在行号（1 起），无法定位时为 0
	Line int `json:"line"`
	// Column 错误所在列号（1 起），无法定位时为 0
	Column int `json:"column"`
	// Message 错误信息。tagengine 生成的条目为 i18n 消息键（带 Args 时翻译后渲染），
	// OPA 原生消息为原文；接口层统一按请求语言翻译
	Message string `json:"message"`
	// Type 错误类型：error（默认）或 warning（字段感知 lint 的告警）
	Type string `json:"type,omitempty"`
	// Hint 针对常见 OPA 解析/编译/类型错误的友好提示的 i18n 消息键，可为空；
	// 接口层按请求语言翻译后输出
	Hint string `json:"hint,omitempty"`
	// Args Message 消息模板的格式化参数（如 lint 告警中的字段名），
	// 接口层翻译 Message 后与 Args 一并渲染
	Args []any `json:"-"`
}

// InspectRego 校验 Rego 规则源码是否符合标签识别契约（等价于 kind=tag）。
// 与 ValidateRego 的校验语义一致，但错误带行号/列号，供 validate / dry-run 接口输出。
func InspectRego(source string) ([]RegoError, bool) {
	return InspectRegoFor(source, models.TagRuleKindTag)
}

// InspectRegoFor 按规则类别校验 Rego 规则源码是否符合对应契约，返回结构化错误列表与是否合法。
// 各 kind 只校验自己的输出规则名（tag 为 tags，两类身份规则为 identity）；
// 身份规则不限制输出值的形态，其余校验（语法、包名、输出规则存在、语义编译、
// crypto.reveal 字面量字段名）与标签规则一致。
func InspectRegoFor(source string, kind models.TagRuleKind) ([]RegoError, bool) {
	contract := regoContractFor(kind)
	module, err := ast.ParseModuleWithOpts(regoModuleName, source, ast.ParserOptions{RegoVersion: ast.RegoV1})
	if err != nil {
		return extractRegoErrors(err), false
	}
	if module == nil || module.Package == nil || module.Package.Path.String() != regoPackageRef {
		return []RegoError{{Message: contract.invalidKey}}, false
	}
	hasOutput := false
	for _, rule := range module.Rules {
		if rule.Head.Name.String() == contract.ruleName {
			hasOutput = true
			break
		}
	}
	if !hasOutput {
		return []RegoError{{Message: contract.invalidKey}}, false
	}
	if _, err := ast.CompileModulesWithOpt(map[string]string{regoModuleName: source}, ast.CompileOpts{
		ParserOptions: ast.ParserOptions{RegoVersion: ast.RegoV1},
	}); err != nil {
		return extractRegoErrors(err), false
	}
	// 标签值必须是字符串字面量：禁止 crypto.reveal / 函数调用 / input 引用生成标签，
	// 否则可把解密后的明文或其他动态数据当作标签带出系统。
	// 身份规则的输出值是动态标识（本就要落库的提取结果），不做该限制。
	if contract.literalValue {
		if errs := tagValueErrors(module); len(errs) > 0 {
			return errs, false
		}
	}
	// crypto.reveal 只接受字面量字段名：写入期需据此逐字段授权并落库，
	// 动态字段名无法授权，直接在语法/契约层拒绝。
	if _, errs := revealFieldsOfModule(module); len(errs) > 0 {
		return errs, false
	}
	return nil, true
}

// extractRegoErrors 将 OPA 解析/编译错误提取为结构化错误列表。
// ast.Errors 是 []*ast.Error 切片类型，errors.As 不支持切片目标，需类型断言；
// 同时沿错误链向上遍历，兼容 errors.WithStack 等包装。
func extractRegoErrors(err error) []RegoError {
	for e := err; e != nil; {
		if errs, ok := e.(ast.Errors); ok && len(errs) > 0 {
			out := make([]RegoError, 0, len(errs))
			for _, item := range errs {
				if item == nil {
					continue
				}
				out = append(out, newRegoError(item))
			}
			if len(out) > 0 {
				return out
			}
		} else if item, ok := e.(*ast.Error); ok && item != nil {
			return []RegoError{newRegoError(item)}
		}
		if u, ok := e.(unwrapper); ok {
			e = u.Unwrap()
			continue
		}
		break
	}
	return []RegoError{{Message: err.Error()}}
}

// newRegoError 将单个 ast.Error 转换为 RegoError，提取行列定位并匹配提示消息键。
func newRegoError(e *ast.Error) RegoError {
	re := RegoError{
		Type:    "error",
		Message: e.Message,
	}
	if key := regoHintFor(e); key != "" {
		re.Hint = key
	}
	if e.Location != nil {
		re.Line = e.Location.Row
		re.Column = e.Location.Col
	}
	return re
}

// regoHintRule 单条提示映射规则：错误码匹配且消息以 prefix 开头时命中。
// prefix 为空串表示该错误码下的兜底规则（匹配任意消息）。
// key 为提示的 i18n 消息键，接口层按请求语言翻译后填充 Hint。
type regoHintRule struct {
	prefix string
	key    string
}

// regoHintRules 常见 OPA 解析/编译/类型错误的提示消息键映射表（按错误码分组）。
// 匹配按顺序取第一条消息前缀命中的规则；未命中任何规则时返回空键。
// 文案维护在 internal/pkg/translate/locales/ 的 tagrule.hint.* 键下。
var regoHintRules = map[string][]regoHintRule{
	ast.ParseErr: {
		{prefix: "unexpected", key: "tagrule.hint.parse-unexpected"},
		{prefix: "rule name conflicts with built-in function", key: "tagrule.hint.parse-builtin-conflict"},
		{prefix: "package", key: "tagrule.hint.parse-package"},
		{prefix: "`if` keyword is required", key: "tagrule.hint.parse-if"},
		{prefix: "`contains` keyword is required", key: "tagrule.hint.parse-contains"},
		{prefix: "empty module", key: "tagrule.hint.parse-empty"},
		{prefix: "illegal", key: "tagrule.hint.parse-illegal"},
		{key: "tagrule.hint.parse-fallback"},
	},
	ast.CompileErr: {
		{prefix: "rules must not shadow", key: "tagrule.hint.compile-shadow"},
		{prefix: "import must not shadow", key: "tagrule.hint.compile-import-shadow"},
		{prefix: "variables must not shadow", key: "tagrule.hint.compile-var-shadow"},
		{key: "tagrule.hint.compile-fallback"},
	},
	ast.TypeErr: {
		{prefix: "undefined function", key: "tagrule.hint.type-undefined-function"},
		{prefix: "undefined ref", key: "tagrule.hint.type-undefined-ref"},
		{prefix: "conflicting rules", key: "tagrule.hint.type-conflicting-rules"},
		{prefix: "match error", key: "tagrule.hint.type-match-error"},
		{prefix: "function", key: "tagrule.hint.type-function"},
		{key: "tagrule.hint.type-fallback"},
	},
	ast.UnsafeVarErr: {
		{key: "tagrule.hint.unsafe-var"},
	},
	ast.RecursionErr: {
		{key: "tagrule.hint.recursion"},
	},
}

// regoHintFor 按错误码与消息前缀为 ast.Error 匹配提示消息键，返回 i18n 消息键。
// 未命中任何规则时返回空串，调用方据此不附加提示。
func regoHintFor(e *ast.Error) string {
	for _, rule := range regoHintRules[e.Code] {
		if rule.prefix == "" || strings.HasPrefix(e.Message, rule.prefix) {
			return rule.key
		}
	}
	return ""
}

// tagValueErrors 校验 tags 规则产出的标签值必须是字符串字面量。
//
// 为什么：标签会落库（tag_summings）并进入通知、AI 上下文等下游。若允许
// `tags contains crypto.reveal("x")`、`tags contains sprintf(...)` 或引用 input 字段生成标签，
// 规则作者就能把解密后的明文（或任意动态数据）当作标签带出系统，绕过字段级明文权限，
// 也让标签失去「静态可审计」的性质。故契约收紧为：
//   - `tags contains <值>` 的值必须是字符串字面量；
//   - 整体赋值 `tags := ...` 只能是字符串字面量，或仅由字符串字面量构成的集合/数组。
//
// 语法/契约错误由 InspectRego 先行处理，此处只负责标签值形态。
func tagValueErrors(module *ast.Module) []RegoError {
	if module == nil {
		return nil
	}
	var errs []RegoError
	for _, rule := range module.Rules {
		if rule.Head == nil || rule.Head.Name.String() != regoTagsRuleName {
			continue
		}
		if tagHeadUsesLiteral(rule.Head) {
			continue
		}
		item := RegoError{Type: "error", Message: tagValueNotLiteralKey}
		if rule.Head.Location != nil {
			item.Line = rule.Head.Location.Row
			item.Column = rule.Head.Location.Col
		}
		errs = append(errs, item)
	}
	return errs
}

// tagHeadUsesLiteral 判断 tags 规则头是否只由字符串字面量构成。
//
// Rego v1 解析后，`tags contains "x"` 的标签值落在 Head.Key 上（Head.Value 为空），
// 而整体赋值 `tags := {...}` 的值落在 Head.Value 上；两者形态不同，需分别判定：
//   - contains 形式：Key 必须是字符串字面量；同时带 Value 的对象/部分对象规则不产出标签集合，一并拒绝；
//   - 整体赋值：Value 必须是字符串字面量，或集合/数组且其每个元素都是字符串字面量。
func tagHeadUsesLiteral(head *ast.Head) bool {
	if head.Key != nil {
		if head.Value != nil {
			return false
		}
		_, ok := head.Key.Value.(ast.String)
		return ok
	}
	if head.Value == nil {
		return false
	}
	literal := true
	ast.WalkTerms(head.Value, func(term *ast.Term) bool {
		switch term.Value.(type) {
		case ast.String, ast.Set, *ast.Array:
		default:
			literal = false
		}
		return false
	})
	return literal
}

// ValidateRegoRules 校验一组候选标签规则的 Rego 合法性（等价于 kind=tag），
// 作为 validate / dry-run / 写路径校验统一复用的公共入口：逐条做语法与契约校验
// （InspectRego），全部通过后再对整组做语义编译校验（ValidateGroup），
// 返回结构化错误列表与是否合法。
// 仅针对规则源码本身，不依赖数据库与验证样例，可对任意候选规则集合（含未落库的
// dry-run 输入）复用；单条校验时传入单元素组即可。
func ValidateRegoRules(ctx context.Context, rules []*tag.TagRule) ([]RegoError, bool) {
	return ValidateRegoRulesFor(ctx, rules, models.TagRuleKindTag)
}

// ValidateRegoRulesFor 按规则类别校验一组候选规则的 Rego 合法性：
// 逐条按该 kind 的契约做语法与契约校验（InspectRegoFor），
// 全部通过后再对整组按该 kind 的查询路径做语义编译校验（ValidateGroupFor）。
// 调用方须保证传入的规则同属一个 kind（组级校验只合并同 kind 的规则）。
func ValidateRegoRulesFor(ctx context.Context, rules []*tag.TagRule, kind models.TagRuleKind) ([]RegoError, bool) {
	for _, r := range rules {
		if errs, ok := InspectRegoFor(r.Rego, kind); !ok {
			return errs, false
		}
	}
	if err := ValidateGroupFor(ctx, rules, kind); err != nil {
		return extractRegoErrors(err), false
	}
	return nil, true
}

// ValidateGroup 校验一组标签规则能否作为一个整体语义编译通过（等价于 kind=tag）。
// 用于拦截跨规则冲突（如两条规则同时对 tags 整体赋值，或
// 一条规则 tags := 与另一条 tags contains 并存），
// 在规则增删改/启停/回滚前基于"变更后的组"调用。
func ValidateGroup(ctx context.Context, rules []*tag.TagRule) error {
	return ValidateGroupFor(ctx, rules, models.TagRuleKindTag)
}

// ValidateGroupFor 按规则类别校验一组规则能否作为一个整体语义编译通过。
// 组级编译的查询路径由 kind 决定（tag 为 data.zki.tags，身份规则为 data.zki.identity），
// 因此不同 kind 的规则必须分别成组校验，不得混在同一组内。
func ValidateGroupFor(ctx context.Context, rules []*tag.TagRule, kind models.TagRuleKind) error {
	if _, err := CompileGroupWithQuery(ctx, rules, RegoQueryFor(kind)); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// ExtractRegoErrors 从 OPA 解析/编译错误中提取结构化校验错误列表（带行列号）。
// 供路由层在组级校验（ValidateGroup）失败后输出带行列号的错误详情。
func ExtractRegoErrors(err error) []RegoError {
	return extractRegoErrors(err)
}
