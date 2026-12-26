package llm

import (
	// 标准库
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	// 第三方
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// semanticWindowFactor 是语义模式窗口预算相对单块上限的放大倍数：窗口预算不大于单块上限时一次
// 模型调用只覆盖一块，失去语义切分的意义，故按该倍数放大窗口预算。
const semanticWindowFactor = 4

// defaultSemanticSystemPrompt 是语义模式的默认系统提示词，在 opts.SystemPrompt 为空时使用。
const defaultSemanticSystemPrompt = "你是文档切片助手：阅读给定的文档片段，只在语义完整的位置给出切分断点，" +
	"并严格按要求的 JSON 对象输出，不输出任何解释或多余文本。"

// ChatCompleter 是语义切片所需的最小对话接口：只含非流式 Generate，使 domain 侧的
// port.ChatGenerator（同时含 Generate 与 Stream）可直接满足，避免本包反向依赖 domain 层。
type ChatCompleter interface {
	// Generate 非流式生成一次对话
	Generate(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.Message, error)
}

// SemanticOptions 是 semantic 模式（大模型辅助语义断点切片）的构造参数。
type SemanticOptions struct {
	// SizeTokens 单块 token 上限，<=0 时回退 512
	SizeTokens int
	// OverlapTokens 接缝复用的 token 上限，<0 时按 0
	OverlapTokens int
	// MinSizeTokens 单块 token 下限，<0 时按 0，超过上限时收敛为上限
	MinSizeTokens int
	// WindowTokens 单次模型调用的窗口预算，<=SizeTokens 时取 SizeTokens 的 semanticWindowFactor 倍
	WindowTokens int
	// SystemPrompt 断点请求的 system 提示词，为空时使用内置默认提示词
	SystemPrompt string
}

// SemanticResult 是一次语义切片的结果。
type SemanticResult struct {
	// Chunks 分块结果
	Chunks []*schema.Document
	// FallbackWindows 本次因模型不可用或输出非法而回落递归切分的窗口数，供上层日志与告警使用
	FallbackWindows int
}

// SemanticChunker 是大模型辅助语义断点切片器（semantic 模式）：先按窗口预算把正文切成不切断
// 原子单元的窗口，再请求对话模型给出窗口内的 rune 断点，校验后把窗口切成候选片段，最后与回落
// 片段一起交给同一套 token 预算治理收口（超长按句界/预算拆分、尾部余量均衡、过短与相邻合并）。
// 模型不可用、超时、回复为空或断点全部非法时，该窗口回落递归切分；分块 MetaData 与 structural
// 模式一致（保留输入 MetaData，补 chunkIndex 与 headingPath）。
type SemanticChunker struct {
	// profile 来源画像（按 source 解析，决定是否解释 markdown 结构与冻结原子单元）
	profile sourceProfile
	// chat 断点请求使用的对话客户端，nil 表示无可用模型（整篇回落递归）
	chat ChatCompleter
	// sizeTokens 单块 token 上限
	sizeTokens int
	// overlapTokens 接缝复用的 token 上限
	overlapTokens int
	// minSizeTokens 单块 token 下限
	minSizeTokens int
	// windowTokens 单次模型调用的窗口预算
	windowTokens int
	// systemPrompt 断点请求的 system 提示词
	systemPrompt string
}

// NewSemanticChunker 构造语义切片器：sizeTokens <= 0 时回退 512，overlapTokens < 0 时按 0，
// minSizeTokens < 0 时按 0，minSizeTokens > sizeTokens 时收敛为 sizeTokens，windowTokens 不大于
// sizeTokens 时取 sizeTokens 的 semanticWindowFactor 倍；chat 可为 nil（此时整篇回落递归切分）。
func NewSemanticChunker(source Source, chat ChatCompleter, opts SemanticOptions) *SemanticChunker {
	sizeTokens := opts.SizeTokens
	if sizeTokens <= 0 {
		sizeTokens = defaultChunkSizeTokens
	}
	overlapTokens := opts.OverlapTokens
	if overlapTokens < 0 {
		overlapTokens = 0
	}
	minSizeTokens := opts.MinSizeTokens
	if minSizeTokens < 0 {
		minSizeTokens = 0
	}
	if minSizeTokens > sizeTokens {
		minSizeTokens = sizeTokens
	}
	windowTokens := opts.WindowTokens
	if windowTokens <= sizeTokens {
		windowTokens = sizeTokens * semanticWindowFactor
	}
	systemPrompt := strings.TrimSpace(opts.SystemPrompt)
	if systemPrompt == "" {
		systemPrompt = defaultSemanticSystemPrompt
	}
	return &SemanticChunker{
		profile:       sourceProfileFor(source),
		chat:          chat,
		sizeTokens:    sizeTokens,
		overlapTokens: overlapTokens,
		minSizeTokens: minSizeTokens,
		windowTokens:  windowTokens,
		systemPrompt:  systemPrompt,
	}
}

// Split 对单个文档执行语义切片，返回分块结果与本次回落递归切分的窗口数。模型调用失败不重试：
// 该窗口整体回落递归切分并计入 FallbackWindows；上下文已取消时立即停止请求与后续窗口，返回已
// 产出的分块。doc 为 nil 或正文为空白时返回空结果。
func (c *SemanticChunker) Split(ctx context.Context, doc *schema.Document) SemanticResult {
	if doc == nil || strings.TrimSpace(doc.Content) == "" {
		return SemanticResult{}
	}
	segments := semanticSegments(doc.Content, c.profile)
	if len(segments) == 0 {
		return SemanticResult{}
	}
	windows := c.splitSemanticWindows(doc.Content, segments)
	if len(windows) == 0 {
		return SemanticResult{}
	}
	p := &blockPlanner{sizeTokens: c.sizeTokens, overlapTokens: c.overlapTokens}
	var result SemanticResult
	if c.chat == nil {
		// 没有可用的对话模型：整篇回落递归切分，回落次数按窗口数计（此时窗口数至少为 1）
		for _, win := range windows {
			feedSemanticFallback(p, win)
		}
		result.FallbackWindows = len(windows)
		result.Chunks = c.settle(doc, p)
		return result
	}
	for _, win := range windows {
		if ctx.Err() != nil {
			break
		}
		candidates, err := c.requestSemanticCandidates(ctx, win)
		if err != nil {
			result.FallbackWindows++
			feedSemanticFallback(p, win)
			continue
		}
		for _, cand := range candidates {
			for _, item := range cand.items {
				feedSemanticSegment(p, item)
			}
			// 模型断点即分块边界：每个候选片段单独结算，过短片段由 settleBlocks 合并
			p.flush(false)
		}
	}
	result.Chunks = c.settle(doc, p)
	return result
}

// settle 结算规划器中剩余的片段，把全部块候选交给预算治理收口后组装为 chunk 文档。
func (c *SemanticChunker) settle(doc *schema.Document, p *blockPlanner) []*schema.Document {
	p.flush(false)
	blocks := settleBlocks(p.blocks, c.minSizeTokens, c.sizeTokens)
	out := make([]*schema.Document, 0, len(blocks))
	for i, b := range blocks {
		out = append(out, newChunkDoc(doc, i, b.path, b.text()))
	}
	return out
}

// semanticMessages 构造一次断点请求的消息序列：system 为配置的提示词，user 携带窗口正文与明确的
// JSON 输出契约。
func (c *SemanticChunker) semanticMessages(text string) []*schema.Message {
	return []*schema.Message{
		schema.SystemMessage(c.systemPrompt),
		schema.UserMessage(semanticUserPrompt(text)),
	}
}

// requestSemanticCandidates 请求模型并把回复转为候选片段：调用失败、回复为空、无法解析出 JSON
// 对象、断点全部非法或全部落在原子单元内部时返回错误，由调用方按窗口回落递归切分。
func (c *SemanticChunker) requestSemanticCandidates(ctx context.Context, win semanticWindow) ([]semanticCandidate, error) {
	resp, err := c.chat.Generate(ctx, c.semanticMessages(win.text), NoThinkingOptions(c.chat)...)
	if err != nil {
		return nil, errors.Wrapf(err, "semantic chunking: generate breakpoints")
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return nil, errors.New("semantic chunking: empty breakpoint response")
	}
	raw, ok := parseSemanticBreakpoints(resp.Content)
	if !ok {
		return nil, errors.New("semantic chunking: response contains no breakpoint json object")
	}
	valid := validateSemanticBreakpoints(raw, utf8.RuneCountInString(win.text))
	candidates := semanticCandidates(win, valid)
	if len(candidates) == 0 {
		return nil, errors.Newf("semantic chunking: %d breakpoints, none usable", len(raw))
	}
	return candidates, nil
}

// semanticSegment 是语义切片的窗口单元：正文与偏移都是原文的连续子串，原子单元（围栏代码块、
// 表格）不再拆分，标题单元保留在正文中并更新所属标题路径。
type semanticSegment struct {
	// start 单元正文在原文中的起始字节偏移
	start int
	// end 单元正文在原文中的结束字节偏移（不含）
	end int
	// text 单元正文（等于原文 [start, end) 区间）
	text string
	// kind 单元类型
	kind mdUnitKind
	// atomic 是否为原子单元（围栏代码块、表格）
	atomic bool
	// path 单元所属标题路径（不解释 markdown 结构的来源恒为空）
	path string
}

// semanticWindow 是一次断点请求覆盖的窗口：正文为原文连续子串，segs 为窗口内的单元序列。
type semanticWindow struct {
	// text 窗口正文
	text string
	// base 窗口正文在原文中的起始字节偏移
	base int
	// segs 窗口内的单元序列，按原文顺序排列且首尾相接覆盖窗口正文的非空白部分
	segs []semanticSegment
}

// semanticCandidate 是由断点切出的候选片段：items 为片段覆盖的单元子序列，正文已按片段边界裁切。
type semanticCandidate struct {
	// items 候选片段覆盖的单元切片
	items []semanticSegment
}

// semanticSegments 按来源画像把正文解析为窗口单元序列：解释 markdown 结构时识别 ATX 标题行、
// 围栏代码块、表格、列表与引用（代码块与表格标记为原子单元，标题行保留在正文中并更新标题路径），
// 不解释时按空行切分普通段落（txt 的 #、|、> 一律是普通文本，标题路径恒为空）。
func semanticSegments(content string, profile sourceProfile) []semanticSegment {
	lines := strings.Split(content, "\n")
	starts := semanticLineStarts(content)
	if !profile.explainMarkdown {
		return semanticPlainSegments(content, lines, starts)
	}
	var (
		segs  []semanticSegment
		stack []string
		level []int
		path  string
	)
	i, n := 0, len(lines)
	for i < n {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			i++
			continue
		}
		if lv, text, ok := parseATXHeading(line); ok {
			stack, level = pushHeading(stack, level, lv, text)
			path = strings.Join(stack, " / ")
			segs = append(segs, semanticSegment{
				start: starts[i],
				end:   starts[i] + len(line),
				text:  line,
				kind:  unitHeading,
				path:  path,
			})
			i++
			continue
		}
		var (
			text   string
			next   int
			kind   = unitParagraph
			atomic bool
		)
		if ch, ok := fenceOpener(line); ok {
			text, next = scanFencedBlock(lines, i, ch)
			kind, atomic = unitCodeBlock, true
		} else if strings.HasPrefix(strings.TrimSpace(line), "|") {
			text, next = scanTable(lines, i)
			kind, atomic = unitTable, true
		} else if isListMarker(line) {
			text, next = scanList(lines, i)
			kind = unitList
		} else if strings.HasPrefix(strings.TrimSpace(line), ">") {
			text, next = scanQuote(lines, i)
			kind = unitQuote
		} else {
			text, next = scanParagraph(lines, i)
		}
		segs = append(segs, semanticSegment{
			start:  starts[i],
			end:    starts[i] + len(text),
			text:   text,
			kind:   kind,
			atomic: atomic,
			path:   path,
		})
		i = next
	}
	return segs
}

