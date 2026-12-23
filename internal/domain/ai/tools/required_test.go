package tools

import (
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// TestValidateRequiredRejectsMissingOrBlank 校验执行前必填校验：按 schema 的顶层 required 拒绝缺参、
// null、空串、空数组与空对象，并放行填满必填项的调用。
func TestValidateRequiredRejectsMissingOrBlank(t *testing.T) {
	info := newApiInvokeToolInfo()
	rejected := []string{
		`{}`,
		`{"params":{"limit":10}}`,
		`{"capability":null}`,
		`{"capability":""}`,
	}
	for _, arguments := range rejected {
		t.Run("reject "+arguments, func(t *testing.T) {
			err := ValidateRequired(info, arguments)
			if err == nil || !strings.Contains(err.Error(), "missing required arguments: capability") {
				t.Fatalf("ValidateRequired(%s) error = %v, want the capability rejection", arguments, err)
			}
		})
	}
	if err := ValidateRequired(info, `{"capability":"traffic.list"}`); err != nil {
		t.Fatalf("ValidateRequired(full arguments) error = %v", err)
	}
}

// TestValidateRequiredTreatsEmptyContainersAsBlank 校验空数组与空对象同样视为未提供。
func TestValidateRequiredTreatsEmptyContainersAsBlank(t *testing.T) {
	info := newAskUserToolInfo()
	for _, arguments := range []string{`{}`, `{"questions":[]}`, `{"questions":null}`} {
		if err := ValidateRequired(info, arguments); err == nil ||
			!strings.Contains(err.Error(), "missing required arguments: questions") {
			t.Fatalf("ValidateRequired(%s) error = %v, want the questions rejection", arguments, err)
		}
	}
}

// TestValidateRequiredSkipsSchemalessTools 校验无 schema 或无必填项的工具直接放行，非法 JSON 不
// 被本层拦截（由工具自身的入参解析负责）。
func TestValidateRequiredSkipsSchemalessTools(t *testing.T) {
	if err := ValidateRequired(nil, "not json"); err != nil {
		t.Fatalf("ValidateRequired(nil schema) error = %v", err)
	}
	if err := ValidateRequired(&schema.ToolInfo{Name: "x"}, "not json"); err != nil {
		t.Fatalf("ValidateRequired(no params) error = %v", err)
	}
	noRequired := &schema.ToolInfo{
		Name:        "x",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{}),
	}
	if err := ValidateRequired(noRequired, "not json"); err != nil {
		t.Fatalf("ValidateRequired(no required) error = %v", err)
	}
}
