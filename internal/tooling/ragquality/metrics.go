package ragquality

import (
	// 标准库
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	// 第三方
	"github.com/cloudwego/eino/schema"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/docclean"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// 回归使用的切片预算，与 chunking 参数的出厂默认值一致（上限 512、下限 256、重叠 64 token）。
const (
	// chunkSizeTokens 单块 token 上限
	chunkSizeTokens = 512
	// chunkMinSizeTokens 单块 token 下限
	chunkMinSizeTokens = 256
	// chunkOverlapTokens 接缝复用的 token 上限
	chunkOverlapTokens = 64
)

// 检索评估与打分口径。
const (
	// DefaultTopK 检索评估的默认截断深度 K：指标按前 K 条计算，调用方可按需覆盖
	DefaultTopK = 5
	// bm25K1 BM25 词频饱和参数（固定值，保证基线可比）
	bm25K1 = 1.2
	// bm25B BM25 长度归一参数（固定值，保证基线可比）
	bm25B = 0.75
)

// 基线比较容差：检索指标允许下降 retrievalTolerance，长度指标允许上升 lengthTolerance。
const (
	// retrievalTolerance Recall@K、MRR@K、NDCG@K 与 Precision@K 的下降容差
	retrievalTolerance = 0.001
	// lengthTolerance 过短率与超长率的上升容差
	lengthTolerance = 0.005
)

// 输出相关的固定口径。
const (
	// previewRunes 失败明细中分块正文预览的 rune 数
	previewRunes = 80
	// baselinePath 基线文件路径（相对包目录；go test 的工作目录即包目录）
	baselinePath = "testdata/golden/baseline.json"
	// updateBaselineEnv 刷新基线的环境变量名：设置为 1 时重写基线文件
	updateBaselineEnv = "RAG_GOLDEN_UPDATE"
)

// Mode 是确定性切片模式的取值类型，字符串取值与 chunking.mode 一致。
type Mode string

// 确定性切片模式取值。
const (
	// ModeStructural 结构感知切片（MarkdownChunker）
	ModeStructural Mode = "structural"
	// ModeRecursive 多级分隔符递归降级切片（RecursiveChunker）
	ModeRecursive Mode = "recursive"
)

// Modes 返回参与回归的确定性切片模式，声明顺序即报告与基线文件的顺序；semantic 模式依赖模型
// 输出，不属于确定性门禁。
func Modes() []Mode {
	return []Mode{ModeStructural, ModeRecursive}
}

// Chunk 是一个分块及其检索评估与长度统计所需的信息。
type Chunk struct {
	// ID 分块 ID（文档 ID#序号）
	ID string
	// DocID 所属文档 ID
	DocID string
	// Content 分块正文
	Content string
	// Tokens 分块正文按 llm.EstimateTokens 估算的 token 数
	Tokens int
	// Atomic 是否为原子分块（围栏代码块或表格），长度指标对其豁免
	Atomic bool
}

// Metrics 是单个模式的汇总指标。
type Metrics struct {
	// TopK 本次评估的截断深度 K，即各 @K 指标中的 K
	TopK int
	// RecallAtK 检索召回率（内置形态按 anchors、BEIR 形态按 qrels 判定相关性）
	RecallAtK float64
	// MRRAtK 首个相关分块的平均倒数排名
	MRRAtK float64
	// NDCGAtK 检索归一化折损累计增益（qrels 分级增益；内置形态每条相关分块增益为 1）
	NDCGAtK float64
	// PrecisionAtK 前 K 个分块中相关分块的占比（分母固定为 K）
	PrecisionAtK float64
	// StructureFidelity 结构保真率（通过结构检查的文档占比，硬门槛必须为 1）
	StructureFidelity float64
	// NoiseClearance 噪声清除率（未出现在任何分块中的噪声片段占比，硬门槛必须为 1）
	NoiseClearance float64
	// TooShortRate 非原子分块中估算低于 chunkMinSizeTokens 的占比
	TooShortRate float64
	// TooLongRate 非原子分块中估算超过 chunkSizeTokens 的占比
	TooLongRate float64
	// Documents 参与回归的文档数
	Documents int
	// QueryCount 参与检索评估的查询数：声明了相关性但语料中没有相关分块的查询（如 anchors 被
	// 分块边界切断）按 0 分计入，不从分母剔除
	QueryCount int
	// ChunkCount 分块总数
	ChunkCount int
}

// QueryResult 是单条查询在某个模式下的检索结果。
type QueryResult struct {
	// ID 查询 ID
	ID string
	// HitRank 首个相关分块的排名（1 起；0 表示前 K 内没有相关分块）
	HitRank int
	// Recall 该查询的 Recall@K（命中相关分块数除以相关分块总数；没有相关分块时为 0）
	Recall float64
	// MRR 该查询的 MRR@K
	MRR float64
	// NDCG 该查询的 NDCG@K
	NDCG float64
	// Precision 该查询的 Precision@K（前 K 个分块中相关分块数除以 K）
	Precision float64
	// Top 按 BM25 从高到低排列的前 K 个分块
	Top []Chunk
}

// ModeReport 是单个模式的回归结果：汇总指标、逐查询结果与失败明细。
type ModeReport struct {
	// Mode 切片模式
	Mode Mode
	// Metrics 汇总指标
	Metrics Metrics
	// Queries 参与检索评估的逐查询结果
	Queries []QueryResult
	// StructureFailures 结构保真失败明细（文档 ID 与失败片段）
	StructureFailures []string
	// NoiseFailures 噪声清除失败明细（噪声片段与命中的分块）
	NoiseFailures []string
	// Chunks 全部分块（按文档 ID 与分块序号排列）
	Chunks []Chunk
}

// Evaluate 对数据集按模式执行「清洗 → 切片 → 指标」：清洗按文档来源选择画像，切片使用与索引
// 链路一致的预算参数，指标包含检索、结构、噪声与长度四类；检索指标按前 topK 条计算，topK
// 非正数时取 DefaultTopK。
func Evaluate(ds Dataset, mode Mode, topK int) (ModeReport, error) {
	if topK <= 0 {
		topK = DefaultTopK
	}
	report := ModeReport{Mode: mode, Metrics: Metrics{Documents: len(ds.Documents), TopK: topK}}
	cleaned := make(map[string]string, len(ds.Documents))
	chunksByDoc := make(map[string][]Chunk, len(ds.Documents))
	for _, doc := range ds.Documents {
		profile, _ := docclean.ProfileFor(docclean.Source(doc.Source))
		text, _ := docclean.Clean(doc.Text, profile)
		cleaned[doc.ID] = text
		chunks, err := chunkDocument(doc, text, mode)
		if err != nil {
			return ModeReport{}, err
		}
		chunksByDoc[doc.ID] = chunks
		report.Chunks = append(report.Chunks, chunks...)
	}
	report.Metrics.ChunkCount = len(report.Chunks)
	report.Metrics.StructureFidelity, report.StructureFailures = structureFidelity(ds, cleaned, chunksByDoc)
	fragments := noiseFragments(ds.Queries)
	missing, noiseDetails := noiseHits(fragments, report.Chunks)
	report.NoiseFailures = noiseDetails
	report.Metrics.NoiseClearance = 1
	if len(fragments) > 0 {
		report.Metrics.NoiseClearance = 1 - float64(missing)/float64(len(fragments))
	}
	report.Metrics.TooShortRate, report.Metrics.TooLongRate = lengthRates(report.Chunks)
	results := queryResults(ds, report.Chunks, topK)
	report.Queries = results
	report.Metrics.QueryCount = len(results)
	report.Metrics.RecallAtK, report.Metrics.MRRAtK, report.Metrics.NDCGAtK, report.Metrics.PrecisionAtK = meanRetrieval(results)
	return report, nil
}

// EvaluableQueryCount 返回数据集里声明了相关性的查询数：内置形态要求声明 anchors，BEIR 形态要求
// 声明 qrels 命中文档。Evaluate 的 QueryCount 必须与该值一致，否则说明有可评估查询被静默剔除。
func EvaluableQueryCount(ds Dataset) int {
	count := 0
	for _, q := range ds.Queries {
		if len(q.Anchors) > 0 || (ds.External && len(q.DocIDs) > 0) {
			count++
		}
	}
	return count
}

// chunkDocument 按模式清洗后的正文切片单篇文档，返回该文档的分块。
func chunkDocument(doc Document, cleaned string, mode Mode) ([]Chunk, error) {
	src := []*schema.Document{{ID: doc.ID, Content: cleaned}}
	var (
		out []*schema.Document
		err error
	)
	switch mode {
	case ModeStructural:
		out, err = llm.NewMarkdownChunker(doc.Source, chunkSizeTokens, chunkOverlapTokens, chunkMinSizeTokens).
			Transform(context.Background(), src)
	case ModeRecursive:
		out, err = llm.NewRecursiveChunker(doc.Source, chunkSizeTokens, chunkOverlapTokens, chunkMinSizeTokens).
			Transform(context.Background(), src)
	default:
		return nil, errors.Newf("unknown chunking mode %q", string(mode))
	}
	if err != nil {
		return nil, errors.Wrapf(err, "chunk document %s in mode %s", doc.ID, string(mode))
	}
	chunks := make([]Chunk, 0, len(out))
	for _, chunk := range out {
		chunks = append(chunks, Chunk{
			ID:      chunk.ID,
			DocID:   doc.ID,
			Content: chunk.Content,
			Tokens:  llm.EstimateTokens(chunk.Content),
			Atomic:  isAtomic(chunk.Content),
		})
	}
	return chunks, nil
}

// isAtomic 报告分块正文是否为原子单元（围栏代码块或表格）：长度指标对原子块豁免，因为超长原子
// 块按语义优先整体保留。
func isAtomic(content string) bool {
	for _, kind := range llm.DescribeChunk(content) {
		if kind == llm.ChunkUnitCode || kind == llm.ChunkUnitTable {
			return true
		}
	}
	return false
}

// explainsMarkdown 报告来源是否解释 markdown 结构：markdown、pdf 与 docx（经 docconv 转换后同为
// markdown 形态）解释结构；txt 不解释，其正文没有需要保真的结构。
func explainsMarkdown(source llm.Source) bool {
	switch source {
	case llm.SourceMarkdown, llm.SourcePDF, llm.SourceDOCX:
		return true
	default:
		return false
	}
}

// fenceBlock 是一个围栏代码块。
type fenceBlock struct {
	// text 代码块文本（含围栏行，行间以换行连接）
	text string
	// closed 是否找到闭合围栏；未闭合的围栏延伸到文末
	closed bool
}

// fenceBlocks 提取文本中的围栏代码块，口径与切片器的行级围栏解析一致：跳过行首空白后以至少三个
// 反引号或波浪号开头的行为开启行，闭合行需同字符且长度不少于开启行。
func fenceBlocks(text string) []fenceBlock {
	lines := strings.Split(text, "\n")
	var out []fenceBlock
	for i := 0; i < len(lines); {
		mark, width, ok := fenceOpener(lines[i])
		if !ok {
			i++
			continue
		}
		block := []string{lines[i]}
		closed := false
		next := i + 1
		for next < len(lines) {
			block = append(block, lines[next])
			if isFenceCloser(lines[next], mark, width) {
				closed = true
				next++
				break
			}
			next++
		}
		out = append(out, fenceBlock{text: strings.Join(block, "\n"), closed: closed})
		i = next
	}
	return out
}

// fenceOpener 判断行是否为围栏开启行，返回围栏字符与连续长度。
func fenceOpener(line string) (mark byte, width int, ok bool) {
	t := strings.TrimLeft(line, " \t")
	if len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return 0, 0, false
	}
	for width < len(t) && t[width] == t[0] {
		width++
	}
	if width < 3 {
		return 0, 0, false
	}
	return t[0], width, true
}

