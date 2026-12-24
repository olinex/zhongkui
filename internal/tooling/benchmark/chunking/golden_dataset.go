// 本文件承载切片基准的内置黄金语料加载：语料目录下的每个文件即一篇文档（扩展名决定来源画像），
// queries.jsonl 提供标注查询；可用环境变量指向外部 BEIR 数据集替代内置语料。语料类型与 BEIR
// 读取由 corpus 包提供，本文件只负责「内置语料 → 数据集」的装配。
package chunking

import (
	// 标准库
	"os"
	"path/filepath"
	"sort"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// goldenDir 是内置黄金语料的目录（相对包目录；go test 的工作目录即包目录）。
const goldenDir = "testdata/golden"

// externalDirEnv 是外部 BEIR 数据集目录的环境变量名。
const externalDirEnv = "RAG_GOLDEN_DIR"

// LoadGoldenDataset 加载黄金数据集：内置语料始终读取；当环境变量 RAG_GOLDEN_DIR 指向的 BEIR
// 目录具备 corpus.jsonl、queries.jsonl 与 qrels/test.tsv 时改用该外部数据集。环境变量未设置或
// 目录缺少必需文件时只使用内置语料，不视为错误。
func LoadGoldenDataset() (corpus.Dataset, error) {
	ds, err := loadBuiltin(goldenDir)
	if err != nil {
		return corpus.Dataset{}, err
	}
	dir := strings.TrimSpace(os.Getenv(externalDirEnv))
	if dir == "" {
		return ds, nil
	}
	external, ok, err := corpus.TryLoadBEIR(dir)
	if err != nil {
		return corpus.Dataset{}, err
	}
	if !ok {
		return ds, nil
	}
	return external, nil
}

// loadBuiltin 读取内置黄金语料：corpus 目录下的每个文件即一篇文档（文件名即文档 ID，扩展名决定
// 来源），queries.jsonl 的每一行是一条标注查询。
func loadBuiltin(dir string) (corpus.Dataset, error) {
	corpusDir := filepath.Join(dir, "corpus")
	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		return corpus.Dataset{}, errors.Wrapf(err, "read golden corpus directory %s", corpusDir)
	}
	docs := make([]corpus.Document, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(corpusDir, entry.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			return corpus.Dataset{}, errors.Wrapf(err, "read golden corpus file %s", path)
		}
		docs = append(docs, corpus.Document{
			ID:     entry.Name(),
			Source: sourceFromFilename(entry.Name()),
			Text:   string(content),
		})
	}
	if len(docs) == 0 {
		return corpus.Dataset{}, errors.Newf("golden corpus directory %s contains no document", corpusDir)
	}
	records, err := corpus.ReadJSONLines[queryRecord](filepath.Join(dir, "queries.jsonl"))
	if err != nil {
		return corpus.Dataset{}, err
	}
	queries := make([]corpus.Query, 0, len(records))
	for i, rec := range records {
		if rec.ID == "" || rec.Query == "" || rec.DocID == "" {
			return corpus.Dataset{}, errors.Newf("golden query at line %d must declare id, query and docID", i+1)
		}
		queries = append(queries, corpus.Query{
			ID:      rec.ID,
			Text:    rec.Query,
			DocIDs:  []string{rec.DocID},
			Anchors: rec.Anchors,
			Noise:   rec.Noise,
		})
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	sort.Slice(queries, func(i, j int) bool { return queries[i].ID < queries[j].ID })
	return corpus.Dataset{Documents: docs, Queries: queries}, nil
}

// queryRecord 是内置标注集 queries.jsonl 的单行结构。
type queryRecord struct {
	// ID 查询 ID
	ID string `json:"id"`
	// Query 查询文本
	Query string `json:"query"`
	// DocID 查询标注的文档 ID
	DocID string `json:"docID"`
	// Anchors 必须命中的原文片段
	Anchors []string `json:"anchors"`
	// Noise 清洗后不得出现的噪声片段
	Noise []string `json:"noise"`
}

// sourceFromFilename 按文件名识别文档来源：优先取倒数第二段扩展名（docconv 转换样文以
// `report.pdf.md` 的形式同时记录原始来源与产物扩展名），再取最后一段扩展名；识别不出时按
// markdown 处理。
func sourceFromFilename(name string) llm.Source {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	if src, ok := sourceByExt(filepath.Ext(base)); ok {
		return src
	}
	if src, ok := sourceByExt(filepath.Ext(name)); ok {
		return src
	}
	return llm.SourceMarkdown
}

// sourceByExt 把扩展名（含前导点，大小写不敏感）映射为文档来源。
func sourceByExt(ext string) (llm.Source, bool) {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "md", "markdown":
		return llm.SourceMarkdown, true
	case "txt", "text":
		return llm.SourceTxt, true
	case "pdf":
		return llm.SourcePDF, true
	case "docx", "doc":
		return llm.SourceDOCX, true
	default:
		return "", false
	}
}
