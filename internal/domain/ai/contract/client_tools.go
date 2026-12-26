// 本文件声明 client 工具的工具名常量与问卷候选答案上限：client 工具的 schema、执行器与注册表
// 一律归 internal/domain/ai/tools（单一注册表），本包只保留线协议与审核判定所需的名称常量。
package contract

// AskUserToolName 是问卷类 client 工具 ask_user 的工具名单点声明（禁止在别处写该字面量）。
const AskUserToolName = "ask_user"

// ApiInvokeToolName 是只读接口调用 client 工具 api_invoke 的工具名单点声明。
const ApiInvokeToolName = "api_invoke"

// MaxQuestionnaireOptions 是单个提问允许的候选答案条数上限：工具描述与解析侧校验均引用本常量，
// 不在 schema 文案或 binding 标签里另写数值。
const MaxQuestionnaireOptions = 3

// IsQuestionnaireTool 判断工具名是否为问卷类 client 工具（当前仅 ask_user）：此类调用只向用户
// 提问、无副作用，供上层据此将其豁免人工审核。
func IsQuestionnaireTool(name string) bool {
	return name == AskUserToolName
}
