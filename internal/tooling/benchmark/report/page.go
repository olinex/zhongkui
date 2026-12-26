// 本文件把聚合后的报告转成可直接渲染的页面视图：所有文案在这里按语言键本地化，模板只负责
// 排版。这样同一份报告 JSON 可以在不同语言下重渲染，模板里也不会出现硬编码文案。
package report

import (
	// 标准库
	"fmt"
	"html/template"
	"sort"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	capturebench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/chunking"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// FactView 是一条已本地化的事实。
type FactView struct {
	// Label 事实名
	Label string
	// Value 已格式化的取值
	Value string
}

// SourceView 是一条输入报告文件。
type SourceView struct {
	// Path 文件路径
	Path string
	// Kind 报告种类文案
	Kind string
}

// GateBadge 是一个门禁状态徽章。
type GateBadge struct {
	// Label 状态文案
	Label string
	// Class 徽章样式类（badge-<status>）
	Class string
}

// StageView 是环节视图的一行（已本地化）。
type StageView struct {
	// Title 环节名
	Title string
	// CoverageLabel 覆盖情况文案
	CoverageLabel string
	// CoverageClass 覆盖情况样式类
	CoverageClass string
	// Sources 来源文件名（逗号分隔）
	Sources string
	// Facts 关键指标
	Facts []FactView
	// Gate 门禁徽章
	Gate GateBadge
	// Hint 未覆盖时的补齐提示
	Hint string
}

// Table 是一张普通表格。
type Table struct {
	// Title 表格标题
	Title string
	// Headers 列名
	Headers []string
	// Rows 数据行
	Rows [][]string
}

// Chart 是一张内联 SVG 图表。
type Chart struct {
	// Title 图表标题
	Title string
	// SVG 图表内容
	SVG template.HTML
}

// Card 是报告中的一张卡片：一个数据集 / 维度 / 运行的全部信息。
type Card struct {
	// Title 卡片标题
	Title string
	// Subtitle 口径摘要
	Subtitle string
	// Badge 卡片级门禁徽章
	Badge GateBadge
	// Facts 口径事实
	Facts []FactView
	// Tables 表格
	Tables []Table
	// Charts 图表
	Charts []Chart
	// Notes 补充说明
	Notes []string
	// Details 默认折叠的明细表
	Details []Table
}

// AnomalyView 是一条已本地化的异常查询。
type AnomalyView struct {
	// Source 报告标识
	Source string
	// QueryID 查询 ID
	QueryID string
	// Reasons 异常原因
	Reasons string
	// Items 注入条目数
	Items string
	// ContentTokens 注入正文 token
	ContentTokens string
	// RetrieveMs 检索耗时
	RetrieveMs string
	// HitRank 首个相关文档排名
	HitRank string
	// RelevantDocs 相关文档数
	RelevantDocs string
	// Recall 召回率
	Recall string
}

// Page 是渲染前的完整页面视图。
type Page struct {
	// Title 报告标题
	Title string
	// Meta 生成时间
	Meta string
	// SourcesTitle 输入清单标题
	SourcesTitle string
	// Sources 输入清单
	Sources []SourceView
	// SummaryTitle 概览标题
	SummaryTitle string
	// Summary 概览事实
	Summary []FactView
	// StagesTitle 环节视图标题
	StagesTitle string
	// StageHeaders 环节视图列名
	StageHeaders []string
	// Stages 环节视图
	Stages []StageView
	// CardsTitle 各基准卡片标题
	CardsTitle string
	// Cards 基准卡片
	Cards []Card
	// AnomaliesTitle 异常查询标题
	AnomaliesTitle string
	// AnomalyHeaders 异常查询列名
	AnomalyHeaders []string
	// Anomalies 异常查询
	Anomalies []AnomalyView
	// AnomalyEmpty 无异常时的提示
	AnomalyEmpty string
	// Style 内联样式
	Style template.CSS
}

// BuildPage 把聚合报告转成页面视图：文案全部按 translate 的当前语言渲染，数值沿用报告原始精度。
func BuildPage(doc Document) Page {
	page := Page{
		Title:          t("report.title"),
		Meta:           t("report.generated-at", map[string]any{"Time": doc.GeneratedAt.Format("2006-01-02 15:04:05")}),
		SourcesTitle:   t("report.sources"),
		SummaryTitle:   t("report.overview"),
		StagesTitle:    t("report.stages"),
		StageHeaders:   []string{t("report.col.stage"), t("report.col.coverage"), t("report.col.sources"), t("report.col.facts"), t("report.col.gate")},
		CardsTitle:     t("report.cards"),
		AnomaliesTitle: t("report.anomalies"),
		AnomalyHeaders: []string{
			t("report.col.source"), t("report.col.query"), t("report.col.reasons"),
			t("report.col.items"), t("report.col.content-tokens"), t("report.col.retrieve-ms"),
			t("report.col.hit-rank"), t("report.col.relevant"), t("report.col.recall"),
		},
		AnomalyEmpty: t("report.anomaly.none"),
		Style:        template.CSS(styleSheet),
	}
	for _, source := range doc.Sources {
		page.Sources = append(page.Sources, SourceView{Path: source.Path, Kind: t("report.kind." + string(source.Kind))})
	}
	for _, stage := range doc.Stages {
		page.Stages = append(page.Stages, stageView(stage))
	}
	page.Summary = summaryFacts(doc)
	page.Cards = buildCards(doc)
	for _, anomaly := range doc.Anomalies {
		page.Anomalies = append(page.Anomalies, anomalyView(anomaly))
	}
	return page
}

// t 是本地化短接：键统一以 report. 或既有 cli. 前缀传入。
func t(key string, data ...map[string]any) string {
	if len(data) > 0 {
		return translate.T(key, data[0])
	}
	return translate.T(key, nil)
}

// stageView 本地化单个环节。
func stageView(stage Stage) StageView {
	view := StageView{
		Title:         t("report.stage." + stage.Key),
		Sources:       strings.Join(stage.Sources, ", "),
		Gate:          gateBadge(stage.Gate),
		CoverageClass: "coverage-missing",
		CoverageLabel: t("report.not-covered"),
	}
	for _, fact := range stage.Facts {
		view.Facts = append(view.Facts, factView(fact))
	}
	if stage.Covered {
		view.CoverageClass = "coverage-covered"
		view.CoverageLabel = t("report.covered")
	} else if stage.HintKey != "" {
		view.Hint = t("report.hint." + stage.HintKey)
	}
	return view
}

// factView 本地化一条事实：检索路事实用「路名」文案，其余用通用事实键。
func factView(fact Fact) FactView {
	label := fact.Key
	switch {
	case strings.HasPrefix(fact.Key, "path-"):
		label = t("report.fact.path", map[string]any{"Path": pathLabel(strings.TrimPrefix(fact.Key, "path-"))})
	default:
		label = t("report.fact." + fact.Key)
	}
	return FactView{Label: label, Value: fact.Value}
}

// pathLabel 返回检索路的本地化名称，未知取值原样返回。
func pathLabel(value string) string {
	key := "cli.benchmark.arm.path." + value
	label := t(key)
	if label == key {
		return value
	}
	return label
}

// gateBadge 把门禁状态转成徽章：状态为空时按未知处理，绝不显示为通过。
func gateBadge(status corpus.GateStatus) GateBadge {
	if status == "" {
		status = corpus.GateUnknown
	}
	return GateBadge{Label: t("report.gate." + string(status)), Class: "badge-" + string(status)}
}

// summaryFacts 生成报告概览：纳入的数据集、各类报告份数、门禁结论计数与异常查询数。
func summaryFacts(doc Document) []FactView {
	facts := make([]FactView, 0, 4)
	if datasets := datasetList(doc); len(datasets) > 0 {
		facts = append(facts, FactView{Label: t("report.summary.datasets"), Value: strings.Join(datasets, ", ")})
	}
	counts := []string{
		fmt.Sprintf("%s %d", t("report.kind."+string(KindRAGE2E)), len(doc.RAG)),
		fmt.Sprintf("%s %d", t("report.kind."+string(KindRAGArms)), len(doc.Arms)),
		fmt.Sprintf("%s %d", t("report.kind."+string(KindChunking)), len(doc.Chunking)),
		fmt.Sprintf("%s %d", t("report.kind."+string(KindCapture)), len(doc.Capture)),
	}
	facts = append(facts, FactView{Label: t("report.summary.reports"), Value: strings.Join(counts, " · ")})
	if len(doc.GateSummary.Counts) == 0 {
		facts = append(facts, FactView{Label: t("report.summary.gates"), Value: t("report.gate-none")})
	} else {
		parts := make([]string, 0, len(doc.GateSummary.Counts))
		for _, item := range doc.GateSummary.Counts {
			parts = append(parts, fmt.Sprintf("%s %d", t("report.gate."+string(item.Status)), item.Count))
		}
		facts = append(facts, FactView{Label: t("report.summary.gates"), Value: strings.Join(parts, " · ")})
	}
	facts = append(facts, FactView{Label: t("report.summary.anomalies"), Value: formatInt(len(doc.Anomalies))})
	return facts
}

// datasetList 返回纳入报告的数据集标识（去重、升序）。
func datasetList(doc Document) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	add := func(name, scale string) {
		if name == "" {
			return
		}
		label := name
		if scale != "" {
			label = name + "/" + scale
		}
		if seen[label] {
			return
		}
		seen[label] = true
		out = append(out, label)
	}
	for _, item := range doc.RAG {
		add(item.Dataset.Name, item.Dataset.Scale)
	}
	for _, item := range doc.Arms {
		add(item.Dataset.Name, item.Dataset.Scale)
	}
	for _, item := range doc.Chunking {
		add(item.Dataset.Name, item.Dataset.Scale)
	}
	sort.Strings(out)
	return out
}