// isFenceCloser 判断行是否为闭合给定围栏的闭合行。
func isFenceCloser(line string, mark byte, width int) bool {
	t := strings.TrimLeft(line, " \t")
	n := 0
	for n < len(t) && t[n] == mark {
		n++
	}
	return n >= width
}

// tableBlock 是一个 GFM 表格块。
type tableBlock struct {
	// text 表格文本（表格行按序以换行连接）
	text string
	// columns 逐行的列数
	columns []int
}

// tableBlocks 提取表格块：连续以 | 开头的行构成一个表格，列数按行内单元格数计算（去掉首尾竖线
// 带来的空单元）。
func tableBlocks(text string) []tableBlock {
	lines := strings.Split(text, "\n")
	var out []tableBlock
	for i := 0; i < len(lines); {
		if !isTableRow(lines[i]) {
			i++
			continue
		}
		rows := make([]string, 0, 8)
		columns := make([]int, 0, 8)
		for i < len(lines) && isTableRow(lines[i]) {
			rows = append(rows, lines[i])
			columns = append(columns, tableColumns(lines[i]))
			i++
		}
		out = append(out, tableBlock{text: strings.Join(rows, "\n"), columns: columns})
	}
	return out
}

// isTableRow 报告行是否为表格行（跳过行首空白后以 | 开头）。
func isTableRow(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " \t"), "|")
}