// semanticPlainSegments 把正文按空行切为普通段落单元（不解释 markdown 结构的来源使用），
// 标题路径恒为空。
func semanticPlainSegments(content string, lines []string, starts []int) []semanticSegment {
	var (
		out   []semanticSegment
		start = -1
		end   int
	)
	appendUnit := func() {
		if start < 0 {
			return
		}
		out = append(out, semanticSegment{
			start: start,
			end:   end,
			text:  content[start:end],
			kind:  unitParagraph,
		})
		start = -1
	}
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			appendUnit()
			continue
		}
		if start < 0 {
			start = starts[i]
		}
		end = starts[i] + len(line)
	}
	appendUnit()
	return out
}

// semanticLineStarts 返回正文每行起始处的字节偏移。
func semanticLineStarts(content string) []int {
	starts := make([]int, 1, strings.Count(content, "\n")+1)
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// splitSemanticWindows 按单元边界累积窗口正文直到窗口预算：窗口边界只落在单元边界，原子单元
// 不会被窗口切开；单个单元自身超过窗口预算时独占一个窗口（允许超窗口，交由预算治理收口）。
func (c *SemanticChunker) splitSemanticWindows(content string, segs []semanticSegment) []semanticWindow {
	var (
		out    []semanticWindow
		cur    []semanticSegment
		tokens int
	)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		base := cur[0].start
		out = append(out, semanticWindow{text: content[base:cur[len(cur)-1].end], base: base, segs: cur})
		cur, tokens = nil, 0
	}
	for _, seg := range segs {
		// 单元之间的空行也计入预算，避免窗口正文估算偏低
		cost := EstimateTokens("\n\n" + seg.text)
		if len(cur) > 0 && tokens+cost > c.windowTokens {
			flush()
		}
		cur = append(cur, seg)
		tokens += cost
	}
	flush()
	return out
}