// buildCards 生成全部基准卡片：按「数据集 → 规模」排序，使同一数据集的多个运行相邻，便于横向
// 阅读；抓包卡片没有规模，排在最后。
func buildCards(doc Document) []Card {
	type entry struct {
		card    Card
		dataset string
		scale   string
	}
	entries := make([]entry, 0, len(doc.RAG)+len(doc.Arms)+len(doc.Chunking)+len(doc.Capture))
	for index, item := range doc.RAG {
		entries = append(entries, entry{ragCard(item, doc.pathOf(doc.ragPaths, index)), item.Dataset.Name, item.Dataset.Scale})
	}
	for index, item := range doc.Arms {
		entries = append(entries, entry{armsCard(item, doc.pathOf(doc.armPaths, index)), item.Dataset.Name, item.Dataset.Scale})
	}
	for index, item := range doc.Chunking {
		entries = append(entries, entry{chunkingCard(item, doc.pathOf(doc.chunkingPaths, index)), item.Dataset.Name, item.Dataset.Scale})
	}
	for index, item := range doc.Capture {
		entries = append(entries, entry{captureCard(item, doc.pathOf(doc.capturePaths, index)), "", ""})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].dataset != entries[j].dataset {
			return entries[i].dataset < entries[j].dataset
		}
		return entries[i].scale < entries[j].scale
	})
	cards := make([]Card, 0, len(entries))
	for _, item := range entries {
		cards = append(cards, item.card)
	}
	return cards
}