// tableColumns 返回表格行去掉首尾竖线后的单元格数。
func tableColumns(row string) int {
	parts := strings.Split(strings.TrimSpace(row), "|")
	if len(parts) < 2 {
		return 0
	}
	parts = parts[1:]
	if strings.TrimSpace(parts[len(parts)-1]) == "" {
		parts = parts[:len(parts)-1]
	}
	return len(parts)
}

// structureFidelity 返回结构保真率与失败明细：分母为解释 markdown 结构的文档数，txt 等不解释
// 结构的来源不参与计算。
func structureFidelity(ds Dataset, cleaned map[string]string, chunksByDoc map[string][]Chunk) (float64, []string) {
	checked, failed := 0, 0
	var failures []string
	for _, doc := range ds.Documents {
		if !explainsMarkdown(doc.Source) {
			continue
		}
		checked++
		details := structureFailures(doc, cleaned[doc.ID], chunksByDoc[doc.ID])
		if len(details) > 0 {
			failed++
			failures = append(failures, details...)
		}
	}
	if checked == 0 {
		return 1, nil
	}
	return 1 - float64(failed)/float64(checked), failures
}

// structureFailures 检查单篇文档的结构保真：围栏代码块成对且内容与清洗前逐字节一致，表格行列数
// 不变，代码块与表格完整出现在某个分块中。返回空切片表示该文档通过。
func structureFailures(doc Document, cleaned string, chunks []Chunk) []string {
	var failures []string
	rawFences := fenceBlocks(doc.Text)
	cleanFences := fenceBlocks(cleaned)
	if len(rawFences) != len(cleanFences) {
		failures = append(failures, fmt.Sprintf("文档 %s 清洗前后围栏代码块数量不同：%d -> %d",
			doc.ID, len(rawFences), len(cleanFences)))
	}
	for i := 0; i < len(rawFences) && i < len(cleanFences); i++ {
		raw, cleanedFence := rawFences[i], cleanFences[i]
		if !raw.closed || !cleanedFence.closed {
			failures = append(failures, fmt.Sprintf("文档 %s 第 %d 个围栏代码块未成对：%s",
				doc.ID, i+1, previewText(raw.text)))
		}
		if raw.text != cleanedFence.text {
			failures = append(failures, fmt.Sprintf("文档 %s 第 %d 个围栏代码块内容与清洗前不一致：%s",
				doc.ID, i+1, previewText(raw.text)))
		}
		if !containsInChunks(chunks, raw.text) {
			failures = append(failures, fmt.Sprintf("文档 %s 第 %d 个围栏代码块未完整出现在任何分块中：%s",
				doc.ID, i+1, previewText(raw.text)))
		}
	}
	rawTables := tableBlocks(doc.Text)
	cleanTables := tableBlocks(cleaned)
	if len(rawTables) != len(cleanTables) {
		failures = append(failures, fmt.Sprintf("文档 %s 清洗前后表格数量不同：%d -> %d",
			doc.ID, len(rawTables), len(cleanTables)))
	}
	for i := 0; i < len(rawTables) && i < len(cleanTables); i++ {
		raw, cleanedTable := rawTables[i], cleanTables[i]
		if !sameColumns(raw.columns, cleanedTable.columns) {
			failures = append(failures, fmt.Sprintf("文档 %s 第 %d 个表格的行数或列数与清洗前不一致：%s",
				doc.ID, i+1, previewText(raw.text)))
		}
		if raw.text != cleanedTable.text {
			failures = append(failures, fmt.Sprintf("文档 %s 第 %d 个表格内容与清洗前不一致：%s",
				doc.ID, i+1, previewText(raw.text)))
		}
		if !containsInChunks(chunks, raw.text) {
			failures = append(failures, fmt.Sprintf("文档 %s 第 %d 个表格未完整出现在任何分块中：%s",
				doc.ID, i+1, previewText(raw.text)))
		}
	}
	return failures
}

