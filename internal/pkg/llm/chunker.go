package llm

import (
	// 标准库
	"context"
	"maps"
	"strconv"
	"strings"

	// 第三方
	"github.com/cloudwego/eino/components/document"
	"github.com/cloudwego/eino/schema"
)

// defaultChunkSizeTokens 是单块 token 上限的回退值：行为参数注册表中 chunking.sizeTokens 的
// 出厂默认值，构造参数非正数时使用。
const defaultChunkSizeTokens = 512

// ChunkMode 是文档切片模式的取值类型（chunkMode 枚举类，参数 chunking.mode）：每种模式对应本包
// 的一个切片器实现，声明顺序即枚举类条目顺序与前端下拉展示顺序。
type ChunkMode string

// 切片模式常量：取值空间只在本处声明，参数注册表经 ChunkModeValues 派生，不得重抄字面量。
const (
	// ChunkModeStructural 结构感知切片：按 Markdown 标题、围栏代码块与表格等结构边界切分，
	// 由 MarkdownChunker 实现
	ChunkModeStructural ChunkMode = "structural"
	// ChunkModeRecursive 递归分隔符切片：按数据源声明的多级分隔符逐层降级拆分，
	// 适用于无标题结构的 PDF / TXT 正文，由 RecursiveChunker 实现
	ChunkModeRecursive ChunkMode = "recursive"
	// ChunkModeSemantic 大模型辅助语义切片：由对话模型给出语义断点，再按 token 预算收口；
	// 模型不可用、超时或输出非法时回落 recursive，由 SemanticChunker 实现
	ChunkModeSemantic ChunkMode = "semantic"
)

// chunkModeValues 是 chunkMode 枚举类的取值空间，声明顺序即枚举类条目顺序与前端下拉展示顺序。
var chunkModeValues = []ChunkMode{ChunkModeStructural, ChunkModeRecursive, ChunkModeSemantic}

// ChunkModeValues 返回切片模式取值清单（库内存储值，声明顺序即前端下拉顺序）：行为参数注册表
// 据此派生 chunking.mode 的取值空间（取值类型即 ChunkMode），不在注册表处重抄字面量。
func ChunkModeValues() []string {
	values := make([]string, 0, len(chunkModeValues))
	for _, mode := range chunkModeValues {
		values = append(values, string(mode))
	}
	return values
}

// mdUnitKind 标识 markdown 解析出的原子单元类型。
type mdUnitKind int

const (
	// unitHeading 标题行（硬边界标记，自身不产出块正文）
	unitHeading mdUnitKind = iota
	// unitParagraph 普通段落
	unitParagraph
	// unitCodeBlock 围栏代码块
	unitCodeBlock
	// unitTable 表格块
	unitTable
	// unitList 列表块
	unitList
	// unitQuote 引用块
	unitQuote
)

// mdUnit 是行级解析 markdown 得到的不可拆散原子单元。
type mdUnit struct {
	kind mdUnitKind // 单元类型
	text string     // 单元正文（不含标题行）
	path string     // 单元所在标题路径（如 "Root / Sub"）
}

