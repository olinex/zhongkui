// 本文件覆盖检索路选择的纯逻辑：两路开关判定，以及 RetrieveOptions 经选项注入后的归一化。
// 全部用例不访问数据库与模型。
package knowledge

import (
	"testing"

	"github.com/cloudwego/eino/components/retriever"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
)

// TestPathsInclude 覆盖两路开关判定：混合模式两路都跑，单路模式只开对应一路。
func TestPathsInclude(t *testing.T) {
	cases := []struct {
		paths       config.RetrievalPaths
		wantVector  bool
		wantKeyword bool
	}{
		{paths: config.RetrievalPathHybrid, wantVector: true, wantKeyword: true},
		{paths: config.RetrievalPathVector, wantVector: true, wantKeyword: false},
		{paths: config.RetrievalPathKeyword, wantVector: false, wantKeyword: true},
	}
	for _, tc := range cases {
		if got := pathsIncludeVector(tc.paths); got != tc.wantVector {
			t.Errorf("pathsIncludeVector(%q) = %v, want %v", tc.paths, got, tc.wantVector)
		}
		if got := pathsIncludeKeyword(tc.paths); got != tc.wantKeyword {
			t.Errorf("pathsIncludeKeyword(%q) = %v, want %v", tc.paths, got, tc.wantKeyword)
		}
	}
}

// TestRetrieveOptionsPaths 覆盖选项注入与归一化：默认取参数 retrieval.paths、显式单路生效，
// 并保持候选条数与最终条数的既有归一化关系。
func TestRetrieveOptionsPaths(t *testing.T) {
	retrieverImpl := &Retriever{params: config.NewParams(config.Settings{
		Retrieval: config.RetrievalSettings{Paths: config.RetrievalPathHybrid, MaxTopK: 5, Candidates: 20},
	})}
	cases := []struct {
		name  string
		opts  []retriever.Option
		want  config.RetrievalPaths
		topK  int
		cands int
	}{
		{name: "default", want: config.RetrievalPathHybrid},
		{name: "keyword", opts: []retriever.Option{WithSearchPaths(config.RetrievalPathKeyword)}, want: config.RetrievalPathKeyword},
		{name: "vector", opts: []retriever.Option{WithSearchPaths(config.RetrievalPathVector)}, want: config.RetrievalPathVector},
		{name: "keyword with maxTopK", opts: []retriever.Option{WithSearchPaths(config.RetrievalPathKeyword), WithRetrieveMaxTopK(3)}, want: config.RetrievalPathKeyword, topK: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := retrieverImpl.retrieveOptions(tc.opts...)
			if o.Paths != tc.want {
				t.Errorf("paths = %q, want %q", o.Paths, tc.want)
			}
			if tc.topK > 0 && o.MaxTopK != tc.topK {
				t.Errorf("maxTopK = %d, want %d", o.MaxTopK, tc.topK)
			}
			if o.Candidates < o.MaxTopK {
				t.Errorf("candidates = %d, want >= maxTopK %d", o.Candidates, o.MaxTopK)
			}
		})
	}
}