// ragCard 生成端到端卡片：口径、质量、成本、性能、稳定性、门禁与逐查询明细。
func ragCard(item rag.Report, source string) Card {
	card := Card{
		Title: fmt.Sprintf("%s · %s", item.Dataset.Name, item.Dataset.Scale),
		Subtitle: t("report.card.e2e-subtitle", map[string]any{
			"Tenant": item.Tenant, "TopK": item.TopK, "Source": source,
		}),
		Facts: []FactView{
			{Label: t("report.fact.chunk-mode"), Value: item.Profile.Chunking.Mode},
			{Label: t("report.fact.embedding"), Value: item.Profile.Embedding.Model},
			{Label: t("report.fact.paths"), Value: pathLabel(item.Profile.Retrieval.Paths)},
			{Label: t("report.fact.fusion"), Value: item.Profile.Retrieval.Fusion},
			{Label: t("report.fact.adaptive"), Value: boolLabel(item.Profile.Retrieval.AdaptiveTopK)},
			{Label: t("report.fact.documents"), Value: formatInt(item.Index.Documents)},
			{Label: t("report.fact.chunks"), Value: formatInt(item.Index.Chunks)},
		},
		Tables: []Table{
			qualityTable(item.Metrics),
			costTable(item.Metrics),
			performanceTable(item.Metrics),
			healthTable(item.Metrics, item.Answer),
		},
		Charts: []Chart{
			{Title: t("report.chart.quality"), SVG: barChartSVG([]Bar{
				{Label: t("cli.benchmark.metric.recall"), Value: item.Quality.Recall},
				{Label: t("cli.benchmark.metric.precision"), Value: item.Quality.Precision},
				{Label: t("cli.benchmark.metric.mrr"), Value: item.Quality.MRR},
				{Label: t("cli.benchmark.metric.ndcg"), Value: item.Quality.NDCG},
				{Label: t("cli.benchmark.metric.map"), Value: item.Quality.MAP},
				{Label: t("cli.benchmark.metric.hit-rate"), Value: item.Quality.HitRate, Color: chartPositive},
			}, formatRate)},
			{Title: t("report.chart.cost"), SVG: stackedBarSVG([]StackSegment{
				{Label: t("cli.benchmark.metric.embed-tokens"), Value: item.Cost.EmbedTokensPerQuery, Color: chartMuted},
				{Label: t("cli.benchmark.metric.content-tokens"), Value: item.Cost.ContentTokensPerQuery, Color: chartPrimary},
				{Label: t("cli.benchmark.metric.rerank-prompt-tokens"), Value: item.Cost.RerankPromptTokensPerQuery, Color: chartWarning},
				{Label: t("cli.benchmark.metric.rewrite-prompt-tokens"), Value: item.Cost.RewritePromptTokensPerQuery, Color: chartNeutral},
			}, formatFloat)},
			{Title: t("report.chart.latency"), SVG: barChartSVG([]Bar{
				{Label: t("cli.benchmark.metric.retrieve-mean"), Value: item.Performance.RetrieveMs.MeanMs},
				{Label: t("cli.benchmark.metric.retrieve-p95"), Value: item.Performance.RetrieveMs.P95Ms, Color: chartWarning},
				{Label: t("cli.benchmark.metric.path-stage-p95"), Value: item.Performance.PathStageMs.P95Ms, Color: chartWarning},
				{Label: t("cli.benchmark.metric.embed-mean"), Value: item.Performance.EmbedMs.MeanMs, Color: chartMuted},
				{Label: t("cli.benchmark.metric.vector-p95"), Value: item.Performance.VectorMs.P95Ms, Color: chartMuted},
				{Label: t("cli.benchmark.metric.keyword-p95"), Value: item.Performance.KeywordMs.P95Ms, Color: chartMuted},
				{Label: t("cli.benchmark.metric.rerank-p95"), Value: item.Performance.RerankMs.P95Ms, Color: chartNeutral},
			}, formatMs)},
		},
	}
	if histogram := injectionHistogram(item.Queries); histogram != "" {
		card.Charts = append(card.Charts, Chart{Title: t("report.chart.injection"), SVG: histogram})
	}
	if table, notes, ok := gateTable(item.Gate); ok {
		card.Tables = append(card.Tables, table)
		card.Notes = append(card.Notes, notes...)
	}
	if item.Gate != nil {
		card.Badge = gateBadge(item.Gate.Status)
	} else {
		card.Badge = gateBadge(corpus.GateUnknown)
	}
	card.Details = append(card.Details, queryTable(item.Queries))
	card.Details = append(card.Details, profileTable(item.Profile))
	return card
}