// MarkdownChunker 是 Markdown 结构感知切片器（structural 模式），实现 eino
// document.Transformer 接口：输入 Document.Content 为文档正文，输出切片后的 chunk 文档，每个
// chunk 的 MetaData 携带 chunkIndex、headingPath 并保留输入 MetaData。分块规则：
//   - 结构解释按来源画像开关：markdown / docx / pdf 解释 markdown 结构（行级解析 ATX 标题、
//     围栏代码块、表格块、列表块、引用块与普通段落），txt 与不解释的来源整篇按普通段落处理，
//     #、|、> 与数字列表一律是普通文本，headingPath 恒为空；
//   - 标题为硬边界：命中标题即结算当前块并更新标题路径，正文不含标题重复行（标题文本只存在于
//     headingPath）；
//   - 长度预算一律按 EstimateTokens 的 token 估算：普通段落按句界拆分、列表与引用按行边界拆分，
//     拆分后按 chunking.sizeTokens 填满成块；代码块与表格为原子单元，即使整体超长也整体成一块；
//   - 过短块在同标题路径内后向累积，整节仍不足 chunking.minSizeTokens 且存在上一块时并入上一块；
//     文档首个标题之前的前言（headingPath 为空）不足下限时并入后一块，沿用后一块的标题路径，不单独
//     产出碎片块（文档只有前言且不足下限时保留）；
//   - 仅当一块因达到 chunking.sizeTokens 被切开时，其下一块才按 chunking.overlapTokens 复用该块
//     尾部整句衔接（累计不超过该块估算的一半）；标题边界、原子单元边界与文档末尾不复用。
type MarkdownChunker struct {
	// profile 来源画像（按 source 解析，决定是否解释 markdown 结构）
	profile sourceProfile
	// sizeTokens 单块 token 上限
	sizeTokens int
	// overlapTokens 接缝复用的 token 上限
	overlapTokens int
	// minSizeTokens 单块 token 下限
	minSizeTokens int
}

// NewMarkdownChunker 构造 MarkdownChunker：sizeTokens <= 0 时回退 512，overlapTokens < 0 时按 0
// 处理，minSizeTokens < 0 时按 0 处理，minSizeTokens > sizeTokens 时收敛为 sizeTokens。
func NewMarkdownChunker(source Source, sizeTokens, overlapTokens, minSizeTokens int) *MarkdownChunker {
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
	return &MarkdownChunker{
		profile:       sourceProfileFor(source),
		sizeTokens:    sizeTokens,
		overlapTokens: overlapTokens,
		minSizeTokens: minSizeTokens,
	}
}

// Transform 对每个输入文档执行结构感知切片，返回切片后的 chunk 文档列表。
func (c *MarkdownChunker) Transform(_ context.Context, src []*schema.Document, _ ...document.TransformerOption) ([]*schema.Document, error) {
	var out []*schema.Document
	for _, doc := range src {
		out = append(out, c.chunk(doc)...)
	}
	return out, nil
}

