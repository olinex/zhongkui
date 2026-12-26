// 本文件实现检索低置信度绝对阈值的标定：余弦相似度是绝对量级，更换 embedding 模型后整体平移，
// retrieval.minVectorSimilarity 必须在新模型上重新标定。标定有两种口径——生产租户没有标注，
// 从语料采样分块生成「应判为有依据」的正样本、跨租户分块正文（租户库内没有其他租户时用内置
// 无关问句）生成「应判为无依据」的负样本，各跑一次纯向量路取 top1 相似度；有标注数据集则直接
// 按 qrels 扫描阈值。本包只产出推荐值与分布指标，写回行为参数由命令行层显式触发。
package rag

import (
	// 标准库
	"context"
	"sort"
	"strconv"
	"strings"

	// 第三方
	"github.com/cloudwego/eino/components/retriever"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// 标定口径常量。
const (
	// calibrateQueryRunes 正样本查询取正文前缀的 rune 数：标题给主题、正文前缀给细节，
	// 与用户提问的信息量接近，又不至于把整块正文原样回灌。
	calibrateQueryRunes = 200
	// calibrateScanMin 有标注标定扫描阈值区间的起点（含）
	calibrateScanMin = 10
	// calibrateScanMax 有标注标定扫描阈值区间的终点（含，按百分点计）
	calibrateScanMax = 90
)

// calibrateFallbackNegatives 是租户库内没有其他租户语料时使用的内置无关问句：与任何技术语料
// 都不相关，用来观测「完全无关查询」的相似度尾部。命中率过高说明该语料本身覆盖面极宽，此时
// 应改用有标注标定或人工抽检。
var calibrateFallbackNegatives = []string{
	"明天北京的天气怎么样",
	"红烧肉怎么做才软糯",
	"周末带孩子去哪里玩比较合适",
	"这周末的足球比分是多少",
	"如何挑选一台合适的洗衣机",
	"附近有什么好吃的火锅店",
	"春节机票什么时候买最便宜",
	"我家猫咪最近不爱吃饭怎么办",
}

// ScoreDistribution 是一组向量相似度的分位摘要（最近秩）。
type ScoreDistribution struct {
	// Count 样本数
	Count int `json:"count"`
	// P10 10 分位
	P10 float64 `json:"p10"`
	// P50 中位数
	P50 float64 `json:"p50"`
	// P95 95 分位
	P95 float64 `json:"p95"`
}

// CalibrationSample 是一条标定样本的观测：查询来自哪里、纯向量路 top1 相似度，以及（正样本）
// top1 是否就是来源分块。
type CalibrationSample struct {
	// Label 样本类别：positive（应判为有依据）/ negative（应判为无依据）
	Label string `json:"label"`
	// Source 样本来源（正样本为「文档标题#分块序号」，负样本为查询文本前缀）
	Source string `json:"source"`
	// Score 纯向量路 top1 余弦相似度（该路无命中时为 0）
	Score float64 `json:"score"`
	// SelfHit 正样本的 top1 是否恰为来源分块
	SelfHit bool `json:"selfHit"`
}

// SampledCalibration 是采样标定结果：两组 top1 相似度的分位、可分性与推荐阈值。
type SampledCalibration struct {
	// Tenant 标定的租户
	Tenant string `json:"tenant"`
	// Current 标定前的生效阈值（只作对照）
	Current float64 `json:"current"`
	// Positive 正样本分布
	Positive ScoreDistribution `json:"positive"`
	// Negative 负样本分布
	Negative ScoreDistribution `json:"negative"`
	// NegativeFromBuiltin 负样本是否只能取内置无关问句（租户库内没有其他租户的语料）
	NegativeFromBuiltin bool `json:"negativeFromBuiltin"`
	// SelfHitRate 正样本 top1 即来源分块的占比
	SelfHitRate float64 `json:"selfHitRate"`
	// Separable 正样本 P10 是否高于负样本 P95（两组分布不重叠）
	Separable bool `json:"separable"`
	// Recommended 推荐阈值（不可分时为 0）
	Recommended float64 `json:"recommended"`
	// MarkRate 推荐阈值下负样本被标记低置信度的比例
	MarkRate float64 `json:"markRate"`
	// FalseMarkRate 推荐阈值下正样本被误标低置信度的比例
	FalseMarkRate float64 `json:"falseMarkRate"`
	// Samples 逐条样本明细
	Samples []CalibrationSample `json:"samples,omitempty"`
}

// ThresholdPoint 是有标注标定在单个阈值上的观测。
type ThresholdPoint struct {
	// Threshold 候选阈值
	Threshold float64 `json:"threshold"`
	// MarkRate 全部查询中被标记低置信度的比例
	MarkRate float64 `json:"markRate"`
	// Precision 被标记的查询中真正零相关的比例（没有标记任何查询时为 0）
	Precision float64 `json:"precision"`
	// ZeroRecall 零相关查询被标记的比例
	ZeroRecall float64 `json:"zeroRecall"`
	// FalseMarkRate 有相关命中的查询被误标的比例
	FalseMarkRate float64 `json:"falseMarkRate"`
}

// LabeledCalibration 是有标注（qrels）标定的结果。
type LabeledCalibration struct {
	// Queries 参与标定的查询数
	Queries int `json:"queries"`
	// ZeroQueries 前 K 条无任何相关文档的查询数
	ZeroQueries int `json:"zeroQueries"`
	// Recommended 满足约束的最小阈值（未满足时为 0）
	Recommended float64 `json:"recommended"`
	// Satisfied 是否存在满足约束的阈值
	Satisfied bool `json:"satisfied"`
	// Chosen 选中的阈值观测点（未满足时为空）
	Chosen *ThresholdPoint `json:"chosen,omitempty"`
	// Points 扫描全程的观测点
	Points []ThresholdPoint `json:"points,omitempty"`
}

// calibrateChunk 是一个待作为正样本查询的分块。
type calibrateChunk struct {
	// key 分块标识（「文档 ID#分块序号」），用于判定 top1 是否即来源分块
	key string
	// source 报告展示用的来源（「文档标题#分块序号」）
	source string
	// query 查询文本（标题 + 正文前缀）
	query string
}

// RunSampledCalibration 执行采样标定：正样本取租户内按固定哈希序抽出的分块的「标题 + 正文
// 前缀」作查询，负样本取其他租户的分块正文（租户库内没有其他租户时回退内置无关问句）作查询，
// 各跑一次纯向量路，取该路 top1 余弦相似度。current 为标定前的生效阈值，仅用于报告对照；
// progress 每完成一条样本回调一次，可为 nil。样本按分块与文档主键的哈希序抽取，同一份索引上
// 复跑得到同一批样本。
func RunSampledCalibration(ctx context.Context, deps corpus.IndexDeps, tenant string, samples int,
	current float64, progress corpus.CountProgress) (SampledCalibration, error) {
	if deps.Core == nil || deps.Retriever == nil {
		return SampledCalibration{}, errors.New("rag: calibration requires core database and retriever")
	}
	if strings.TrimSpace(tenant) == "" {
		return SampledCalibration{}, errors.New("rag: calibration requires a tenant")
	}
	if samples <= 0 {
		return SampledCalibration{}, errors.Newf("rag: calibration samples must be positive, got %d", samples)
	}
	chunks, err := sampleCalibrateChunks(ctx, deps.Core, tenant, samples)
	if err != nil {
		return SampledCalibration{}, err
	}
	if len(chunks) == 0 {
		return SampledCalibration{}, errors.Newf("rag: tenant %q has no indexed chunks to calibrate", tenant)
	}
	texts, err := sampleForeignTexts(ctx, deps.Core, tenant, samples)
	if err != nil {
		return SampledCalibration{}, err
	}
	report := SampledCalibration{Tenant: tenant, Current: current}
	if len(texts) == 0 {
		report.NegativeFromBuiltin = true
		texts = calibrateFallbackNegatives
	}
	searcher := &knowledge.Searcher{
		Retriever:  deps.Retriever,
		TenantName: tenant,
	}
	var trace knowledge.RetrieveTrace
	searcher.Options = []retriever.Option{
		knowledge.WithSearchPaths(config.RetrievalPathVector),
		// 标定只观测向量路原始分与 top1 归属，精排不改变该分数却会为每条样本增加一次模型
		// 调用，故按次关闭
		knowledge.WithFineRerank(false),
		knowledge.WithRetrieveTrace(&trace),
	}
	total := len(chunks) + len(texts)
	positives := make([]float64, 0, len(chunks))
	negatives := make([]float64, 0, len(texts))
	selfHits := 0
	done := 0
	for _, chunk := range chunks {
		score, top1, err := calibrateQueryScore(ctx, searcher, &trace, chunk.query)
		if err != nil {
			return SampledCalibration{}, err
		}
		selfHit := top1 != "" && top1 == chunk.key
		if selfHit {
			selfHits++
		}
		positives = append(positives, score)
		report.Samples = append(report.Samples, CalibrationSample{
			Label:   "positive",
			Source:  chunk.source,
			Score:   roundTo(score, 4),
			SelfHit: selfHit,
		})
		done++
		if progress != nil {
			progress(done, total)
		}
	}
	for _, text := range texts {
		score, _, err := calibrateQueryScore(ctx, searcher, &trace, text)
		if err != nil {
			return SampledCalibration{}, err
		}
		negatives = append(negatives, score)
		report.Samples = append(report.Samples, CalibrationSample{
			Label:  "negative",
			Source: previewOf(text, 40),
			Score:  roundTo(score, 4),
		})
		done++
		if progress != nil {
			progress(done, total)
		}
	}
	report.Positive = distributionOf(positives)
	report.Negative = distributionOf(negatives)
	report.SelfHitRate = corpus.RoundRate(float64(selfHits) / float64(len(positives)))
	recommended, separable := recommendThreshold(report.Positive, report.Negative)
	report.Separable = separable
	report.Recommended = recommended
	if separable {
		report.MarkRate = rateBelow(negatives, recommended)
		report.FalseMarkRate = rateBelow(positives, recommended)
	}
	return report, nil
}

// calibrateQueryScore 用一条查询跑一次纯向量路检索，返回该路 top1 相似度与 top1 分块标识
// （「文档 ID#分块序号」，无命中时为空）。trace 在每次调用前重置，避免上一条样本的观测残留。
func calibrateQueryScore(ctx context.Context, searcher *knowledge.Searcher, trace *knowledge.RetrieveTrace,
	query string) (float64, string, error) {
	*trace = knowledge.RetrieveTrace{}
	outcome, err := searcher.Search(ctx, query, "")
	if err != nil {
		return 0, "", errors.Wrapf(err, "rag: calibrate query")
	}
	top1 := ""
	if len(outcome.Hits) > 0 {
		top1 = outcome.Hits[0].DocumentID + "#" + strconv.Itoa(outcome.Hits[0].ChunkIndex)
	}
	return trace.VectorTopScore, top1, nil
}

// sampleCalibrateChunks 按「文档 ID + 分块序号」的哈希序抽取租户内的分块，返回正样本查询。
// 只取有正文的分块；正文由 crypto 序列化器解密后读取。
func sampleCalibrateChunks(ctx context.Context, db *database.DB, tenant string, limit int) ([]calibrateChunk, error) {
	var rows []struct {
		ai.KnowledgeChunk
		Title string
	}
	err := db.WithContext(ctx).
		Table("knowledge_chunks AS c").
		Select("c.document_id, c.chunk_index, c.content, d.title").
		Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
		Where("c.tenant_name = ?", tenant).
		Order("md5(c.document_id::text || '-' || c.chunk_index::text)").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "rag: sample chunks for tenant %s", tenant)
	}
	out := make([]calibrateChunk, 0, len(rows))
	for _, row := range rows {
		title := strings.TrimSpace(row.Title)
		body := strings.TrimSpace(string(row.Content.Value()))
		query := strings.TrimSpace(title + "\n" + previewOf(body, calibrateQueryRunes))
		if query == "" {
			continue
		}
		index := strconv.Itoa(row.ChunkIndex)
		out = append(out, calibrateChunk{
			key:    strconv.FormatUint(uint64(row.DocumentID), 10) + "#" + index,
			source: title + "#" + index,
			query:  query,
		})
	}
	return out, nil
}