// armsCard 生成基准臂卡片：跨臂对比、逐臂门禁、归因与逐臂明细。
func armsCard(item rag.ArmReport, source string) Card {
	arms := make([]string, 0, len(item.Arms))
	for _, arm := range item.Arms {
		arms = append(arms, armLabel(item.Dimension, arm.Arm))
	}
	card := Card{
		Title: t("report.card.arms-title", map[string]any{
			"Dimension": t("cli.benchmark.dimension." + string(item.Dimension)),
			"Dataset":   item.Dataset.Name,
			"Scale":     item.Dataset.Scale,
		}),
		Subtitle: t("report.card.arms-subtitle", map[string]any{
			"Tenant": item.Tenant, "TopK": item.TopK, "Arms": strings.Join(arms, ", "), "Source": source,
		}),
		Facts: []FactView{
			{Label: t("report.fact.dimension"), Value: t("cli.benchmark.dimension." + string(item.Dimension))},
			{Label: t("report.fact.arms"), Value: strings.Join(arms, ", ")},
			{Label: t("report.fact.documents"), Value: formatInt(item.Index.Documents)},
			{Label: t("report.fact.chunks"), Value: formatInt(item.Index.Chunks)},
		},
		Tables: []Table{armsComparisonTable(item)},
	}
	// 逐臂门禁：把每个臂的门禁结论折成一张表，退化项带上臂名
	gateRows := make([][]string, 0)
	notes := make([]string, 0)
	badges := make([]string, 0)
	for _, arm := range item.Arms {
		label := armLabel(item.Dimension, arm.Arm)
		if arm.Gate == nil {
			gateRows = append(gateRows, []string{label, t("report.gate." + string(corpus.GateUnknown)), "", "", "", ""})
			badges = append(badges, t("report.gate."+string(corpus.GateUnknown)))
			continue
		}
		badges = append(badges, t("report.gate."+string(arm.Gate.Status)))
		gateRows = append(gateRows, []string{
			label,
			t("report.gate." + string(arm.Gate.Status)),
			arm.Gate.BaselinePath,
			directionSummary(arm.Gate),
			formatInt(len(arm.Gate.Diffs)),
			formatInt(len(arm.Gate.NotRun)),
		})
		if len(arm.Gate.NotRun) > 0 {
			notes = append(notes, t("report.note.not-run", map[string]any{"Items": strings.Join(arm.Gate.NotRun, ", ")}))
		}
	}
	card.Tables = append(card.Tables, Table{
		Title:   t("report.table.arm-gates"),
		Headers: []string{t("report.col.arm"), t("report.col.status"), t("report.col.baseline"), t("report.col.diffs"), t("report.col.diff-count"), t("report.col.not-run")},
		Rows:    gateRows,
	})
	card.Notes = append(card.Notes, notes...)
	card.Subtitle = card.Subtitle + " · " + strings.Join(badges, " / ")
	if item.Attribution != nil {
		card.Tables = append(card.Tables, attributionTable(item.Attribution))
	}
	// 跨臂质量对比图：同一指标在各臂上的条形
	for _, key := range []string{"recall", "ndcg"} {
		bars := make([]Bar, 0, len(item.Arms))
		for _, arm := range item.Arms {
			bars = append(bars, Bar{Label: armLabel(item.Dimension, arm.Arm), Value: metricOf(arm.Metrics, key)})
		}
		card.Charts = append(card.Charts, Chart{Title: t("report.chart.arm-" + key), SVG: barChartSVG(bars, formatRate)})
	}
	// 逐臂明细：整表指标与逐查询明细
	for _, arm := range item.Arms {
		label := armLabel(item.Dimension, arm.Arm)
		card.Details = append(card.Details, Table{
			Title:   t("report.table.arm-detail", map[string]any{"Arm": label}),
			Headers: []string{t("cli.benchmark.metric.title"), t("cli.benchmark.metric.value")},
			Rows:    metricRows(arm.Metrics, item.Answer),
		})
		card.Details = append(card.Details, queryTable(arm.Queries))
		card.Details = append(card.Details, profileTable(arm.Profile))
	}
	return card
}

// chunkingCard 生成切片基准卡片：离线各模式与在线各路各成一张表。
func chunkingCard(item chunking.Report, source string) Card {
	card := Card{
		Title:    fmt.Sprintf("%s · %s", item.Dataset.Name, item.Dataset.Scale),
		Subtitle: t("report.card.chunking-subtitle", map[string]any{"Source": source}),
		Badge:    gateBadge(statusOf(item.Gate)),
	}
	if item.Offline != nil {
		rows := make([][]string, 0, len(item.Offline.Modes))
		bars := make([]Bar, 0, len(item.Offline.Modes))
		for _, mode := range item.Offline.Modes {
			rows = append(rows, []string{
				mode.Mode, formatInt(mode.Documents), formatInt(mode.Chunks), formatInt(mode.Queries),
				formatInt(mode.TopK), formatRate(mode.RecallAtK), formatRate(mode.MRRAtK),
				formatRate(mode.NDCGAtK), formatRate(mode.PrecisionAtK),
				formatRate(mode.StructureFidelity), formatRate(mode.NoiseClearance),
				formatRate(mode.TooShortRate), formatRate(mode.TooLongRate), formatRate(mode.ZeroRelevanceRate),
			})
			bars = append(bars, Bar{Label: mode.Mode, Value: mode.RecallAtK})
		}
		card.Tables = append(card.Tables, Table{
			Title: t("report.table.offline"),
			Headers: []string{
				t("cli.benchmark.col.mode"), t("cli.benchmark.col.docs"), t("cli.benchmark.col.chunks"),
				t("cli.benchmark.col.queries"), t("cli.benchmark.col.top-k"), t("cli.benchmark.col.recall"),
				t("cli.benchmark.col.mrr"), t("cli.benchmark.col.ndcg"), t("cli.benchmark.col.precision"),
				t("cli.benchmark.col.structure"), t("cli.benchmark.col.noise"),
				t("cli.benchmark.col.too-short"), t("cli.benchmark.col.too-long"), t("cli.benchmark.col.zero-relevance"),
			},
			Rows: rows,
		})
		card.Charts = append(card.Charts, Chart{Title: t("report.chart.offline-recall"), SVG: barChartSVG(bars, formatRate)})
	}
	if item.Online != nil {
		online := item.Online
		card.Tables = append(card.Tables, Table{
			Title: t("report.table.online"),
			Headers: []string{
				t("cli.benchmark.col.search-path"), t("cli.benchmark.col.rerank"), t("cli.benchmark.col.docs"),
				t("cli.benchmark.col.chunks"), t("cli.benchmark.col.queries"), t("cli.benchmark.col.top-k"),
				t("cli.benchmark.col.recall"), t("cli.benchmark.col.mrr"), t("cli.benchmark.col.ndcg"),
				t("cli.benchmark.col.precision"), t("cli.benchmark.col.keyword-coverage"),
				t("cli.benchmark.col.keyword-only"), t("cli.benchmark.col.vector-only"), t("cli.benchmark.col.both"),
			},
			Rows: [][]string{{
				pathLabel(online.SearchPath), boolLabel(online.Rerank), formatInt(online.Documents),
				formatInt(online.Chunks), formatInt(online.Queries), formatInt(online.TopK),
				formatRate(online.RecallAtK), formatRate(online.MRRAtK), formatRate(online.NDCGAtK),
				formatRate(online.PrecisionAtK), formatRate(online.KeywordCoverage),
				formatInt(online.KeywordOnly), formatInt(online.VectorOnly), formatInt(online.Both),
			}},
		})
	}
	if table, notes, ok := gateTable(item.Gate); ok {
		card.Tables = append(card.Tables, table)
		card.Notes = append(card.Notes, notes...)
	}
	return card
}