// sameColumns 报告两个逐行列数序列是否完全一致。
func sameColumns(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// containsInChunks 报告片段是否作为连续子串完整出现在某个分块正文中。
func containsInChunks(chunks []Chunk, fragment string) bool {
	for _, chunk := range chunks {
		if strings.Contains(chunk.Content, fragment) {
			return true
		}
	}
	return false
}

// noiseFragments 汇总全部查询的噪声片段：去重并按字典序排序，保证判定顺序与输出稳定。
func noiseFragments(queries []Query) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, q := range queries {
		for _, fragment := range q.Noise {
			if fragment == "" {
				continue
			}
			if _, ok := seen[fragment]; ok {
				continue
			}
			seen[fragment] = struct{}{}
			out = append(out, fragment)
		}
	}
	sort.Strings(out)
	return out
}

// noiseHits 返回出现于任一分块的噪声片段数量与逐条明细：命中即说明该噪声未被清除。
func noiseHits(fragments []string, chunks []Chunk) (int, []string) {
	missing := 0
	var details []string
	for _, fragment := range fragments {
		hit := false
		for _, chunk := range chunks {
			if !strings.Contains(chunk.Content, fragment) {
				continue
			}
			hit = true
			details = append(details, fmt.Sprintf("噪声片段 %q 出现在分块 %s：%s",
				fragment, chunk.ID, previewText(chunk.Content)))
		}
		if hit {
			missing++
		}
	}
	return missing, details
}

// lengthRates 返回非原子分块的过短率与超长率：分母为非原子分块数，原子块（围栏代码块、表格）
// 因语义优先整体保留而豁免；没有非原子分块时两者均为 0。
func lengthRates(chunks []Chunk) (tooShort, tooLong float64) {
	total, short, long := 0, 0, 0
	for _, chunk := range chunks {
		if chunk.Atomic {
			continue
		}
		total++
		if chunk.Tokens < chunkMinSizeTokens {
			short++
		}
		if chunk.Tokens > chunkSizeTokens {
			long++
		}
	}
	if total == 0 {
		return 0, 0
	}
	return float64(short) / float64(total), float64(long) / float64(total)
}