// chunk 将单个文档切为多个 chunk；空文档/纯空白返回空切片。
func (c *MarkdownChunker) chunk(doc *schema.Document) []*schema.Document {
	units := c.parseUnits(doc.Content)
	if len(units) == 0 {
		return nil
	}
	p := blockPlanner{sizeTokens: c.sizeTokens, overlapTokens: c.overlapTokens}
	for _, u := range units {
		switch u.kind {
		case unitHeading:
			// 标题为硬边界：结算当前块并切换标题路径；标题文本不进入块正文（只存在于
			// headingPath），边界两侧不承载接缝复用。首个标题之前的前言过短时由 settleBlocks
			// 并入紧随其后的第一块
			p.flush(false)
			p.path = u.path
			p.seam = false
		case unitCodeBlock, unitTable:
			p.addAtomic(u)
		default:
			p.addUnit(u)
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

// parseUnits 按来源画像解析单元序列：解释 markdown 结构时走行级结构解析，否则整篇按普通段落
// 处理（txt 的 #、|、> 与数字列表都是普通文本）。
func (c *MarkdownChunker) parseUnits(content string) []mdUnit {
	lines := strings.Split(content, "\n")
	if c.profile.explainMarkdown {
		return parseMarkdownUnits(lines)
	}
	return parsePlainUnits(lines)
}

// blockPlanner 按 token 预算把单元结算为块候选：累积片段直到再加一个就超上限为止；结算时记录
// 「被上限切开的接缝」，供下一块复用本块尾部（overlap 只在接缝处生效）。
type blockPlanner struct {
	// sizeTokens 单块 token 上限
	sizeTokens int
	// overlapTokens 接缝复用的 token 上限
	overlapTokens int
	// path 当前标题路径（随单元更新，用于开启新块时取首片归属）
	path string
	// curPath 当前累积块的标题路径：取该块首个片段所属路径，使跨标题边界累积的块可溯源
	curPath string
	// blocks 已结算的块
	blocks []chunkBlock
	// cur 当前累积的片段
	cur []chunkPiece
	// curTokens 当前累积正文的估算 token 数（按片段估算累加，恒不低于精确值）
	curTokens int
	// prev 上一块（接缝复用的来源）
	prev chunkBlock
	// hasPrev 是否已有上一块
	hasPrev bool
	// seam 上一块是否以被上限切开的接缝结束
	seam bool
}

// addUnit 把一个非原子单元切为片段后逐个累积。
func (p *blockPlanner) addUnit(u mdUnit) {
	p.path = u.path
	for _, pc := range textPieces(u.text, u.kind, p.sizeTokens) {
		p.push(pc)
	}
}

// addAtomic 把原子单元（围栏代码块、表格）整体结算为一块：先结算当前缓冲；原子单元不拆分、
// 不参与接缝复用，其后也不复用上一块尾部。
func (p *blockPlanner) addAtomic(u mdUnit) {
	p.flush(false)
	p.path = u.path
	b := chunkBlock{
		pieces: []chunkPiece{{text: u.text}},
		path:   u.path,
		atomic: true,
		tokens: EstimateTokens(u.text),
	}
	p.blocks = append(p.blocks, b)
	p.prev, p.hasPrev, p.seam = b, true, false
}

// push 追加一个片段：放不下时先结算当前块（标记接缝），再以复用前缀开新块后放入该片段。
func (p *blockPlanner) push(pc chunkPiece) {
	if len(p.cur) == 0 {
		p.start(pc)
		return
	}
	// 按片段估算累加得到的和恒不低于整块精确估算（分段单独取整只会更大），故加和未超上限时
	// 追加后的块一定不超上限
	add := EstimateTokens(pc.sep + pc.text)
	if p.curTokens+add <= p.sizeTokens {
		p.cur = append(p.cur, pc)
		p.curTokens += add
		return
	}
	p.flush(true)
	p.start(pc)
}

// start 以片段 pc 开启新块：上一块以接缝结束（被上限切开）时先复用其尾部整句作为前缀。
func (p *blockPlanner) start(pc chunkPiece) {
	// 新块的标题路径取首片所属路径：跨标题边界累积时，块归属由块内第一个片段决定
	p.curPath = p.path
	if prefix := p.seamPrefix(pc); len(prefix) > 0 {
		// 前缀之后的片段沿用自身分隔符（本单元与上一块尾部之间的边界语义不变）
		p.cur = append(prefix, pc)
		p.curTokens = EstimateTokens(piecesText(p.cur))
	} else {
		// 保留片段自身的分隔符：块首片段的分隔符不参与本块的正文拼接，但在块被并入其他块时
		// 用于还原原文的单元边界
		p.cur = []chunkPiece{pc}
		p.curTokens = EstimateTokens(pc.text)
	}
	p.seam = false
}

// seamPrefix 计算接缝复用前缀：取上一块尾部整句（列表、引用为整行），累计不超过 overlapTokens
// 与上一块估算的一半，且加入 pc 后仍不超上限；无可用片段时返回 nil。
func (p *blockPlanner) seamPrefix(pc chunkPiece) []chunkPiece {
	if !p.seam || !p.hasPrev || p.overlapTokens <= 0 {
		return nil
	}
	limit := min(p.overlapTokens, p.prev.tokens/2, p.sizeTokens-EstimateTokens(pc.text))
	if limit <= 0 {
		return nil
	}
	pieces := p.prev.pieces
	start, acc := len(pieces), 0
	for start > 0 {
		cost := EstimateTokens(pieces[start-1].sep + pieces[start-1].text)
		if acc+cost > limit {
			break
		}
		acc += cost
		start--
	}
	prefix := make([]chunkPiece, 0, len(pieces)-start)
	for _, prev := range pieces[start:] {
		prev.overlap = true
		prefix = append(prefix, prev)
	}
	return prefix
}

// flush 结算当前缓冲为一块；cut 表示本块因达到上限被切开，接缝对下一块开放复用。
func (p *blockPlanner) flush(cut bool) {
	if len(p.cur) == 0 {
		return
	}
	b := chunkBlock{
		pieces: p.cur,
		path:   p.curPath,
		tokens: EstimateTokens(piecesText(p.cur)),
	}
	p.blocks = append(p.blocks, b)
	p.prev, p.hasPrev, p.seam = b, true, cut
	p.cur, p.curTokens = nil, 0
}

// newChunkDoc 组装一个 chunk 文档：保留输入 MetaData，补充 chunkIndex/headingPath。
func newChunkDoc(src *schema.Document, index int, headingPath, content string) *schema.Document {
	meta := make(map[string]any, len(src.MetaData)+2)
	maps.Copy(meta, src.MetaData)
	meta["chunkIndex"] = index
	meta["headingPath"] = headingPath
	id := src.ID
	if id != "" {
		id += "#" + strconv.Itoa(index)
	}
	return &schema.Document{ID: id, Content: content, MetaData: meta}
}

// parseMarkdownUnits 行级解析 markdown 为原子单元序列，标题行只更新标题路径不产出单元。
func parseMarkdownUnits(lines []string) []mdUnit {
	var (
		units []mdUnit
		stack []string // 标题路径栈
		level []int    // 与 stack 对应的标题层级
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
			// 标题以硬边界标记产出：chunk 阶段据此结算当前块，标题文本不进入块正文
			units = append(units, mdUnit{kind: unitHeading, text: text, path: path})
			i++
			continue
		}
		if ch, ok := fenceOpener(line); ok {
			text, next := scanFencedBlock(lines, i, ch)
			units = append(units, mdUnit{kind: unitCodeBlock, text: text, path: path})
			i = next
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "|") {
			text, next := scanTable(lines, i)
			units = append(units, mdUnit{kind: unitTable, text: text, path: path})
			i = next
			continue
		}
		if isListMarker(line) {
			text, next := scanList(lines, i)
			units = append(units, mdUnit{kind: unitList, text: text, path: path})
			i = next
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			text, next := scanQuote(lines, i)
			units = append(units, mdUnit{kind: unitQuote, text: text, path: path})
			i = next
			continue
		}
		text, next := scanParagraph(lines, i)
		units = append(units, mdUnit{kind: unitParagraph, text: text, path: path})
		i = next
	}
	return units
}

// parsePlainUnits 把整篇文本按空行切为普通段落单元，不识别任何 markdown 标记（txt 等不解释
// markdown 结构的来源使用），标题路径恒为空。
func parsePlainUnits(lines []string) []mdUnit {
	var (
		units []mdUnit
		buf   []string
	)
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			if len(buf) > 0 {
				units = append(units, mdUnit{kind: unitParagraph, text: strings.Join(buf, "\n")})
				buf = nil
			}
			continue
		}
		buf = append(buf, line)
	}
	if len(buf) > 0 {
		units = append(units, mdUnit{kind: unitParagraph, text: strings.Join(buf, "\n")})
	}
	return units
}

