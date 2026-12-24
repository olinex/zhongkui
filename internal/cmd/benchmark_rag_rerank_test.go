// 本文件覆盖重排基准命令的入参解析：--rerank 的 all / off / on / 逗号清单 / 去重 / 非法取值，
// 不依赖配置、数据库与模型。
package cmd

import (
	"testing"

	"github.com/spf13/viper"
)

// TestBenchmarkRerankArms 校验 --rerank 的解析与去重。
func TestBenchmarkRerankArms(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		want  []bool
		fails bool
	}{
		{name: "空值表示全部臂", raw: "", want: allRerankArms()},
		{name: "all 表示全部臂", raw: "all", want: allRerankArms()},
		{name: "仅开启精细重排", raw: "on", want: []bool{true}},
		{name: "仅关闭精细重排", raw: "off", want: []bool{false}},
		{name: "逗号清单去重", raw: "on, off ,on", want: []bool{true, false}},
		{name: "非法取值", raw: "bogus", fails: true},
		{name: "空清单", raw: ",", fails: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := viper.New()
			v.Set("rerank", tc.raw)
			got, err := benchmarkRerankArms(v)
			if tc.fails {
				if err == nil {
					t.Fatal("benchmarkRerankArms() error = nil, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("benchmarkRerankArms() error = %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("benchmarkRerankArms() = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("benchmarkRerankArms()[%d] = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}