// sampleForeignTexts 按同一哈希序抽取其他租户的分块正文，返回负样本查询：跨租户语料与目标
// 租户的主题无关，用于观测「无关查询」在该租户索引上的 top1 相似度尾部。系统租户被排除——
// 它的生成知识对所有租户可见（`base.TenantScope`），拿它当无关查询会把可命中的正文算进负样本。
// 空正文被跳过。
func sampleForeignTexts(ctx context.Context, db *database.DB, tenant string, limit int) ([]string, error) {
	var rows []ai.KnowledgeChunk
	err := db.WithContext(ctx).
		Table("knowledge_chunks AS c").
		Select("c.document_id, c.chunk_index, c.content").
		Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
		Where("c.tenant_name <> ? AND c.tenant_name <> ?", tenant, base.SystemTenant).
		Order("md5(c.document_id::text || '-' || c.chunk_index::text)").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "rag: sample foreign chunks for tenant %s", tenant)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if text := strings.TrimSpace(string(row.Content.Value())); text != "" {
			out = append(out, previewOf(text, calibrateQueryRunes))
		}
	}
	return out, nil
}

// distributionOf 计算一组相似度的分位摘要（最近秩，四舍五入到四位小数）。
func distributionOf(scores []float64) ScoreDistribution {
	if len(scores) == 0 {
		return ScoreDistribution{}
	}
	sorted := append([]float64(nil), scores...)
	sort.Float64s(sorted)
	return ScoreDistribution{
		Count: len(sorted),
		P10:   roundTo(percentileOf(sorted, 0.10), 4),
		P50:   roundTo(percentileOf(sorted, 0.5), 4),
		P95:   roundTo(percentileOf(sorted, 0.95), 4),
	}
}