// parseATXHeading 解析 ATX 标题行（#..###### 后跟空格）；不满足时返回 ok=false。
func parseATXHeading(line string) (level int, text string, ok bool) {
	t := strings.TrimLeft(line, " \t")
	if t == "" || t[0] != '#' {
		return 0, "", false
	}
	i := 0
	for i < len(t) && t[i] == '#' {
		i++
	}
	if i > 6 || (i < len(t) && t[i] != ' ') {
		return 0, "", false
	}
	text = strings.TrimRight(strings.TrimSpace(t[i:]), "#")
	return i, strings.TrimSpace(text), true
}

// fenceOpener 判断行是否为围栏代码块开启行，返回围栏字符（` 或 ~）。
func fenceOpener(line string) (byte, bool) {
	t := strings.TrimSpace(line)
	if len(t) < 3 {
		return 0, false
	}
	ch := t[0]
	if ch != '`' && ch != '~' {
		return 0, false
	}
	i := 0
	for i < len(t) && t[i] == ch {
		i++
	}
	if i < 3 {
		return 0, false
	}
	return ch, true
}

// fenceCloser 判断行是否为匹配围栏字符的闭合行。
func fenceCloser(line string, ch byte) bool {
	t := strings.TrimSpace(line)
	if len(t) < 3 {
		return false
	}
	i := 0
	for i < len(t) && t[i] == ch {
		i++
	}
	return i >= 3
}

