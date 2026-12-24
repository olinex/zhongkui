// 本文件承载基准语料的类型声明与 BEIR 目录加载：语料、查询、相关性标注与数据集规模信息，
// 供切片基准与 RAG 端到端基准共用同一份语料口径。
package corpus

import (
	// 标准库
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// Document 是一篇待清洗与切片的语料文档。
type Document struct {
	// ID 文档 ID：内置形态取文件名（如 report.pdf.md），BEIR 形态取语料的 _id
	ID string
	// Source 文档来源，决定清洗画像与切片时的结构解释开关
	Source llm.Source
	// Text 文档正文：内置形态为文件原文，BEIR 形态为标题与正文拼接后的文本
	Text string
}

// Query 是一条标注查询：anchors 用于判定分块相关性，noise 用于判定噪声是否被清除。
type Query struct {
	// ID 查询 ID
	ID string
	// Text 查询文本
	Text string
	// DocIDs 查询指向的文档 ID：内置形态为标注文档，BEIR 形态为 qrels 中得分大于 0 的文档
	DocIDs []string
	// Anchors 必须命中的原文片段，分块包含其中任一即视为相关（BEIR 形态为空）
	Anchors []string
	// Noise 清洗后不得出现在任何分块中的噪声片段（页眉、页码、控制字符等）
	Noise []string
	// Answer 金标答案（答案级评测的口径）：只由内置长文档数据集提供，BEIR 数据集的 qrels 只
	// 标注相关性、没有答案文本，故为空。
	Answer string
}

// Dataset 是一次基准使用的数据集。
type Dataset struct {
	// Documents 文档集合，按 ID 升序排列
	Documents []Document
	// Queries 查询集合，按 ID 升序排列
	Queries []Query
	// Qrels 查询到相关文档得分的映射，仅 BEIR 形态非空
	Qrels map[string]map[string]int
	// External 是否为外部 BEIR 数据集，决定相关性判定口径（anchors 或 qrels）
	External bool
}

// DatasetInfo 描述一次基准使用的数据集与裁剪规模（报告与基线指纹共用）。
type DatasetInfo struct {
	// Name 数据集名称
	Name string `json:"name"`
	// Source 来源：local / cache / download
	Source string `json:"source"`
	// Dir 实际读取的 BEIR 目录
	Dir string `json:"dir"`
	// Scale 规模档位
	Scale string `json:"scale"`
	// TotalDocs 数据集文档总数
	TotalDocs int `json:"totalDocs"`
	// UsedDocs 参与基准的文档数
	UsedDocs int `json:"usedDocs"`
	// TotalQueries 数据集查询总数
	TotalQueries int `json:"totalQueries"`
	// UsedQueries 参与基准的查询数
	UsedQueries int `json:"usedQueries"`
}

// LoadBEIR 加载指定目录下的 BEIR 数据集：目录必须同时具备 corpus.jsonl、queries.jsonl 与
// qrels/test.tsv，任一缺失即返回错误。缺文件视为调用方错误而非可忽略状态。
func LoadBEIR(dir string) (Dataset, error) {
	ds, ok, err := loadBEIR(dir)
	if err != nil {
		return Dataset{}, err
	}
	if !ok {
		return Dataset{}, errors.Newf("BEIR dataset directory %s must contain corpus.jsonl, queries.jsonl and qrels/test.tsv", dir)
	}
	return ds, nil
}

// TryLoadBEIR 尝试加载给定目录的 BEIR 数据集：三个文件缺任一时返回 ok=false 由调用方回退，
// 其余错误照常返回。供「环境变量指定目录、缺失即回退」的场景使用。
func TryLoadBEIR(dir string) (Dataset, bool, error) {
	return loadBEIR(dir)
}

// beirCorpusRecord 是 BEIR corpus.jsonl 的单行结构。
type beirCorpusRecord struct {
	// ID 语料 ID
	ID string `json:"_id"`
	// Text 语料正文
	Text string `json:"text"`
	// Title 语料标题
	Title string `json:"title"`
}

// beirQueryRecord 是 BEIR queries.jsonl 的单行结构。
type beirQueryRecord struct {
	// ID 查询 ID
	ID string `json:"_id"`
	// Text 查询文本
	Text string `json:"text"`
}

// loadBEIR 加载 BEIR 目录约定的外部数据集：三个文件齐备时返回数据集与 ok=true，任一缺失时返回
// ok=false 由调用方决定是否回退。所有语料来源统一按 markdown 处理。
func loadBEIR(dir string) (Dataset, bool, error) {
	corpusPath := filepath.Join(dir, "corpus.jsonl")
	queryPath := filepath.Join(dir, "queries.jsonl")
	qrelsPath := filepath.Join(dir, "qrels", "test.tsv")
	for _, path := range []string{corpusPath, queryPath, qrelsPath} {
		if _, err := os.Stat(path); err != nil {
			if os.IsNotExist(err) {
				return Dataset{}, false, nil
			}
			return Dataset{}, false, errors.Wrapf(err, "stat BEIR file %s", path)
		}
	}
	corpusRecords, err := ReadJSONLines[beirCorpusRecord](corpusPath)
	if err != nil {
		return Dataset{}, false, err
	}
	docs := make([]Document, 0, len(corpusRecords))
	for i, rec := range corpusRecords {
		if rec.ID == "" {
			return Dataset{}, false, errors.Newf("BEIR corpus record at line %d has empty _id", i+1)
		}
		docs = append(docs, Document{
			ID:     rec.ID,
			Source: llm.SourceMarkdown,
			Text:   joinTitleAndText(rec.Title, rec.Text),
		})
	}
	qrels, err := readQrels(qrelsPath)
	if err != nil {
		return Dataset{}, false, err
	}
	queryRecords, err := ReadJSONLines[beirQueryRecord](queryPath)
	if err != nil {
		return Dataset{}, false, err
	}
	queries := make([]Query, 0, len(queryRecords))
	for i, rec := range queryRecords {
		if rec.ID == "" || rec.Text == "" {
			return Dataset{}, false, errors.Newf("BEIR query record at line %d must declare _id and text", i+1)
		}
		queries = append(queries, Query{
			ID:     rec.ID,
			Text:   rec.Text,
			DocIDs: relevantDocIDs(qrels[rec.ID]),
		})
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	sort.Slice(queries, func(i, j int) bool { return queries[i].ID < queries[j].ID })
	return Dataset{Documents: docs, Queries: queries, Qrels: qrels, External: true}, true, nil
}

// joinTitleAndText 拼接标题与正文：标题非空时以空行分隔放在正文之前，便于标题中的关键词参与
// 检索；两者都为空时返回空串。
func joinTitleAndText(title, text string) string {
	title = strings.TrimSpace(title)
	text = strings.TrimSpace(text)
	switch {
	case title == "":
		return text
	case text == "":
		return title
	default:
		return title + "\n\n" + text
	}
}

// relevantDocIDs 返回 qrels 中得分大于 0 的文档 ID（升序），忽略得分为 0 与负数的标注。
func relevantDocIDs(scores map[string]int) []string {
	ids := make([]string, 0, len(scores))
	for id, score := range scores {
		if score > 0 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// readQrels 解析 BEIR 的相关性标注文件（query-id、corpus-id、score 三列，制表符分隔），表头行与
// 空行跳过。
func readQrels(path string) (map[string]map[string]int, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.Wrapf(err, "open BEIR qrels %s", path)
	}
	defer func() {
		_ = file.Close()
	}()
	qrels := make(map[string]map[string]int)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		row := strings.TrimSpace(scanner.Text())
		if row == "" {
			continue
		}
		fields := strings.Split(row, "\t")
		if len(fields) < 3 {
			return nil, errors.Newf("BEIR qrels %s line %d must have 3 tab separated fields", path, line)
		}
		score, convErr := strconv.Atoi(strings.TrimSpace(fields[2]))
		if convErr != nil {
			// 首行为表头（query-id、corpus-id、score），不是标注数据
			continue
		}
		queryID := strings.TrimSpace(fields[0])
		corpusID := strings.TrimSpace(fields[1])
		if queryID == "" || corpusID == "" {
			return nil, errors.Newf("BEIR qrels %s line %d has empty id", path, line)
		}
		if qrels[queryID] == nil {
			qrels[queryID] = make(map[string]int)
		}
		qrels[queryID][corpusID] = score
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.Wrapf(err, "scan BEIR qrels %s", path)
	}
	return qrels, nil
}

// ReadJSONLines 逐行解析 JSONL 文件：空行跳过，其余行必须能解析为 T。切片基准的内置标注集与
// BEIR 数据集共用同一读取口径。
func ReadJSONLines[T any](path string) ([]T, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.Wrapf(err, "open json lines file %s", path)
	}
	defer func() {
		_ = file.Close()
	}()
	var out []T
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		row := strings.TrimSpace(scanner.Text())
		if row == "" {
			continue
		}
		var value T
		if err := json.Unmarshal([]byte(row), &value); err != nil {
			return nil, errors.Wrapf(err, "parse json lines file %s line %d", path, line)
		}
		out = append(out, value)
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.Wrapf(err, "scan json lines file %s", path)
	}
	return out, nil
}
