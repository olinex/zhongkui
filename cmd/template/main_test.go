package main

import (
	"strings"
	"testing"
)

// TestSearchGenerateConfigFilterByIsRequired 校验过滤字段的必选判定：
// 必选性只由 binding 中的 required 标签表达，不再有独立的 required 键；
// 只有逗号分隔后的完整标签命中才算必选（requiredIf 之类不应误判）。
func TestSearchGenerateConfigFilterByIsRequired(t *testing.T) {
	cases := []struct {
		name    string
		binding string
		want    bool
	}{
		{name: "仅有 required", binding: "required", want: true},
		{name: "required 与其他标签并列", binding: "required,oneof=a b", want: true},
		{name: "required 位于尾部", binding: "enum=tagRuleModel,required", want: true},
		{name: "标签带空格", binding: "required , max=64", want: true},
		{name: "无 required", binding: "oneof=a b", want: false},
		{name: "前缀相似的标签不算必选", binding: "requiredIf=foo", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			field := searchGenerateConfigFilterBy{Binding: tc.binding}
			if got := field.IsRequired(); got != tc.want {
				t.Fatalf("IsRequired(%q) = %v, want %v", tc.binding, got, tc.want)
			}
		})
	}
}

// TestSearchGenerateItemDefaultOrderBy 校验 search.toml 缺省排序声明（orderByFields.default）
// 的解析：default=0 不参与缺省排序；正数升序、负数降序；绝对值即优先级，
// 多级默认排序按绝对值升序（优先级由高到低）输出。
func TestSearchGenerateItemDefaultOrderBy(t *testing.T) {
	cases := []struct {
		name string
		// fields 该搜索类型的 orderByFields 声明
		fields []searchGenerateConfigOrderBy
		// want 期望解析出的缺省排序项（已按优先级升序）
		want []searchGenerateDefaultOrderBy
	}{
		{
			name:   "未声明 default 时无缺省排序",
			fields: []searchGenerateConfigOrderBy{{FieldName: "timestamp", Column: "timestamp"}},
			want:   []searchGenerateDefaultOrderBy{},
		},
		{
			name:   "default = 1 解析为升序编码 1、优先级 1",
			fields: []searchGenerateConfigOrderBy{{FieldName: "firstSeen", Column: "first_seen", Default: 1}},
			want:   []searchGenerateDefaultOrderBy{{FieldName: "firstSeen", Order: 1, Priority: 1}},
		},
		{
			name:   "default = -1 解析为降序编码 -1（与请求 order=-1 一致）",
			fields: []searchGenerateConfigOrderBy{{FieldName: "hits", Column: "hits", Default: -1}, {FieldName: "lastSeen", Column: "last_seen"}},
			want:   []searchGenerateDefaultOrderBy{{FieldName: "hits", Order: -1, Priority: 1}},
		},
		{
			name: "多级默认排序按绝对值升序输出（优先级 1 在前）",
			fields: []searchGenerateConfigOrderBy{
				{FieldName: "lastSeen", Column: "last_seen", Default: 2},
				{FieldName: "item", Column: "item"},
				{FieldName: "hits", Column: "hits", Default: -1},
			},
			want: []searchGenerateDefaultOrderBy{
				{FieldName: "hits", Order: -1, Priority: 1},
				{FieldName: "lastSeen", Order: 1, Priority: 2},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := searchGenerateItem{OrderByFields: tc.fields}.DefaultOrderBy()
			if len(got) != len(tc.want) {
				t.Fatalf("缺省排序为 %+v，期望 %+v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("第 %d 项缺省排序为 %+v，期望 %+v", i+1, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestValidateOrderByDefaults 校验缺省排序声明的生成期校验：同一搜索类型内 |default| 不可重复
// （1 与 -1 视为重复），违规报错且错误信息须指明搜索类型与冲突字段，便于定位配置。
func TestValidateOrderByDefaults(t *testing.T) {
	cases := []struct {
		name     string
		typeName string
		fields   []searchGenerateConfigOrderBy
		// wantErrParts 期望错误信息包含的片段，空表示期望无错误
		wantErrParts []string
	}{
		{
			name:     "未声明 default 时校验通过",
			typeName: "HttpTransportListGet",
			fields:   []searchGenerateConfigOrderBy{{FieldName: "timestamp", Column: "timestamp"}},
		},
		{
			name:     "多级默认排序且绝对值互不相同校验通过",
			typeName: "DimensionListGet",
			fields: []searchGenerateConfigOrderBy{
				{FieldName: "hits", Column: "hits", Default: -1},
				{FieldName: "lastSeen", Column: "last_seen", Default: 2},
			},
		},
		{
			name:     "绝对值重复（1 与 -1）报错并指明类型与两个字段",
			typeName: "DimensionListGet",
			fields: []searchGenerateConfigOrderBy{
				{FieldName: "hits", Column: "hits", Default: 1},
				{FieldName: "lastSeen", Column: "last_seen", Default: -1},
			},
			wantErrParts: []string{"DimensionListGet", "hits", "lastSeen", "priority 1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOrderByDefaults(tc.typeName, tc.fields)
			if len(tc.wantErrParts) == 0 {
				if err != nil {
					t.Fatalf("期望校验通过，实际报错：%v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("期望报错，实际校验通过")
			}
			for _, part := range tc.wantErrParts {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("错误信息 %q 缺少片段 %q", err.Error(), part)
				}
			}
		})
	}
}
