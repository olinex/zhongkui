// Package ragquality 提供 RAG 入库质量闭环的离线回归能力：加载多源黄金语料与标注查询，按来源
// 清洗画像清理正文、按确定性切片模式切片，再用无外部依赖的确定性词法指标（BM25 打分 +
// Recall@5 / MRR@5、结构保真率、噪声清除率、token 长度分布）计算质量并与基线比较，使清洗与
// 切片规则在调整前后可比。本包属于工具层，只用于开发期回归：不联网、不依赖数据库、不引入
// 第三方分词器，整轮回归应在数秒内完成。
package ragquality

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

// goldenDir 是内置黄金语料的目录（相对包目录；go test 的工作目录即包目录）。
const goldenDir = "testdata/golden"

// externalDirEnv 是外部 BEIR 数据集目录的环境变量名。
const externalDirEnv = "RAG_GOLDEN_DIR"

// Document 是一篇待清洗与切片的黄金语料文档。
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
}

// Dataset 是一次回归使用的黄金数据集。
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

// LoadDataset 加载黄金数据集：内置语料始终读取；当环境变量 RAG_GOLDEN_DIR 指向的 BEIR 目录
// 具备 corpus.jsonl、queries.jsonl 与 qrels/test.tsv 时改用该外部数据集。环境变量未设置或目录
// 缺少必需文件时只使用内置语料，不视为错误。
func LoadDataset() (Dataset, error) {
	ds, err := loadBuiltin(goldenDir)
	if err != nil {
		return Dataset{}, err
	}
	dir := strings.TrimSpace(os.Getenv(externalDirEnv))
	if dir == "" {
		return ds, nil
	}
	external, ok, err := loadBEIR(dir)
	if err != nil {
		return Dataset{}, err
	}
	if !ok {
		return ds, nil
	}
	return external, nil
}

// LoadBEIR 加载指定目录下的 BEIR 数据集：目录必须同时具备 corpus.jsonl、queries.jsonl 与
// qrels/test.tsv，任一缺失即返回错误。与 LoadDataset 的「缺失即回退内置语料」不同，本函数供
// 需要显式外部数据集的工具与基准命令使用，缺文件视为调用方错误而非可忽略状态。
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

// loadBuiltin 读取内置黄金语料：corpus 目录下的每个文件即一篇文档（文件名即文档 ID，扩展名决定
// 来源），queries.jsonl 的每一行是一条标注查询。
func loadBuiltin(dir string) (Dataset, error) {
	corpusDir := filepath.Join(dir, "corpus")
	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		return Dataset{}, errors.Wrapf(err, "read golden corpus directory %s", corpusDir)
	}
	docs := make([]Document, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(corpusDir, entry.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			return Dataset{}, errors.Wrapf(err, "read golden corpus file %s", path)
		}
		docs = append(docs, Document{
			ID:     entry.Name(),
			Source: sourceFromFilename(entry.Name()),
			Text:   string(content),
		})
	}
	if len(docs) == 0 {
		return Dataset{}, errors.Newf("golden corpus directory %s contains no document", corpusDir)
	}
	records, err := readJSONLines[queryRecord](filepath.Join(dir, "queries.jsonl"))
	if err != nil {
		return Dataset{}, err
	}
	queries := make([]Query, 0, len(records))
	for i, rec := range records {
		if rec.ID == "" || rec.Query == "" || rec.DocID == "" {
			return Dataset{}, errors.Newf("golden query at line %d must declare id, query and docID", i+1)
		}
		queries = append(queries, Query{
			ID:      rec.ID,
			Text:    rec.Query,
			DocIDs:  []string{rec.DocID},
			Anchors: rec.Anchors,
			Noise:   rec.Noise,
		})
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	sort.Slice(queries, func(i, j int) bool { return queries[i].ID < queries[j].ID })
	return Dataset{Documents: docs, Queries: queries}, nil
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
// ok=false 由调用方回退内置语料。所有语料来源统一按 markdown 处理。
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
	corpusRecords, err := readJSONLines[beirCorpusRecord](corpusPath)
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
	queryRecords, err := readJSONLines[beirQueryRecord](queryPath)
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

// readJSONLines 逐行解析 JSONL 文件：空行跳过，其余行必须能解析为 T。
func readJSONLines[T any](path string) ([]T, error) {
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