// recommendThreshold 取正样本 P10 与负样本 P95 的中点作为推荐阈值：该点上至多一成有依据的
// 查询被误标、至少九成五的无关查询被标记。正样本 P10 不高于负样本 P95 时两组分布重叠，
// 判定不可分并返回 0，调用方据此不给值。
func recommendThreshold(positive, negative ScoreDistribution) (float64, bool) {
	if positive.Count == 0 || negative.Count == 0 {
		return 0, false
	}
	if positive.P10 <= negative.P95 {
		return 0, false
	}
	return roundTo((positive.P10+negative.P95)/2, 2), true
}

// rateBelow 返回一组相似度低于阈值的比例（四位小数）。
func rateBelow(scores []float64, threshold float64) float64 {
	if len(scores) == 0 {
		return 0
	}
	below := 0
	for _, score := range scores {
		if score < threshold {
			below++
		}
	}
	return corpus.RoundRate(float64(below) / float64(len(scores)))
}

// ScanThresholds 在带标注的逐查询明细上扫描候选阈值：对每个阈值统计标记率、标记精确率、
// 零相关召回与误标率，取「零相关召回不低于 minZeroRecall 且误标率不高于 maxFalseMark」的
// 最小阈值——阈值越小越保守，同样的召回下误标更少。窗口内无人满足时 Satisfied 为 false。
func ScanThresholds(records []QueryRecord, minZeroRecall, maxFalseMark float64) LabeledCalibration {
	out := LabeledCalibration{Queries: len(records)}
	if len(records) == 0 {
		return out
	}
	for _, record := range records {
		if record.ZeroRelevance {
			out.ZeroQueries++
		}
	}
	for step := calibrateScanMin; step <= calibrateScanMax; step++ {
		point := thresholdPointOf(records, float64(step)/100, out.ZeroQueries)
		out.Points = append(out.Points, point)
		if out.Satisfied || out.ZeroQueries == 0 {
			continue
		}
		if point.ZeroRecall >= minZeroRecall && point.FalseMarkRate <= maxFalseMark {
			chosen := point
			out.Satisfied = true
			out.Recommended = point.Threshold
			out.Chosen = &chosen
		}
	}
	return out
}