// scanFencedBlock 从开启行开始收集围栏代码块直至闭合行；未闭合时延伸到文档末尾。
func scanFencedBlock(lines []string, start int, ch byte) (text string, next int) {
	text = lines[start]
	j := start + 1
	for j < len(lines) {
		text += "\n" + lines[j]
		if fenceCloser(lines[j], ch) {
			j++
			break
		}
		j++
	}
	return text, j
}

// scanTable 收集连续以 | 开头的表格行（含分隔行）。
func scanTable(lines []string, start int) (text string, next int) {
	text = lines[start]
	j := start + 1
	for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
		text += "\n" + lines[j]
		j++
	}
	return text, j
}

// isListMarker 判断行是否为列表项（- * + 或 数字. / 数字) 后跟空白）。
func isListMarker(line string) bool {
	t := strings.TrimLeft(line, " \t")
	if len(t) < 2 {
		return false
	}
	switch t[0] {
	case '-', '*', '+':
		return t[1] == ' ' || t[1] == '\t'
	default:
		if t[0] < '0' || t[0] > '9' {
			return false
		}
		i := 0
		for i < len(t) && t[i] >= '0' && t[i] <= '9' {
			i++
		}
		if i > 9 || i >= len(t) || (t[i] != '.' && t[i] != ')') {
			return false
		}
		return i+1 < len(t) && (t[i+1] == ' ' || t[i+1] == '\t')
	}
}

// isIndentedContinuation 判断行是否为列表的缩进续行（以空白开头且非空）。
func isIndentedContinuation(line string) bool {
	return line != "" && (line[0] == ' ' || line[0] == '\t') && strings.TrimSpace(line) != ""
}

// scanList 收集列表块：列表项行 + 缩进续行；空行仅在后续仍为列表项时计入。
func scanList(lines []string, start int) (text string, next int) {
	text = lines[start]
	j := start + 1
	for j < len(lines) {
		l := lines[j]
		if strings.TrimSpace(l) == "" {
			k := j + 1
			for k < len(lines) && strings.TrimSpace(lines[k]) == "" {
				k++
			}
			if k < len(lines) && isListMarker(lines[k]) {
				j = k
				continue
			}
			break
		}
		if isListMarker(l) || isIndentedContinuation(l) {
			text += "\n" + l
			j++
			continue
		}
		break
	}
	return text, j
}

// scanQuote 收集引用块：连续 > 行；空行仅在后续仍为引用行时计入。
func scanQuote(lines []string, start int) (text string, next int) {
	text = lines[start]
	j := start + 1
	for j < len(lines) {
		t := strings.TrimSpace(lines[j])
		if strings.HasPrefix(t, ">") {
			text += "\n" + lines[j]
			j++
			continue
		}
		if t == "" {
			k := j + 1
			for k < len(lines) && strings.TrimSpace(lines[k]) == "" {
				k++
			}
			if k < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[k]), ">") {
				j = k
				continue
			}
		}
		break
	}
	return text, j
}