// semanticCandidates 按合法断点把窗口切成候选片段：断点为窗口正文开头的 rune 偏移，落在原子单元
// 内部的断点被丢弃以保证原子单元不被切断；无可用断点时返回空切片，由调用方按窗口回落。
func semanticCandidates(win semanticWindow, breakpoints []int) []semanticCandidate {
	if len(breakpoints) == 0 || len(win.segs) == 0 {
		return nil
	}
	runeBytes := semanticRuneByteOffsets(win.text)
	bounds := []int{win.base}
	for _, bp := range breakpoints {
		if bp <= 0 || bp >= len(runeBytes) {
			continue
		}
		pos := win.base + runeBytes[bp]
		if pos <= bounds[len(bounds)-1] || semanticInsideAtomic(win.segs, pos) {
			continue
		}
		bounds = append(bounds, pos)
	}
	if len(bounds) == 1 {
		return nil
	}
	bounds = append(bounds, win.segs[len(win.segs)-1].end)
	out := make([]semanticCandidate, 0, len(bounds)-1)
	for i := 1; i < len(bounds); i++ {
		cand := semanticCandidate{}
		for _, seg := range win.segs {
			start := max(seg.start, bounds[i-1])
			end := min(seg.end, bounds[i])
			if start >= end {
				continue
			}
			item := seg
			item.start, item.end = start, end
			item.text = seg.text[start-seg.start : end-seg.start]
			cand.items = append(cand.items, item)
		}
		if len(cand.items) == 0 {
			continue
		}
		out = append(out, cand)
	}
	return out
}

