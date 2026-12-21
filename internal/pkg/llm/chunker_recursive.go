package llm

import (
	// 标准库
	"context"
	"strings"

	// 第三方
	"github.com/cloudwego/eino/components/document"
	"github.com/cloudwego/eino/schema"
)

// recursiveSegmentKind 标识递归切片前切出的段落类型。
type recursiveSegmentKind int

const (
	// segText 普通文本段落（参与多级分隔符递归降级）
	segText recursiveSegmentKind = iota
	// segHeading ATX 标题行（保留在分块正文，只更新标题路径）
	segHeading
	// segAtomic 原子段落（围栏代码块、表格，整体成块）
	segAtomic
)

// recursiveSegment 是递归切片前切出的段落：text 一律是原文的连续切片，按序拼接即逐字节还原原文。
type recursiveSegment struct {
	// kind 段落类型
	kind recursiveSegmentKind
	// text 段落正文（标题段落与原子段落含行尾换行，正文零丢失）
	text string
	// unit 原子单元类型（仅 segAtomic 使用：围栏代码块或表格）
	unit mdUnitKind
	// path 段落所属标题路径（不解释 markdown 结构的来源恒为空）
	path string
}

// RecursiveChunker 是多级分隔符递归降级切片器（recursive 模式），实现 eino
// document.Transformer 接口：输入 Document.Content 为文档正文，输出切片后的 chunk 文档，每个
// chunk 的 MetaData 携带 chunkIndex、headingPath 并保留输入 MetaData。分块规则：
//   - 结构解释按来源画像开关：markdown / docx / pdf 把围栏代码块与表格冻结为原子段落（整体成块，
//     不参与任何层级拆分），并识别 ATX 标题行更新标题路径；标题行保留在分块正文中（与 structural
//     模式不同），且不作为硬边界：标题行（含 PDF 的 `## Page N` 页边界行）与后续正文一起累积成块，
//     块的 headingPath 取块内首个片段所属路径。txt 整篇按普通文本处理，#、|、> 一律是普通文本，
//     headingPath 恒为空；
//   - 其余文本按来源的分隔符层级递归降级（见 separators.go）：当前层级拆分后仍超
//     chunking.sizeTokens 的片段进入下一层级，所有层级都没有可用分隔符时按 token 预算在 rune
//     边界兜底切分；
//   - 拆分无损：分隔符保留在前一片尾部（标题行与页边界两级按行首拆分，标记行归入后一片），分块
//     正文按序拼接即还原原文（接缝复用片段除外）；
//   - 拆出的片段按预算自底向上合并成块（尽量填满 chunking.sizeTokens 且不超），尾部余量均衡与
//     过短块合并复用 settleBlocks / balanceTail / mergeBlock；
//   - 仅当一块因达到上限被切开时，其下一块才复用该块尾部片段（累计不超过 chunking.overlapTokens
//     且不超过该块估算的一半）；原子单元边界不复用（标题行不构成边界，接缝复用可跨标题行）。
type RecursiveChunker struct {
	// profile 来源画像（决定 markdown 结构解释开关与分隔符层级清单）
	profile sourceProfile
	// sizeTokens 单块 token 上限
	sizeTokens int
	// overlapTokens 接缝复用的 token 上限
	overlapTokens int
	// minSizeTokens 单块 token 下限
	minSizeTokens int
}

// NewRecursiveChunker 构造 RecursiveChunker：sizeTokens <= 0 时回退 512，overlapTokens < 0 时
// 按 0 处理，minSizeTokens < 0 时按 0 处理，minSizeTokens > sizeTokens 时收敛为 sizeTokens。
func NewRecursiveChunker(source Source, sizeTokens, overlapTokens, minSizeTokens int) *RecursiveChunker {
	if sizeTokens <= 0 {
		sizeTokens = defaultChunkSizeTokens
	}
	if overlapTokens < 0 {
		overlapTokens = 0
	}
	if minSizeTokens < 0 {
		minSizeTokens = 0
	}
	if minSizeTokens > sizeTokens {
		minSizeTokens = sizeTokens
	}
	return &RecursiveChunker{
		profile:       sourceProfileFor(source),
		sizeTokens:    sizeTokens,
		overlapTokens: overlapTokens,
		minSizeTokens: minSizeTokens,
	}
}

// Transform 对每个输入文档执行递归降级切片，返回切片后的 chunk 文档列表。
func (c *RecursiveChunker) Transform(_ context.Context, src []*schema.Document, _ ...document.TransformerOption) ([]*schema.Document, error) {
	var out []*schema.Document
	for _, doc := range src {
		out = append(out, c.chunk(doc)...)
	}
	return out, nil
}