// queryResults 对每条可评估查询在全语料分块池上执行检索评估：候选集为全部分块（跨文档竞争），
// 相关性内置形态以 anchors 判定、BEIR 形态以 qrels 判定；声明了相关性但语料中没有相关分块的查询
// 按 0 分计入，不从分母剔除。检索指标只统计前 topK 条，Precision@K 的分母固定为 topK。
func queryResults(ds Dataset, chunks []Chunk, topK int) []QueryResult {
	index := newLexicalIndex(chunks)
	candidates := make([]int, len(chunks))
	for i := range candidates {
		candidates[i] = i
	}
	results := make([]QueryResult, 0, len(ds.Queries))
	for _, q := range ds.Queries {
		relevant, gains, evaluable := relevanceOf(ds, chunks, q)
		if !evaluable {
			continue
		}
		ranked := index.rank(q.Text, candidates)
		if len(ranked) > topK {
			ranked = ranked[:topK]
		}
		result := QueryResult{ID: q.ID}
		hits := 0
		for pos, i := range ranked {
			if !relevant[i] {
				continue
			}
			hits++
			if result.HitRank == 0 {
				result.HitRank = pos + 1
			}
		}
		if len(relevant) > 0 {
			result.Recall = float64(hits) / float64(len(relevant))
		}
		result.Precision = float64(hits) / float64(topK)
		if result.HitRank > 0 {
			result.MRR = 1 / float64(result.HitRank)
		}
		result.NDCG = ndcgAtK(ranked, gains, topK)
		for _, i := range ranked {
			result.Top = append(result.Top, chunks[i])
		}
		results = append(results, result)
	}
	return results
}

// relevanceOf 返回查询在全语料上的相关分块与分级增益：内置形态按 anchors 命中判定、增益恒为 1；
// BEIR 形态按 qrels 命中文档判定、增益取 qrels 得分。evaluable 为 false 表示查询没有声明任何
// 相关性（内置形态缺 anchors、BEIR 形态缺 qrels 文档），不属于可评估查询。
func relevanceOf(ds Dataset, chunks []Chunk, q Query) (relevant map[int]bool, gains map[int]float64, evaluable bool) {
	relevant = make(map[int]bool)
	gains = make(map[int]float64)
	if len(q.Anchors) > 0 {
		for i, chunk := range chunks {
			if !containsAny(chunk.Content, q.Anchors) {
				continue
			}
			relevant[i] = true
			gains[i] = 1
		}
		return relevant, gains, true
	}
	if !ds.External || len(q.DocIDs) == 0 {
		return nil, nil, false
	}
	relevantDocs := make(map[string]float64, len(q.DocIDs))
	scores := ds.Qrels[q.ID]
	for _, docID := range q.DocIDs {
		gain := float64(scores[docID])
		if gain <= 0 {
			gain = 1
		}
		relevantDocs[docID] = gain
	}
	for i, chunk := range chunks {
		gain, ok := relevantDocs[chunk.DocID]
		if !ok {
			continue
		}
		relevant[i] = true
		gains[i] = gain
	}
	return relevant, gains, true
}

// containsAny 报告正文是否包含任一给定片段。
func containsAny(text string, fragments []string) bool {
	for _, fragment := range fragments {
		if fragment != "" && strings.Contains(text, fragment) {
			return true
		}
	}
	return false
}

// ndcgAtK 计算排名前 k 条的 NDCG：gain 为分块增益（正值视为相关），IDCG 取全部正增益按
// 降序排列的前 k 条；没有任何正增益时返回 0。
func ndcgAtK(ranked []int, gains map[int]float64, k int) float64 {
	dcg := 0.0
	for pos, index := range ranked {
		if pos >= k {
			break
		}
		gain := gains[index]
		if gain <= 0 {
			continue
		}
		dcg += gain / math.Log2(float64(pos)+2)
	}
	ideal := make([]float64, 0, len(gains))
	for _, gain := range gains {
		if gain > 0 {
			ideal = append(ideal, gain)
		}
	}
	if len(ideal) == 0 {
		return 0
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(ideal)))
	if len(ideal) > k {
		ideal = ideal[:k]
	}
	idcg := 0.0
	for pos, gain := range ideal {
		idcg += gain / math.Log2(float64(pos)+2)
	}
	if idcg == 0 {
		return 0
	}
	return dcg / idcg
}

// meanRetrieval 返回逐查询 Recall@K、MRR@K、NDCG@K 与 Precision@K 的算术平均；没有可评估
// 查询时均为 0。
func meanRetrieval(results []QueryResult) (recall, mrr, ndcg, precision float64) {
	if len(results) == 0 {
		return 0, 0, 0, 0
	}
	var recallSum, mrrSum, ndcgSum, precisionSum float64
	for _, result := range results {
		recallSum += result.Recall
		mrrSum += result.MRR
		ndcgSum += result.NDCG
		precisionSum += result.Precision
	}
	n := float64(len(results))
	return recallSum / n, mrrSum / n, ndcgSum / n, precisionSum / n
}

