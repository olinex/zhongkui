package utils

import (
	"reflect"
	"testing"
)

// TestUnique 验证 Unique 按首次出现顺序去重且 nil 安全。
func TestUnique(t *testing.T) {
	cases := []struct {
		name  string
		input []string
		want  []string
	}{
		{name: "nil 输入返回空切片", input: nil, want: []string{}},
		{name: "空切片返回空切片", input: []string{}, want: []string{}},
		{name: "无重复保持原序", input: []string{"a", "b"}, want: []string{"a", "b"}},
		{name: "重复按首次出现去重", input: []string{"b", "a", "b", "a", "c"}, want: []string{"b", "a", "c"}},
	}
	for _, tc := range cases {
		got := Unique(tc.input)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Unique(%v) = %v, want %v", tc.name, tc.input, got, tc.want)
		}
		if got == nil {
			t.Errorf("%s: Unique 不应返回 nil 切片", tc.name)
		}
	}
}