// chunk 将单个文档切为多个 chunk；空文档/纯空白返回空切片。
func (c *RecursiveChunker) chunk(doc *schema.Document) []*schema.Document {
	segments := c.segments(doc.Content)
	if len(segments) == 0 {
		return nil
	}
	p := blockPlanner{sizeTokens: c.sizeTokens, overlapTokens: c.overlapTokens}
	for _, seg := range segments {
		switch seg.kind {
		case segHeading:
			// 标题行与页边界行不是硬边界：不结算当前块，标题行作为正文片段与后续内容一起累积
			// 成块（页标题与后续页内容同块），消除「仅含标题行」的碎片块；块标题路径由块内首个
			// 片段决定（见 blockPlanner.start）
			p.path = seg.path
			c.pushText(&p, seg.text)
		case segAtomic:
			// 原子段落整体成块：不拆分、不参与任何层级的降级与接缝复用
			p.addAtomic(mdUnit{kind: seg.unit, text: seg.text, path: seg.path})
		default:
			p.path = seg.path
			c.pushText(&p, seg.text)
		}
	}
	p.flush(false)
	blocks := settleBlocks(p.blocks, c.minSizeTokens, c.sizeTokens)
	out := make([]*schema.Document, 0, len(blocks))
	for i, b := range blocks {
		out = append(out, newChunkDoc(doc, i, b.path, b.text()))
	}
	return out
}

// pushText 把一段文本递归降级拆为叶子片段后逐个累积到块规划器：片段分隔符一律为空串，块正文按序
// 直接拼接即还原原文（接缝复用片段除外，其正文已在上一块尾部）。
func (c *RecursiveChunker) pushText(p *blockPlanner, text string) {
	for _, leaf := range c.splitLeaves(text) {
		p.push(chunkPiece{text: leaf})
	}
}

// splitLeaves 按来源的分隔符层级把文本递归降级拆为不超上限的叶子片段：片段已在上限内时直接返回；
// 否则按当前层级拆分，仍超预算的部分继续降级；所有层级都没有可用分隔符时按 token 预算在 rune
// 边界兜底切分。
func (c *RecursiveChunker) splitLeaves(text string) []string {
	return c.splitAt(text, 0)
}

// splitAt 从层级 level 起拆分单个片段：本层级没有可用分隔符时原样降级到下一层级，拆分出的多个
// 片段各自继续降级。
func (c *RecursiveChunker) splitAt(text string, level int) []string {
	if text == "" {
		return nil
	}
	if EstimateTokens(text) <= c.sizeTokens {
		return []string{text}
	}
	if level >= len(c.profile.separators) {
		// 层级耗尽：按 token 预算兜底（清单末级为 rune 兜底，正常不会走到这里）
		return splitByTokenBudget(text, c.sizeTokens)
	}
	parts := splitByLevel(text, c.profile.separators[level], c.sizeTokens)
	if len(parts) <= 1 {
		return c.splitAt(text, level+1)
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, c.splitAt(part, level+1)...)
	}
	return out
}

// segments 按来源画像把正文切为段落序列：解释 markdown 结构时把围栏代码块与表格冻结为原子段落、
// 把 ATX 标题行单独切出并维护标题路径；不解释结构的来源（txt）整篇作为一个普通文本段落。各段落
// 都是原文的连续切片，按序拼接即逐字节还原原文。
func (c *RecursiveChunker) segments(content string) []recursiveSegment {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	if !c.profile.explainMarkdown {
		return []recursiveSegment{{kind: segText, text: content}}
	}
	lines := strings.Split(content, "\n")
	starts := lineStartOffsets(lines)
	// lineEnd 返回第 line 行（含行尾换行；最后一行不含换行）在 content 中的结束偏移
	lineEnd := func(line int) int {
		if line+1 < len(starts) {
			return starts[line+1]
		}
		return len(content)
	}
	var (
		out      []recursiveSegment
		textFrom int      // 当前普通文本段落的起始偏移
		stack    []string // 标题路径栈
		depth    []int    // 与 stack 对应的标题层级
		path     string
	)
	emitText := func(upto int) {
		if upto > textFrom {
			out = append(out, recursiveSegment{kind: segText, text: content[textFrom:upto], path: path})
		}
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		if lv, text, ok := parseATXHeading(line); ok {
			emitText(starts[i])
			stack, depth = pushHeading(stack, depth, lv, text)
			path = strings.Join(stack, " / ")
			out = append(out, recursiveSegment{kind: segHeading, text: content[starts[i]:lineEnd(i)], path: path})
			textFrom = lineEnd(i)
			i++
			continue
		}
		if ch, ok := fenceOpener(line); ok {
			// 冻结围栏代码块：从开启行延伸到闭合行，整体作为原子段落
			_, next := scanFencedBlock(lines, i, ch)
			emitText(starts[i])
			out = append(out, recursiveSegment{
				kind: segAtomic,
				text: content[starts[i]:lineEnd(next-1)],
				unit: unitCodeBlock,
				path: path,
			})
			textFrom = lineEnd(next - 1)
			i = next
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "|") {
			// 冻结表格块：连续表格行整体作为原子段落
			_, next := scanTable(lines, i)
			emitText(starts[i])
			out = append(out, recursiveSegment{
				kind: segAtomic,
				text: content[starts[i]:lineEnd(next-1)],
				unit: unitTable,
				path: path,
			})
			textFrom = lineEnd(next - 1)
			i = next
			continue
		}
		i++
	}
	emitText(len(content))
	return out
}

// lineStartOffsets 返回各行在正文中的起始偏移（行划分口径与 strings.Split(content, "\n") 一致）。
func lineStartOffsets(lines []string) []int {
	starts := make([]int, len(lines))
	offset := 0
	for i, line := range lines {
		starts[i] = offset
		offset += len(line) + len(newlineMark)
	}
	return starts
}
