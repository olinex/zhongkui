// 本文件覆盖基准臂命令的入参解析：--dimension 的合法取值与 --arms 的 all / off / on / 逗号清单 /
// 去重 / 非法取值，不依赖配置、数据库与模型。
package cmd

import (
	"testing"

	"github.com/spf13/viper"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// TestBenchmarkArmDimension 校验 --dimension 只接受基准臂维度取值清单里的值（忽略大小写）。
func TestBenchmarkArmDimension(t *testing.T) {
	cases := []struct {
		raw   string
		want  rag.ArmDimension
		fails bool
	}{
		{raw: "rerank", want: rag.ArmDimensionRerank},
		{raw: " Adaptive ", want: rag.ArmDimensionAdaptive},
		{raw: "Rewrite", want: rag.ArmDimensionRewrite},
		{raw: "", fails: true},
		{raw: "bogus", fails: true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			v := viper.New()
			v.Set("dimension", tc.raw)
			got, err := benchmarkArmDimension(v)
			if tc.fails {
				if err == nil {
					t.Fatal("benchmarkArmDimension() error = nil, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("benchmarkArmDimension() error = %v", err)
			}
			if got != tc.want {
				t.Errorf("benchmarkArmDimension() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestBenchmarkArmValues 校验 --arms 按维度解析：开关维度取 off / on，自适应条数维度另有 fixed，
// 检索路维度取 keyword / vector / hybrid；空值与 all 取该维度的全部臂，非法取值报错。
func TestBenchmarkArmValues(t *testing.T) {
	cases := []struct {
		name      string
		dimension rag.ArmDimension
		raw       string
		want      []string
		fails     bool
	}{
		{name: "开关维度空值表示全部臂", dimension: rag.ArmDimensionRerank, raw: "", want: []string{"off", "on"}},
		{name: "自适应维度 all 含固定条数臂", dimension: rag.ArmDimensionAdaptive, raw: "all", want: []string{"off", "on", "fixed"}},
		{name: "仅开启", dimension: rag.ArmDimensionRerank, raw: "on", want: []string{"on"}},
		{name: "仅关闭", dimension: rag.ArmDimensionAdaptive, raw: "off", want: []string{"off"}},
		{name: "固定条数臂", dimension: rag.ArmDimensionAdaptive, raw: "fixed", want: []string{"fixed"}},
		{name: "改写维度空值表示全部臂", dimension: rag.ArmDimensionRewrite, raw: "", want: []string{"off", "on"}},
		{name: "改写维度只取关闭", dimension: rag.ArmDimensionRewrite, raw: "off", want: []string{"off"}},
		{name: "逗号清单去重", dimension: rag.ArmDimensionRerank, raw: "on, off ,on", want: []string{"on", "off"}},
		{name: "开关维度拒绝路径名", dimension: rag.ArmDimensionRerank, raw: "keyword", fails: true},
		{name: "非自适应维度拒绝固定条数臂", dimension: rag.ArmDimensionRerank, raw: "fixed", fails: true},
		{name: "检索路维度 all", dimension: rag.ArmDimensionPaths, raw: "all", want: []string{"keyword", "vector", "hybrid"}},
		{name: "检索路维度指定单路", dimension: rag.ArmDimensionPaths, raw: "vector,keyword", want: []string{"vector", "keyword"}},
		{name: "检索路维度拒绝开关取值", dimension: rag.ArmDimensionPaths, raw: "on", fails: true},
		{name: "非法取值", dimension: rag.ArmDimensionAdaptive, raw: "bogus", fails: true},
		{name: "空清单", dimension: rag.ArmDimensionAdaptive, raw: ",", fails: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := viper.New()
			v.Set("arms", tc.raw)
			got, err := benchmarkArmValues(v, tc.dimension)
			if tc.fails {
				if err == nil {
					t.Fatal("benchmarkArmValues() error = nil, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("benchmarkArmValues() error = %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("benchmarkArmValues() = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("benchmarkArmValues()[%d] = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}