// semanticInsideAtomic 报告字节偏移是否严格落在某个原子单元内部（与单元边界重合不算内部）。
func semanticInsideAtomic(segs []semanticSegment, pos int) bool {
	for _, seg := range segs {
		if seg.atomic && pos > seg.start && pos < seg.end {
			return true
		}
	}
	return false
}

// semanticRuneByteOffsets 返回文本每个 rune 起始处的字节偏移，长度等于 rune 数。
func semanticRuneByteOffsets(text string) []int {
	out := make([]int, 0, utf8.RuneCountInString(text))
	for i := range text {
		out = append(out, i)
	}
	return out
}

// feedSemanticFallback 用一个窗口的单元序列回落递归切分：按来源画像的层级顺序（标题边界 →
// 列表/引用行 → 句界 → token 预算）逐级拆分并累积，原子单元整体成块。
func feedSemanticFallback(p *blockPlanner, win semanticWindow) {
	for _, seg := range win.segs {
		feedSemanticSegment(p, seg)
	}
	p.flush(false)
}

// feedSemanticSegment 把一个窗口单元喂给预算规划器：标题行作为硬边界先结算当前块并切换标题路径，
// 原子单元整体成块，普通单元按句界（列表、引用按行）拆为片段后累积。
func feedSemanticSegment(p *blockPlanner, seg semanticSegment) {
	switch {
	case seg.kind == unitHeading:
		p.flush(false)
		p.path = seg.path
		for _, pc := range textPieces(seg.text, unitParagraph, p.sizeTokens) {
			p.push(pc)
		}
	case seg.atomic:
		p.addAtomic(mdUnit{kind: seg.kind, text: seg.text, path: seg.path})
	default:
		p.addUnit(mdUnit{kind: seg.kind, text: seg.text, path: seg.path})
	}
}