// captureCard 生成抓包卡片：逐用例指标与门禁结论。
func captureCard(item capturebench.Report, source string) Card {
	card := Card{
		Title:    t("report.card.capture-title", map[string]any{"Platform": item.Platform}),
		Subtitle: t("report.card.capture-subtitle", map[string]any{"Source": source}),
		Badge:    gateBadge(statusOf(item.Gate)),
	}
	rows := make([][]string, 0, len(item.Outcomes))
	for _, outcome := range item.Outcomes {
		rows = append(rows, []string{
			outcome.Name, outcome.Wire, outcome.Level, outcome.Mode, outcome.Replay,
			formatInt(outcome.SentCount), formatInt(outcome.CapturedCount), formatRate(outcome.LossRate),
			formatFloat(outcome.PPS), formatFloat(outcome.BPS), formatInt(int(outcome.DurationMs)),
		})
	}
	card.Tables = append(card.Tables, Table{
		Title: t("report.table.capture"),
		Headers: []string{
			t("report.col.case"), t("report.col.wire"), t("report.col.level"), t("report.col.mode"),
			t("report.col.replay"), t("report.col.sent"), t("report.col.captured"), t("report.col.loss-rate"),
			t("report.col.pps"), t("report.col.bps"), t("report.col.duration-ms"),
		},
		Rows: rows,
	})
	if table, notes, ok := gateTable(item.Gate); ok {
		card.Tables = append(card.Tables, table)
		card.Notes = append(card.Notes, notes...)
	}
	return card
}

// statusOf 返回门禁状态（nil 时为未知）。
func statusOf(gate *corpus.Gate) corpus.GateStatus {
	if gate == nil {
		return corpus.GateUnknown
	}
	return gate.Status
}

// gateTable 把门禁结论转成差异表与补充说明：没有门禁段时返回 ok=false。
func gateTable(gate *corpus.Gate) (Table, []string, bool) {
	if gate == nil {
		return Table{}, nil, false
	}
	rows := make([][]string, 0, len(gate.Diffs))
	for _, diff := range gate.Diffs {
		rows = append(rows, []string{
			diffLabel(diff.Kind), diff.Target, formatRate(diff.Current),
			formatRate(diff.Baseline), formatOptionalRate(diff.Tolerance), directionLabel(diff.Direction),
		})
	}
	notes := make([]string, 0, 3)
	if gate.BaselinePath != "" {
		notes = append(notes, t("report.note.baseline", map[string]any{"Path": gate.BaselinePath}))
	}
	if len(gate.NotRun) > 0 {
		notes = append(notes, t("report.note.not-run", map[string]any{"Items": strings.Join(gate.NotRun, ", ")}))
	}
	if gate.BaselineGeneratedAt != "" || gate.BaselineBuild != "" {
		notes = append(notes, t("report.note.baseline-audit", map[string]any{
			"Time": gate.BaselineGeneratedAt, "Build": gate.BaselineBuild,
		}))
	}
	return Table{
		Title:   t("report.table.gate"),
		Headers: []string{t("report.col.diff"), t("report.col.target"), t("report.col.current"), t("report.col.baseline"), t("report.col.tolerance"), t("report.col.direction")},
		Rows:    rows,
	}, notes, true
}

// qualityTable 生成质量指标表。
func qualityTable(metrics rag.Metrics) Table {
	return Table{
		Title:   t("report.table.quality"),
		Headers: []string{t("cli.benchmark.metric.title"), t("cli.benchmark.metric.value")},
		Rows:    metricRows(metrics, false),
	}
}

// costTable 生成成本指标表。
func costTable(metrics rag.Metrics) Table {
	return Table{
		Title:   t("report.table.cost"),
		Headers: []string{t("cli.benchmark.metric.title"), t("cli.benchmark.metric.value")},
		Rows: [][]string{
			{metricLabel("embed-tokens"), formatFloat(metrics.Cost.EmbedTokensPerQuery)},
			{metricLabel("content-tokens"), formatFloat(metrics.Cost.ContentTokensPerQuery)},
			{metricLabel("payload-tokens"), formatFloat(metrics.Cost.PayloadTokensPerQuery)},
			{metricLabel("payload-bytes"), formatFloat(metrics.Cost.PayloadBytesPerQuery)},
			{metricLabel("gold-doc-tokens"), formatFloat(metrics.Cost.GoldDocTokensPerQuery)},
			{metricLabel("rerank-calls"), formatFloat(metrics.Cost.RerankCallsPerQuery)},
			{metricLabel("rerank-prompt-tokens"), formatFloat(metrics.Cost.RerankPromptTokensPerQuery)},
			{metricLabel("rerank-completion-tokens"), formatFloat(metrics.Cost.RerankCompletionTokensPerQuery)},
			{metricLabel("rewrite-calls"), formatFloat(metrics.Cost.RewriteCallsPerQuery)},
			{metricLabel("rewrite-prompt-tokens"), formatFloat(metrics.Cost.RewritePromptTokensPerQuery)},
			{metricLabel("rewrite-completion-tokens"), formatFloat(metrics.Cost.RewriteCompletionTokensPerQuery)},
			{metricLabel("model-tokens"), formatFloat(metrics.Cost.ModelTokensPerQuery)},
			{metricLabel("content-p50"), formatFloat(metrics.Cost.ContentTokensP50)},
			{metricLabel("content-p95"), formatFloat(metrics.Cost.ContentTokensP95)},
			{metricLabel("content-max"), formatFloat(metrics.Cost.ContentTokensMax)},
			{metricLabel("payload-p95"), formatFloat(metrics.Cost.PayloadTokensP95)},
		},
	}
}

