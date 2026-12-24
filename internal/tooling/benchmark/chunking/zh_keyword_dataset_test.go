// 本文件校验中文专名基准集（testdata/zh-keyword）自身的一致性：三条 BEIR 文件齐备、
// 每条查询都有指向语料内文档的标注、每条语料至少被一条查询标注。数据集是分路指标的口径来源，
// 标注漏写或 ID 拼错会让召回率静默失真，因此用测试而非人工核对来守住。
package chunking

import (
	"path/filepath"
	"testing"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// zhKeywordDatasetDir 是中文专名基准集的目录（相对包目录）。
var zhKeywordDatasetDir = filepath.Join("testdata", "zh-keyword")

// TestZhKeywordDataset 校验中文专名基准集的完整性：语料与查询可加载、qrels 只指向已知文档、
// 每条查询都有相关文档、每篇文档至少被一条查询覆盖，且同时包含短专名与完整问句两类查询。
func TestZhKeywordDataset(t *testing.T) {
	ds, err := corpus.LoadBEIR(zhKeywordDatasetDir)
	if err != nil {
		t.Fatalf("load %s error = %v", zhKeywordDatasetDir, err)
	}
	if !ds.External {
		t.Error("dataset is not external BEIR form, want External=true")
	}
	docs := make(map[string]bool, len(ds.Documents))
	for _, doc := range ds.Documents {
		docs[doc.ID] = true
	}
	covered := make(map[string]bool, len(docs))
	shortQueries := 0
	for _, query := range ds.Queries {
		if len(query.DocIDs) == 0 {
			t.Errorf("query %q has no relevant document", query.ID)
			continue
		}
		for _, id := range query.DocIDs {
			if !docs[id] {
				t.Errorf("query %q refers to unknown document %q", query.ID, id)
			}
			covered[id] = true
		}
		if len([]rune(query.Text)) <= 6 {
			shortQueries++
		}
	}
	if shortQueries == 0 {
		t.Error("dataset has no short query, want short proper-noun queries to cover the weak recall case")
	}
	if shortQueries == len(ds.Queries) {
		t.Error("dataset has only short queries, want natural questions as well")
	}
	for id := range docs {
		if !covered[id] {
			t.Errorf("document %q is not annotated by any query", id)
		}
	}
}