// semanticUserPrompt 构造一次断点请求的 user 消息：窗口正文 + 明确的 JSON 输出契约。
func semanticUserPrompt(text string) string {
	var sb strings.Builder
	sb.WriteString("请阅读下面的文档片段，只在语义完整的位置给出切分断点。\n")
	sb.WriteString("输出要求：\n")
	sb.WriteString("1. 只输出一个 JSON 对象，形如 {\"breakpoints\":[12,45]}，不要输出解释、注释或多余文本。\n")
	sb.WriteString("2. breakpoints 的元素是相对片段正文开头的 rune 偏移（从 0 开始计数）。\n")
	sb.WriteString("3. 断点必须严格递增，且都落在 1 与片段 rune 总数减 1 之间（含两端）。\n")
	sb.WriteString("4. 没有合适的断点时输出 {\"breakpoints\":[]}。\n\n")
	sb.WriteString("片段正文：\n")
	sb.WriteString(text)
	return sb.String()
}

// parseSemanticBreakpoints 从模型回复中解析首个 JSON 对象的 breakpoints 数组：容忍前后多余文本，
// 非数字或非整数元素丢弃；无法解析出 JSON 对象时 ok=false。
func parseSemanticBreakpoints(reply string) (breakpoints []int, ok bool) {
	start := strings.Index(reply, "{")
	if start < 0 {
		return nil, false
	}
	var payload struct {
		Breakpoints []any `json:"breakpoints"`
	}
	if err := json.NewDecoder(strings.NewReader(reply[start:])).Decode(&payload); err != nil {
		return nil, false
	}
	out := make([]int, 0, len(payload.Breakpoints))
	for _, raw := range payload.Breakpoints {
		num, isNumber := raw.(float64)
		if !isNumber {
			continue
		}
		value := int(num)
		if float64(value) != num {
			continue
		}
		out = append(out, value)
	}
	return out, true
}

// validateSemanticBreakpoints 丢弃越界（<=0 或 >= rune 数）与非严格递增的断点，返回按序可用断点。
func validateSemanticBreakpoints(breakpoints []int, runeLen int) []int {
	out := make([]int, 0, len(breakpoints))
	last := 0
	for _, bp := range breakpoints {
		if bp <= last || bp >= runeLen {
			continue
		}
		out = append(out, bp)
		last = bp
	}
	return out
}