// performanceTable 生成性能指标表。
func performanceTable(metrics rag.Metrics) Table {
	return Table{
		Title:   t("report.table.performance"),
		Headers: []string{t("cli.benchmark.metric.title"), t("cli.benchmark.metric.value")},
		Rows: [][]string{
			{metricLabel("retrieve-mean"), formatMs(metrics.Performance.RetrieveMs.MeanMs)},
			{metricLabel("retrieve-p50"), formatMs(metrics.Performance.RetrieveMs.P50Ms)},
			{metricLabel("retrieve-p95"), formatMs(metrics.Performance.RetrieveMs.P95Ms)},
			{metricLabel("embed-mean"), formatMs(metrics.Performance.EmbedMs.MeanMs)},
			{metricLabel("path-stage-p95"), formatMs(metrics.Performance.PathStageMs.P95Ms)},
			{metricLabel("vector-p95"), formatMs(metrics.Performance.VectorMs.P95Ms)},
			{metricLabel("keyword-p95"), formatMs(metrics.Performance.KeywordMs.P95Ms)},
			{metricLabel("rerank-p95"), formatMs(metrics.Performance.RerankMs.P95Ms)},
			{metricLabel("queries-per-second"), formatFloat(metrics.Performance.QueriesPerSecond)},
			{t("report.fact.fuse-p95"), formatMs(metrics.Performance.FuseMs.P95Ms)},
			{t("report.fact.top-k-mean"), formatFloat(metrics.RetrievalTopK.Mean)},
			{t("report.fact.top-k-max"), formatFloat(metrics.RetrievalTopK.Max)},
		},
	}
}

// healthTable 生成稳定性指标表。
func healthTable(metrics rag.Metrics, answer bool) Table {
	rows := [][]string{
		{metricLabel("errors"), formatInt(metrics.Health.Errors)},
		{metricLabel("rerank-fallback-rate"), formatRate(metrics.Health.RerankFallbackRate)},
		{metricLabel("rerank-skipped-rate"), formatRate(metrics.Health.RerankSkippedRate)},
		{metricLabel("rerank-token-estimated"), formatInt(metrics.Health.RerankTokenEstimatedQueries)},
	}
	if answer {
		rows = append(rows,
			[]string{metricLabel("answer-errors"), formatInt(metrics.Health.AnswerErrors)},
			[]string{t("report.fact.answer-estimated"), formatInt(metrics.Health.AnswerTokenEstimatedQueries)},
		)
	}
	return Table{
		Title:   t("report.table.health"),
		Headers: []string{t("cli.benchmark.metric.title"), t("cli.benchmark.metric.value")},
		Rows:    rows,
	}
}

// metricRows 返回完整的质量指标行（逐臂明细分段与端到端共用）。
func metricRows(metrics rag.Metrics, answer bool) [][]string {
	rows := [][]string{
		{metricLabel("recall"), formatRate(metrics.Quality.Recall)},
		{metricLabel("precision"), formatRate(metrics.Quality.Precision)},
		{metricLabel("mrr"), formatRate(metrics.Quality.MRR)},
		{metricLabel("ndcg"), formatRate(metrics.Quality.NDCG)},
		{metricLabel("map"), formatRate(metrics.Quality.MAP)},
		{metricLabel("hit-rate"), formatRate(metrics.Quality.HitRate)},
		{metricLabel("zero-relevance"), formatRate(metrics.Quality.ZeroRelevanceRate)},
		{metricLabel("distinct-docs"), formatFloat(metrics.Quality.DistinctDocs)},
		{metricLabel("context-precision"), formatRate(metrics.Quality.ContextPrecision)},
		{metricLabel("noise-ratio"), formatRate(metrics.Quality.NoiseRatio)},
		{metricLabel("evidence-presence"), formatRate(metrics.Quality.EvidencePresenceRate)},
		{metricLabel("budget-omit-rate"), formatRate(metrics.Quality.BudgetOmitRate)},
		{metricLabel("conflict-rate"), formatRate(metrics.Quality.ConflictRate)},
		{metricLabel("payload-trim-rate"), formatRate(metrics.Quality.PayloadTrimRate)},
		{metricLabel("low-confidence"), formatRate(metrics.Quality.LowConfidenceRate)},
		{metricLabel("noise-flag"), formatRate(metrics.Quality.NoiseFlagRate)},
		{metricLabel("noise-false-alarm"), formatRate(metrics.Quality.NoiseFlagFalseAlarmRate)},
		{metricLabel("empty-result"), formatRate(metrics.Quality.EmptyResultRate)},
	}
	if answer {
		rows = append(rows, []string{metricLabel("answer-accuracy"), formatRate(metrics.Quality.AnswerAccuracy)})
	}
	return rows
}