// lexicalIndex 是全部分块的 BM25 统计：文档频率与平均长度按全部分块计算，使同一分块在不同查询
// 下的打分口径一致。
type lexicalIndex struct {
	// stats 按分块顺序的逐块词项统计
	stats []termStats
	// df 词项到包含它的分块数
	df map[string]int
	// avgLength 分块平均词项数
	avgLength float64
}

// termStats 是单个分块的词项统计。
type termStats struct {
	// tf 词项到出现次数
	tf map[string]int
	// length 分块词项总数
	length int
}

// newLexicalIndex 为分块集合构建 BM25 统计。
func newLexicalIndex(chunks []Chunk) *lexicalIndex {
	index := &lexicalIndex{stats: make([]termStats, len(chunks)), df: make(map[string]int, len(chunks)*16)}
	total := 0
	for i, chunk := range chunks {
		terms := tokenize(chunk.Content)
		tf := make(map[string]int, len(terms))
		for _, term := range terms {
			tf[term]++
		}
		index.stats[i] = termStats{tf: tf, length: len(terms)}
		for term := range tf {
			index.df[term]++
		}
		total += len(terms)
	}
	if len(chunks) > 0 {
		index.avgLength = float64(total) / float64(len(chunks))
	}
	if index.avgLength <= 0 {
		index.avgLength = 1
	}
	return index
}

// rank 按 BM25 对候选分块打分并从高到低排序，返回候选下标序列：词项按排序后的固定顺序求和，
// 同分按候选传入顺序稳定排列，保证结果与 map 迭代顺序无关、可复现。
func (x *lexicalIndex) rank(query string, candidates []int) []int {
	terms := uniqueSorted(tokenize(query))
	ranked := make([]int, len(candidates))
	copy(ranked, candidates)
	scores := make(map[int]float64, len(ranked))
	n := float64(len(x.stats))
	for _, i := range ranked {
		stat := x.stats[i]
		score := 0.0
		for _, term := range terms {
			tf := stat.tf[term]
			if tf == 0 {
				continue
			}
			df := float64(x.df[term])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			norm := 1 - bm25B + bm25B*float64(stat.length)/x.avgLength
			score += idf * (float64(tf) * (bm25K1 + 1)) / (float64(tf) + bm25K1*norm)
		}
		scores[i] = score
	}
	sort.SliceStable(ranked, func(a, b int) bool { return scores[ranked[a]] > scores[ranked[b]] })
	return ranked
}

// uniqueSorted 去重并排序词项，使打分求和的加法顺序固定（浮点结果因此可复现）。
func uniqueSorted(terms []string) []string {
	seen := make(map[string]struct{}, len(terms))
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		if _, ok := seen[term]; ok {
			continue
		}
		seen[term] = struct{}{}
		out = append(out, term)
	}
	sort.Strings(out)
	return out
}

