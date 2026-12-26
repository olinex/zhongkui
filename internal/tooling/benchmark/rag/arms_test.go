// 本文件覆盖基准臂的纯逻辑：臂构造、短名、门禁范围与维度取值清单，全部用例不依赖数据库与模型。
package rag

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
)

// TestArmFor 校验各维度只翻转一个开关：未变化的开关取行为参数当前值。
func TestArmFor(t *testing.T) {
	settings := config.Settings{Retrieval: config.RetrievalSettings{FineRerank: false, AdaptiveTopK: true}}

	if got := ArmFor(ArmDimensionRerank, true, settings); got != (Arm{FineRerank: true, AdaptiveTopK: true}) {
		t.Errorf("rerank on arm = %+v, want fine rerank on with adaptive kept", got)
	}
	if got := ArmFor(ArmDimensionRerank, false, settings); got != (Arm{FineRerank: false, AdaptiveTopK: true}) {
		t.Errorf("rerank off arm = %+v, want fine rerank off with adaptive kept", got)
	}
	if got := ArmFor(ArmDimensionAdaptive, false, settings); got != (Arm{FineRerank: false, AdaptiveTopK: false}) {
		t.Errorf("adaptive off arm = %+v, want adaptive off with fine rerank kept", got)
	}
	if got := ArmFor(ArmDimensionAdaptive, true, settings); got != (Arm{FineRerank: false, AdaptiveTopK: true}) {
		t.Errorf("adaptive on arm = %+v, want adaptive on with fine rerank kept", got)
	}
	if got := ArmFor(ArmDimensionRewrite, true, settings); got != (Arm{FineRerank: false, AdaptiveTopK: true, Rewrite: true}) {
		t.Errorf("rewrite on arm = %+v, want rewrite on with the other switches kept", got)
	}
	if got := ArmFor(ArmDimensionRewrite, false, settings); got != (Arm{FineRerank: false, AdaptiveTopK: true}) {
		t.Errorf("rewrite off arm = %+v, want rewrite off with the other switches kept", got)
	}
}

// TestArmID 校验臂短名取自所属维度翻转的开关，而不是另一项开关。
func TestArmID(t *testing.T) {
	arm := Arm{FineRerank: false, AdaptiveTopK: true, Rewrite: true}
	if got := arm.ID(ArmDimensionRerank); got != "off" {
		t.Errorf("rerank ID = %q, want off", got)
	}
	if got := arm.ID(ArmDimensionAdaptive); got != "on" {
		t.Errorf("adaptive ID = %q, want on", got)
	}
	if got := arm.ID(ArmDimensionRewrite); got != "on" {
		t.Errorf("rewrite ID = %q, want on", got)
	}
}

// TestArmGateable 校验门禁范围：开启精细重排或查询改写的臂不参与基线比较，其余臂的检索是确定性的。
func TestArmGateable(t *testing.T) {
	cases := []struct {
		dimension ArmDimension
		arm       Arm
		want      bool
	}{
		{dimension: ArmDimensionRerank, arm: Arm{FineRerank: false}, want: true},
		{dimension: ArmDimensionRerank, arm: Arm{FineRerank: true}, want: false},
		{dimension: ArmDimensionAdaptive, arm: Arm{AdaptiveTopK: false}, want: true},
		{dimension: ArmDimensionAdaptive, arm: Arm{AdaptiveTopK: true}, want: true},
		{dimension: ArmDimensionRewrite, arm: Arm{Rewrite: false}, want: true},
		{dimension: ArmDimensionRewrite, arm: Arm{Rewrite: true}, want: false},
	}
	for _, tc := range cases {
		if got := ArmGateable(tc.dimension, tc.arm); got != tc.want {
			t.Errorf("ArmGateable(%s, %+v) = %v, want %v", tc.dimension, tc.arm, got, tc.want)
		}
	}
}

// TestArmDimensionValues 校验维度取值清单：rerank、adaptive、rewrite、paths 依次排列，且与常量声明一致。
func TestArmDimensionValues(t *testing.T) {
	values := ArmDimensionValues()
	want := []string{
		string(ArmDimensionRerank), string(ArmDimensionAdaptive),
		string(ArmDimensionRewrite), string(ArmDimensionPaths),
	}
	if len(values) != len(want) {
		t.Fatalf("values = %v, want %v", values, want)
	}
	for i := range want {
		if values[i] != want[i] {
			t.Errorf("values[%d] = %q, want %q", i, values[i], want[i])
		}
	}
}

// TestPathArm 校验检索路维度的臂：只覆盖执行的路，其余开关取行为参数当前值；短名即路径名，
// 该维度全部可门禁（单路检索是确定性的）。
func TestPathArm(t *testing.T) {
	settings := config.Settings{Retrieval: config.RetrievalSettings{FineRerank: true, AdaptiveTopK: false, QueryRewriteEnabled: true}}
	arm := PathArm(settings, config.RetrievalPathKeyword)
	if arm.Paths != config.RetrievalPathKeyword {
		t.Errorf("Paths = %q, want %q", arm.Paths, config.RetrievalPathKeyword)
	}
	if !arm.FineRerank || arm.AdaptiveTopK || !arm.Rewrite {
		t.Errorf("arm = %+v, want fine rerank and rewrite kept on and adaptive kept off", arm)
	}
	if got := arm.ID(ArmDimensionPaths); got != string(config.RetrievalPathKeyword) {
		t.Errorf("paths ID = %q, want %q", got, config.RetrievalPathKeyword)
	}
	if !ArmGateable(ArmDimensionPaths, arm) {
		t.Error("检索路维度的臂应参与基线门禁")
	}
	if got := (Arm{}).ID(ArmDimensionPaths); got != string(config.RetrievalPathHybrid) {
		t.Errorf("空 Paths 的短名 = %q, want hybrid", got)
	}
}

// TestArmDimensionValuesPaths 校验检索路维度的臂取值顺序：两条单路在前、混合在后。
func TestArmDimensionValuesPaths(t *testing.T) {
	want := []string{string(config.RetrievalPathKeyword), string(config.RetrievalPathVector), string(config.RetrievalPathHybrid)}
	values := PathArmValues()
	if len(values) != len(want) {
		t.Fatalf("values = %v, want %v", values, want)
	}
	for i := range want {
		if values[i] != want[i] {
			t.Errorf("values[%d] = %q, want %q", i, values[i], want[i])
		}
	}
}