// armsComparisonTable 生成跨臂指标对比表。
func armsComparisonTable(item rag.ArmReport) Table {
	headers := []string{t("cli.benchmark.metric.title")}
	for _, arm := range item.Arms {
		headers = append(headers, armLabel(item.Dimension, arm.Arm))
	}
	keys := []string{
		"recall", "precision", "mrr", "ndcg", "map", "hit-rate",
		"zero-relevance", "context-precision", "noise-ratio", "low-confidence",
		"noise-flag", "noise-false-alarm", "content-tokens", "model-tokens",
		"rerank-calls", "retrieval-topk-mean", "retrieve-p95", "errors",
	}
	rows := make([][]string, 0, len(keys))
	for _, key := range keys {
		row := []string{metricLabel(key)}
		for _, arm := range item.Arms {
			row = append(row, formatFloat(metricOf(arm.Metrics, key)))
		}
		rows = append(rows, row)
	}
	return Table{Title: t("report.table.arms"), Headers: headers, Rows: rows}
}

// metricOf 按指标键取值：跨臂对比、图表与逐臂明细共用同一份映射。
func metricOf(metrics rag.Metrics, key string) float64 {
	switch key {
	case "recall":
		return metrics.Quality.Recall
	case "precision":
		return metrics.Quality.Precision
	case "mrr":
		return metrics.Quality.MRR
	case "ndcg":
		return metrics.Quality.NDCG
	case "map":
		return metrics.Quality.MAP
	case "hit-rate":
		return metrics.Quality.HitRate
	case "zero-relevance":
		return metrics.Quality.ZeroRelevanceRate
	case "context-precision":
		return metrics.Quality.ContextPrecision
	case "noise-ratio":
		return metrics.Quality.NoiseRatio
	case "low-confidence":
		return metrics.Quality.LowConfidenceRate
	case "noise-flag":
		return metrics.Quality.NoiseFlagRate
	case "noise-false-alarm":
		return metrics.Quality.NoiseFlagFalseAlarmRate
	case "content-tokens":
		return metrics.Cost.ContentTokensPerQuery
	case "model-tokens":
		return metrics.Cost.ModelTokensPerQuery
	case "rerank-calls":
		return metrics.Cost.RerankCallsPerQuery
	case "retrieval-topk-mean":
		return metrics.RetrievalTopK.Mean
	case "retrieve-p95":
		return metrics.Performance.RetrieveMs.P95Ms
	case "errors":
		return float64(metrics.Health.Errors)
	default:
		return 0
	}
}

// attributionTable 生成检索路归因表。
func attributionTable(attribution *rag.PathAttribution) Table {
	return Table{
		Title:   t("report.table.attribution"),
		Headers: []string{t("report.col.item"), t("cli.benchmark.metric.value")},
		Rows: [][]string{
			{t("cli.benchmark.attribution.queries"), formatInt(attribution.Queries)},
			{t("cli.benchmark.attribution.keyword-hits"), formatInt(attribution.KeywordHits)},
			{t("cli.benchmark.attribution.vector-hits"), formatInt(attribution.VectorHits)},
			{t("cli.benchmark.attribution.hybrid-hits"), formatInt(attribution.HybridHits)},
			{t("cli.benchmark.attribution.both-hits"), formatInt(attribution.BothHits)},
			{t("cli.benchmark.attribution.keyword-only-hits"), formatInt(attribution.KeywordOnlyHits)},
			{t("cli.benchmark.attribution.vector-only-hits"), formatInt(attribution.VectorOnlyHits)},
			{t("cli.benchmark.attribution.neither-hits"), formatInt(attribution.NeitherHits)},
			{t("cli.benchmark.attribution.gain-over-keyword"), formatRate(attribution.HybridRecallGainOverKeyword)},
			{t("cli.benchmark.attribution.gain-over-vector"), formatRate(attribution.HybridRecallGainOverVector)},
			{t("cli.benchmark.attribution.items-keyword-only"), formatInt(attribution.HybridItemsKeywordOnly)},
			{t("cli.benchmark.attribution.items-vector-only"), formatInt(attribution.HybridItemsVectorOnly)},
			{t("cli.benchmark.attribution.items-both"), formatInt(attribution.HybridItemsBoth)},
			{t("cli.benchmark.attribution.items-other"), formatInt(attribution.HybridItemsOther)},
		},
	}
}

// queryTable 生成逐查询明细表（默认折叠）。
func queryTable(queries []rag.QueryRecord) Table {
	rows := make([][]string, 0, len(queries))
	for _, query := range queries {
		rows = append(rows, []string{
			query.QueryID, formatInt(query.RelevantDocs), formatInt(query.HitRank),
			formatRate(query.Recall), formatRate(query.Precision), formatRate(query.MRR),
			formatRate(query.NDCG), formatRate(query.AveragePrecision),
			formatInt(query.Items), formatInt(query.ContentTokens), formatInt(query.PayloadTokens),
			formatInt(query.OmittedItems), boolLabel(query.LowConfidence), boolLabel(query.Empty),
			formatMs(query.RetrieveMs), query.Error,
		})
	}
	return Table{
		Title: t("report.table.queries"),
		Headers: []string{
			t("report.col.query"), t("report.col.relevant"), t("report.col.hit-rank"),
			t("report.col.recall"), t("report.col.precision"), t("report.col.mrr"),
			t("report.col.ndcg"), t("report.col.ap"), t("report.col.items"),
			t("report.col.content-tokens"), t("report.col.payload-tokens"), t("report.col.omitted"),
			t("report.col.low-confidence"), t("report.col.empty"), t("report.col.retrieve-ms"),
			t("report.col.error"),
		},
		Rows: rows,
	}
}