// tokenize 把文本切成确定性的检索词项：拉丁字母与数字的连续片段小写化为一个词项，CJK 字符按
// 相邻二元组（bigram）切分（单个 CJK 字符保留自身），其余字符作为边界丢弃。
func tokenize(text string) []string {
	var (
		out  []string
		word []rune
		cjk  []rune
	)
	flushWord := func() {
		if len(word) == 0 {
			return
		}
		out = append(out, strings.ToLower(string(word)))
		word = word[:0]
	}
	flushCJK := func() {
		switch len(cjk) {
		case 0:
		case 1:
			out = append(out, string(cjk))
		default:
			for i := 0; i+1 < len(cjk); i++ {
				out = append(out, string(cjk[i:i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range text {
		switch {
		case isCJKRune(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

// isCJKRune 报告 rune 是否属于 CJK 文字（汉字、假名、谚文、注音），这些字符按二元组切词。
func isCJKRune(r rune) bool {
	if r < utf8.RuneSelf {
		return false
	}
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo)
}

// previewText 返回文本首 previewRunes 个 rune 的单行预览，用于失败明细定位。
func previewText(text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	runes := []rune(flat)
	if len(runes) <= previewRunes {
		return flat
	}
	return string(runes[:previewRunes]) + "..."
}

// rate 是以四位小数序列化的比率：保留足够精度，使基线比较的容差不被序列化舍入放大。
type rate float64

// MarshalJSON 按四位小数输出比率。
func (r rate) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatFloat(roundRate(float64(r)), 'f', 4, 64)), nil
}

// UnmarshalJSON 解析基线文件中的比率。
func (r *rate) UnmarshalJSON(data []byte) error {
	value, err := strconv.ParseFloat(string(data), 64)
	if err != nil {
		return errors.Wrapf(err, "parse baseline rate %s", strconv.Quote(string(data)))
	}
	*r = rate(value)
	return nil
}

// roundRate 把比率四舍五入到四位小数。
func roundRate(value float64) float64 {
	return math.Round(value*10000) / 10000
}

// baseline 是 testdata/golden/baseline.json 的结构：按模式分列汇总指标与逐查询记录，字段顺序
// 固定，便于评审 diff。
type baseline struct {
	// Structural structural 模式的基线
	Structural *modeBaseline `json:"structural"`
	// Recursive recursive 模式的基线
	Recursive *modeBaseline `json:"recursive"`
}

// modeBaseline 是单个模式的基线。
type modeBaseline struct {
	// Metrics 汇总指标
	Metrics metricBaseline `json:"metrics"`
	// Queries 逐查询记录（按查询 ID 升序）
	Queries []queryBaseline `json:"queries"`
}

// metricBaseline 是单个模式的汇总指标基线。
type metricBaseline struct {
	// TopK 基线测量时的截断深度 K，逐模式指标只在同一深度下可比
	TopK int `json:"topK"`
	// RecallAtK Recall@K 基线
	RecallAtK rate `json:"recallAtK"`
	// MRRAtK MRR@K 基线
	MRRAtK rate `json:"mrrAtK"`
	// NDCGAtK NDCG@K 基线
	NDCGAtK rate `json:"ndcgAtK"`
	// PrecisionAtK Precision@K 基线
	PrecisionAtK rate `json:"precisionAtK"`
	// StructureFidelity 结构保真率基线（硬门槛，必须为 1）
	StructureFidelity rate `json:"structureFidelity"`
	// NoiseClearance 噪声清除率基线（硬门槛，必须为 1）
	NoiseClearance rate `json:"noiseClearance"`
	// TooShortRate 过短率基线
	TooShortRate rate `json:"tooShortRate"`
	// TooLongRate 超长率基线
	TooLongRate rate `json:"tooLongRate"`
	// Documents 文档数
	Documents int `json:"documents"`
	// Queries 参与检索评估的查询数
	Queries int `json:"queries"`
	// Chunks 分块总数
	Chunks int `json:"chunks"`
}

// queryBaseline 是单条查询的检索基线。
type queryBaseline struct {
	// ID 查询 ID
	ID string `json:"id"`
	// HitRank 首个相关分块的排名（0 表示未进入前 K）
	HitRank int `json:"hitRank"`
	// RecallAtK 该查询的 Recall@K
	RecallAtK rate `json:"recallAtK"`
	// MRRAtK 该查询的 MRR@K
	MRRAtK rate `json:"mrrAtK"`
	// NDCGAtK 该查询的 NDCG@K
	NDCGAtK rate `json:"ndcgAtK"`
	// PrecisionAtK 该查询的 Precision@K
	PrecisionAtK rate `json:"precisionAtK"`
	// TopChunkIDs 前 K 个分块 ID（按排名顺序）
	TopChunkIDs []string `json:"topChunkIDs"`
}

// baselineOf 返回指定模式的基线记录；该模式尚无基线时返回 nil。
func (b *baseline) baselineOf(mode Mode) *modeBaseline {
	switch mode {
	case ModeStructural:
		return b.Structural
	case ModeRecursive:
		return b.Recursive
	default:
		return nil
	}
}

// setBaseline 写入指定模式的基线记录。
func (b *baseline) setBaseline(mode Mode, record *modeBaseline) {
	switch mode {
	case ModeStructural:
		b.Structural = record
	case ModeRecursive:
		b.Recursive = record
	}
}

// newModeBaseline 由当前模式的回归结果生成基线记录。
func newModeBaseline(report ModeReport) *modeBaseline {
	record := &modeBaseline{
		Metrics: metricBaseline{
			TopK:              report.Metrics.TopK,
			RecallAtK:         rate(report.Metrics.RecallAtK),
			MRRAtK:            rate(report.Metrics.MRRAtK),
			NDCGAtK:           rate(report.Metrics.NDCGAtK),
			PrecisionAtK:      rate(report.Metrics.PrecisionAtK),
			StructureFidelity: rate(report.Metrics.StructureFidelity),
			NoiseClearance:    rate(report.Metrics.NoiseClearance),
			TooShortRate:      rate(report.Metrics.TooShortRate),
			TooLongRate:       rate(report.Metrics.TooLongRate),
			Documents:         report.Metrics.Documents,
			Queries:           report.Metrics.QueryCount,
			Chunks:            report.Metrics.ChunkCount,
		},
		Queries: make([]queryBaseline, 0, len(report.Queries)),
	}
	for _, result := range report.Queries {
		entry := queryBaseline{
			ID:           result.ID,
			HitRank:      result.HitRank,
			RecallAtK:    rate(result.Recall),
			MRRAtK:       rate(result.MRR),
			NDCGAtK:      rate(result.NDCG),
			PrecisionAtK: rate(result.Precision),
		}
		for _, chunk := range result.Top {
			entry.TopChunkIDs = append(entry.TopChunkIDs, chunk.ID)
		}
		record.Queries = append(record.Queries, entry)
	}
	return record
}

// loadBaseline 读取基线文件：文件不存在时返回 exists=false，由调用方建立基线。
func loadBaseline(path string) (*baseline, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &baseline{}, false, nil
		}
		return nil, false, errors.Wrapf(err, "read baseline file %s", path)
	}
	parsed := &baseline{}
	if err := json.Unmarshal(data, parsed); err != nil {
		return nil, false, errors.Wrapf(err, "parse baseline file %s", path)
	}
	return parsed, true, nil
}

// saveBaseline 以两空格缩进与稳定字段顺序写出基线文件，末尾补一个换行。
func saveBaseline(path string, record *baseline) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "encode baseline file %s", path)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return errors.Wrapf(err, "write baseline file %s", path)
	}
	return nil
}

// compareMetrics 比较当前模式指标与基线，返回不达标项的描述；空切片表示全部达标。基线深度与
// 本次评估深度不一致时先报深度不一致：不同 K 下的 @K 指标不可比。
func compareMetrics(current Metrics, base *modeBaseline) []string {
	var diffs []string
	if base.Metrics.TopK != current.TopK {
		diffs = append(diffs, fmt.Sprintf("基线评估深度 K=%d 与本次 K=%d 不一致，请设置 %s=1 刷新基线",
			base.Metrics.TopK, current.TopK, updateBaselineEnv))
	}
	if floor := float64(base.Metrics.RecallAtK) - retrievalTolerance; current.RecallAtK < floor {
		diffs = append(diffs, fmt.Sprintf("Recall@%d %.4f 低于基线 %.4f", current.TopK, current.RecallAtK, float64(base.Metrics.RecallAtK)))
	}
	if floor := float64(base.Metrics.MRRAtK) - retrievalTolerance; current.MRRAtK < floor {
		diffs = append(diffs, fmt.Sprintf("MRR@%d %.4f 低于基线 %.4f", current.TopK, current.MRRAtK, float64(base.Metrics.MRRAtK)))
	}
	if floor := float64(base.Metrics.NDCGAtK) - retrievalTolerance; current.NDCGAtK < floor {
		diffs = append(diffs, fmt.Sprintf("NDCG@%d %.4f 低于基线 %.4f", current.TopK, current.NDCGAtK, float64(base.Metrics.NDCGAtK)))
	}
	if floor := float64(base.Metrics.PrecisionAtK) - retrievalTolerance; current.PrecisionAtK < floor {
		diffs = append(diffs, fmt.Sprintf("Precision@%d %.4f 低于基线 %.4f", current.TopK, current.PrecisionAtK, float64(base.Metrics.PrecisionAtK)))
	}
	if ceiling := float64(base.Metrics.TooShortRate) + lengthTolerance; current.TooShortRate > ceiling {
		diffs = append(diffs, fmt.Sprintf("过短率 %.4f 高于基线 %.4f", current.TooShortRate, float64(base.Metrics.TooShortRate)))
	}
	if ceiling := float64(base.Metrics.TooLongRate) + lengthTolerance; current.TooLongRate > ceiling {
		diffs = append(diffs, fmt.Sprintf("超长率 %.4f 高于基线 %.4f", current.TooLongRate, float64(base.Metrics.TooLongRate)))
	}
	return diffs
}

// formatQueryDiff 输出逐查询差异：命中排名变化、掉出前 K 的查询，以及各查询命中分块的首
// previewRunes 个字符，便于定位指标劣化的具体查询与分块。
func formatQueryDiff(report ModeReport, base *modeBaseline) []string {
	previous := make(map[string]queryBaseline, len(base.Queries))
	for _, entry := range base.Queries {
		previous[entry.ID] = entry
	}
	var lines []string
	for _, result := range report.Queries {
		old, ok := previous[result.ID]
		switch {
		case !ok:
			lines = append(lines, fmt.Sprintf("查询 %s 未出现在基线中（新增查询）", result.ID))
		case old.HitRank > 0 && result.HitRank == 0:
			lines = append(lines, fmt.Sprintf("查询 %s 掉出前 %d（基线命中排名 %d）", result.ID, report.Metrics.TopK, old.HitRank))
		case old.HitRank != result.HitRank:
			lines = append(lines, fmt.Sprintf("查询 %s 命中排名由 %d 变为 %d", result.ID, old.HitRank, result.HitRank))
		}
		if ok && math.Abs(float64(old.NDCGAtK)-result.NDCG) > retrievalTolerance {
			lines = append(lines, fmt.Sprintf("查询 %s 的 NDCG@%d 由 %.4f 变为 %.4f", result.ID, report.Metrics.TopK, float64(old.NDCGAtK), result.NDCG))
		}
		for pos, chunk := range result.Top {
			lines = append(lines, fmt.Sprintf("  查询 %s 第 %d 名分块 %s：%s",
				result.ID, pos+1, chunk.ID, previewText(chunk.Content)))
		}
	}
	return lines
}