// thresholdPointOf 统计单个阈值上的标记情况：向量路最高分低于阈值即被标记为低置信度。
// zeroTotal 是零相关查询总数，用于换算零相关召回。
func thresholdPointOf(records []QueryRecord, threshold float64, zeroTotal int) ThresholdPoint {
	point := ThresholdPoint{Threshold: threshold}
	var flagged, flaggedZero, falseMarked int
	for _, record := range records {
		if record.VectorTopScore >= threshold {
			continue
		}
		flagged++
		if record.ZeroRelevance {
			flaggedZero++
		} else {
			falseMarked++
		}
	}
	point.MarkRate = corpus.RoundRate(float64(flagged) / float64(len(records)))
	if flagged > 0 {
		point.Precision = corpus.RoundRate(float64(flaggedZero) / float64(flagged))
	}
	if zeroTotal > 0 {
		point.ZeroRecall = corpus.RoundRate(float64(flaggedZero) / float64(zeroTotal))
	}
	if relevant := len(records) - zeroTotal; relevant > 0 {
		point.FalseMarkRate = corpus.RoundRate(float64(falseMarked) / float64(relevant))
	}
	return point
}

// previewOf 截取文本前 n 个 rune，用于样本来源展示。
func previewOf(text string, n int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= n {
		return string(runes)
	}
	return string(runes[:n])
}