// profileTable 生成口径快照附录：报告里生效的检索、切片与 embedding 配置，便于核对两份报告
// 是否同一口径。
func profileTable(profile rag.Profile) Table {
	return Table{
		Title:   t("report.table.profile"),
		Headers: []string{t("cli.benchmark.metric.title"), t("cli.benchmark.metric.value")},
		Rows: [][]string{
			{t("report.fact.paths"), pathLabel(profile.Retrieval.Paths)},
			{t("report.fact.fusion"), profile.Retrieval.Fusion},
			{t("report.fact.candidates"), formatInt(profile.Retrieval.Candidates)},
			{t("report.fact.max-topk"), formatInt(profile.Retrieval.MaxTopK)},
			{t("report.fact.adaptive"), boolLabel(profile.Retrieval.AdaptiveTopK)},
			{t("report.fact.adaptive-score-ratio"), formatRate(profile.Retrieval.AdaptiveScoreRatio)},
			{t("report.fact.adaptive-min-cluster-gap"), formatRate(profile.Retrieval.AdaptiveMinClusterGap)},
			{t("report.fact.min-relevance-score"), formatRate(profile.Retrieval.MinRelevanceScore)},
			{t("report.fact.min-vector-similarity"), formatRate(profile.Retrieval.MinVectorSimilarity)},
			{t("report.fact.weight-vector"), formatRate(profile.Retrieval.WeightVector)},
			{t("report.fact.weight-keyword"), formatRate(profile.Retrieval.WeightKeyword)},
			{t("report.fact.fine-rerank"), boolLabel(profile.Retrieval.FineRerank)},
			{t("report.fact.query-rewrite"), boolLabel(profile.Retrieval.QueryRewrite)},
			{t("report.fact.rewrite-variants"), formatInt(profile.Retrieval.QueryRewriteVariants)},
			{t("report.fact.inject-tokens"), formatInt(profile.Retrieval.InjectTokens)},
			{t("report.fact.chunk-mode"), profile.Chunking.Mode},
			{t("report.fact.chunk-size-tokens"), formatInt(profile.Chunking.SizeTokens)},
			{t("report.fact.chunk-overlap-tokens"), formatInt(profile.Chunking.OverlapTokens)},
			{t("report.fact.chunk-min-size-tokens"), formatInt(profile.Chunking.MinSizeTokens)},
			{t("report.fact.embedding"), profile.Embedding.Model},
			{t("report.fact.embedding-dimensions"), formatInt(profile.Embedding.Dimensions)},
		},
	}
}

// injectionHistogram 由逐查询注入条数生成直方图：条数 0-9 各一个桶，10 条及以上合并。
func injectionHistogram(queries []rag.QueryRecord) template.HTML {
	if len(queries) == 0 {
		return ""
	}
	const bucketCount = 10
	counts := make([]int, bucketCount+1)
	for _, query := range queries {
		items := query.Items
		if items < 0 {
			items = 0
		}
		if items > bucketCount {
			items = bucketCount
		}
		counts[items]++
	}
	buckets := make([]HistogramBucket, 0, len(counts))
	for index, count := range counts {
		label := formatInt(index)
		if index == bucketCount {
			label = t("report.chart.items-over", map[string]any{"Count": bucketCount})
		}
		buckets = append(buckets, HistogramBucket{Label: label, Count: count})
	}
	return histogramSVG(buckets)
}

// anomalyView 本地化一条异常查询。
func anomalyView(anomaly Anomaly) AnomalyView {
	reasons := make([]string, 0, len(anomaly.Reasons))
	for _, reason := range anomaly.Reasons {
		reasons = append(reasons, t("report.anomaly."+reason))
	}
	return AnomalyView{
		Source:        anomaly.Source,
		QueryID:       anomaly.QueryID,
		Reasons:       strings.Join(reasons, ", "),
		Items:         formatInt(anomaly.Items),
		ContentTokens: formatInt(anomaly.ContentTokens),
		RetrieveMs:    formatMs(anomaly.RetrieveMs),
		HitRank:       formatInt(anomaly.HitRank),
		RelevantDocs:  formatInt(anomaly.RelevantDocs),
		Recall:        formatRate(anomaly.Recall),
	}
}

// armLabel 返回臂的本地化名称：检索路维度用路名，开关维度用 off / on / fixed。
func armLabel(dimension rag.ArmDimension, arm rag.Arm) string {
	if dimension == rag.ArmDimensionPaths {
		return pathLabel(arm.ID(dimension))
	}
	return t("cli.benchmark.arm." + arm.ID(dimension))
}

// metricLabel 返回指标名的本地化文案（复用终端表格的同一组键）。
func metricLabel(key string) string {
	return t("cli.benchmark.metric." + key)
}

// diffLabel 返回差异类型的本地化文案：缺键时退回原始类型，避免页面出现 report.diff.xxx。
func diffLabel(kind corpus.DiffKind) string {
	label := t("report.diff." + string(kind))
	if strings.HasPrefix(label, "report.diff.") {
		return string(kind)
	}
	return label
}

// directionLabel 返回比较方向的本地化文案。
func directionLabel(direction corpus.DiffDirection) string {
	if direction == "" {
		return t("report.direction.exact")
	}
	return t("report.direction." + string(direction))
}

// directionSummary 返回门禁差异的方向概览（用于逐臂门禁表）。
func directionSummary(gate *corpus.Gate) string {
	if gate == nil || len(gate.Diffs) == 0 {
		return t("report.direction.exact")
	}
	directions := make([]string, 0, len(gate.Diffs))
	for _, diff := range gate.Diffs {
		directions = append(directions, directionLabel(diff.Direction))
	}
	return strings.Join(directions, ", ")
}

// boolLabel 把布尔值格式化为「是 / 否」。
func boolLabel(value bool) string {
	if value {
		return t("report.yes")
	}
	return t("report.no")
}

// formatOptionalRate 把可能为 0 的容差格式化：0 表示无容差概念，显示为横线。
func formatOptionalRate(value float64) string {
	if value == 0 {
		return "—"
	}
	return formatRate(value)
}