// scanParagraph 收集普通段落：连续非空且非结构起始行。
func scanParagraph(lines []string, start int) (text string, next int) {
	text = lines[start]
	j := start + 1
	for j < len(lines) && !isStructureStart(lines[j]) {
		text += "\n" + lines[j]
		j++
	}
	return text, j
}

// isStructureStart 判断行是否为结构起始行（空行/标题/围栏/表格/列表/引用）。
func isStructureStart(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return true
	}
	if _, _, ok := parseATXHeading(line); ok {
		return true
	}
	if _, ok := fenceOpener(line); ok {
		return true
	}
	if strings.HasPrefix(t, "|") {
		return true
	}
	if isListMarker(line) {
		return true
	}
	return strings.HasPrefix(t, ">")
}

// pushHeading 更新标题路径栈：弹出层级不低于当前标题的栈顶，再压入当前标题。
func pushHeading(stack []string, levels []int, level int, text string) ([]string, []int) {
	for len(levels) > 0 && levels[len(levels)-1] >= level {
		levels = levels[:len(levels)-1]
		stack = stack[:len(stack)-1]
	}
	return append(stack, text), append(levels, level)
}

// ChunkUnitKind 是分块正文中识别出的结构单元类型（chunkUnitKind 枚举类的取值类型）。
type ChunkUnitKind string

// 分块结构单元类型常量。
const (
	// ChunkUnitParagraph 普通段落
	ChunkUnitParagraph ChunkUnitKind = "paragraph"
	// ChunkUnitCode 围栏代码块（原子单元，超长也不切分）
	ChunkUnitCode ChunkUnitKind = "code"
	// ChunkUnitTable 表格块（原子单元，超长也不切分）
	ChunkUnitTable ChunkUnitKind = "table"
	// ChunkUnitList 列表块
	ChunkUnitList ChunkUnitKind = "list"
	// ChunkUnitQuote 引用块
	ChunkUnitQuote ChunkUnitKind = "quote"
)

// chunkUnitKindValues 是 chunkUnitKind 枚举类的取值空间，声明顺序即枚举类条目顺序与展示顺序。
var chunkUnitKindValues = []ChunkUnitKind{
	ChunkUnitParagraph, ChunkUnitCode, ChunkUnitTable, ChunkUnitList, ChunkUnitQuote,
}

// mdUnitKindToChunkUnitKind 把行级解析得到的内部单元类型映射为对外的结构单元类型；标题单元
// 返回 ok=false（标题为硬边界，只存在于 headingPath，绝不进入分块正文）。
func mdUnitKindToChunkUnitKind(kind mdUnitKind) (ChunkUnitKind, bool) {
	switch kind {
	case unitParagraph:
		return ChunkUnitParagraph, true
	case unitCodeBlock:
		return ChunkUnitCode, true
	case unitTable:
		return ChunkUnitTable, true
	case unitList:
		return ChunkUnitList, true
	case unitQuote:
		return ChunkUnitQuote, true
	default:
		return "", false
	}
}

// DescribeChunk 复用本包的行级 markdown 解析识别分块正文包含的结构单元类型：去重后按
// chunkUnitKindValues 的声明顺序稳定返回；无单元时返回空切片（而非 nil）。识别只针对正文，
// 标题单元不参与（见 mdUnitKindToChunkUnitKind）。
func DescribeChunk(content string) []ChunkUnitKind {
	units := parseMarkdownUnits(strings.Split(content, "\n"))
	found := make(map[ChunkUnitKind]struct{}, len(chunkUnitKindValues))
	for _, u := range units {
		if kind, ok := mdUnitKindToChunkUnitKind(u.kind); ok {
			found[kind] = struct{}{}
		}
	}
	out := make([]ChunkUnitKind, 0, len(found))
	for _, kind := range chunkUnitKindValues {
		if _, ok := found[kind]; ok {
			out = append(out, kind)
		}
	}
	return out
}
