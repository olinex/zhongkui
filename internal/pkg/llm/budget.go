package llm

import (
	// 标准库
	"strings"
	"unicode/utf8"
)

// sentenceTerminators 是句末标点集合：命中即在该标点（连同其后连续的句末标点与右引号、右括号）
// 之后切句。
const sentenceTerminators = "。！？；…!?;"

// closingPunctuationRunes 是句末标点之后需要并入同一句的右引号与右括号。
const closingPunctuationRunes = "”’」』）)》】〉\"'"

// chunkPiece 是预算结算的最小片段：段落按句末标点切出的句子（句子之间直接相连），或列表、
// 引用的整行（行之间以换行相连）。片段是「不可再按预算切开」的单位，只有一个句子或一行本身
// 仍超预算时才按 token 预算兜底硬切。
type chunkPiece struct {
	// sep 与前一片段拼接时使用的分隔符（块首片段的分隔符不生效）
	sep string
	// text 片段正文
	text string
	// overlap 是否为复用上一块尾部的片段（并入其他块时应丢弃，避免同一段正文在块内重复）
	overlap bool
}

// chunkBlock 是预算结算出的一块候选：正文片段序列 + 归属标题路径 + 原子标记。
type chunkBlock struct {
	// pieces 组成块正文的片段序列，按序拼接即正文
	pieces []chunkPiece
	// path 块所属标题路径（不解释 markdown 结构的来源恒为空）
	path string
	// atomic 是否为原子单元（围栏代码块、表格）整体成块
	atomic bool
	// tokens 块正文的估算 token 数（按 EstimateTokens 精确计量）
	tokens int
}

// text 返回块正文。
func (b chunkBlock) text() string {
	return piecesText(b.pieces)
}

// piecesText 拼接片段序列为块正文：首片段不带分隔符，其余片段各前置自己的分隔符。
func piecesText(pieces []chunkPiece) string {
	var sb strings.Builder
	for i, pc := range pieces {
		if i > 0 {
			sb.WriteString(pc.sep)
		}
		sb.WriteString(pc.text)
	}
	return sb.String()
}

// textPieces 把非原子单元切为片段序列：段落按句末标点切句（句间直接相连），列表与引用按行切分
// （行间以换行相连）；单个句子或单行仍超预算时按 CutByTokenBudget 兜底硬切。单元首片段的分隔符
// 取空行，用于与块内前一个单元分隔。
func textPieces(text string, kind mdUnitKind, budget int) []chunkPiece {
	var (
		parts []string
		sep   string
	)
	switch kind {
	case unitList, unitQuote:
		parts = strings.Split(text, "\n")
		sep = "\n"
	default:
		parts = splitSentences(text)
	}
	out := make([]chunkPiece, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		pieceSep := sep
		if len(out) == 0 {
			pieceSep = "\n\n"
		}
		if EstimateTokens(part) > budget {
			// 单句或单行仍超预算：按预算兜底硬切，切点落在 rune 边界
			for i, sub := range splitByTokenBudget(part, budget) {
				s := pieceSep
				if i > 0 {
					s = ""
				}
				out = append(out, chunkPiece{sep: s, text: sub})
			}
			continue
		}
		out = append(out, chunkPiece{sep: pieceSep, text: part})
	}
	return out
}

// splitSentences 按句末标点把段落切为句子，片段按序直接拼接即还原原文。句末标点为
// sentenceTerminators 中的字符（连同其后连续的句末标点与右引号、右括号归入同一句），英文句点
// 仅在后面紧跟空白时才算句末（避免切开 3.14、file.md 这类内部点号）；句末标点之后紧跟的空格与
// 制表符归入前一句，使下一句不以空白开头。
func splitSentences(text string) []string {
	var (
		out   []string
		start int
	)
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isSentenceEnd(text, i, r) {
			i += size
			continue
		}
		j := i + size
		for j < len(text) {
			next, nextSize := utf8.DecodeRuneInString(text[j:])
			if !isSentenceEndMark(next) && !strings.ContainsRune(closingPunctuationRunes, next) {
				break
			}
			j += nextSize
		}
		for j < len(text) && (text[j] == ' ' || text[j] == '\t') {
			j++
		}
		out = append(out, text[start:j])
		start, i = j, j
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// isSentenceEndMark 报告 rune 是否为句末标点。
func isSentenceEndMark(r rune) bool {
	return strings.ContainsRune(sentenceTerminators, r)
}

// isSentenceEnd 报告 text 中第 i 个字节起始的 rune 是否为句子结束位置：句末标点，或后接空白的
// 英文句点。
func isSentenceEnd(text string, i int, r rune) bool {
	if isSentenceEndMark(r) {
		return true
	}
	if r != '.' || i+1 >= len(text) {
		return false
	}
	switch text[i+1] {
	case ' ', '\t', '\n', '\r':
		return true
	}
	return false
}

// splitByTokenBudget 按 token 预算把文本硬切为不超预算的片段序列，切点落在 rune 边界，片段按序
// 直接拼接即还原原文；预算非正时整段返回，避免调用方无法前进。
func splitByTokenBudget(text string, budget int) []string {
	var out []string
	for text != "" {
		head, tail := CutByTokenBudget(text, budget)
		if head == "" {
			return append(out, tail)
		}
		out = append(out, head)
		text = tail
	}
	return out
}

// settleBlocks 对结算出的块序列执行尾部余量均衡、过短块合并与过短前言的后向合并：尾块估算低于
// 下限时先从上一块末尾移入整句（列表、引用为整行）使尾块达到下限；仍不足下限或标题路径已切换时
// 并入上一块（沿用上一块的标题路径，该块允许略超上限），不产生碎片块。文档首块（首个标题之前的
// 前言，标题路径为空）过短时由 absorbPreface 并入后一块；文档只有该块时原样保留。原子单元既不
// 拆分也不吸收其他正文。
func settleBlocks(blocks []chunkBlock, minTokens, sizeTokens int) []chunkBlock {
	out := make([]chunkBlock, 0, len(blocks))
	for _, b := range blocks {
		if len(out) == 0 || b.atomic || b.tokens >= minTokens {
			out = append(out, b)
			continue
		}
		prev := &out[len(out)-1]
		if prev.atomic {
			out = append(out, b)
			continue
		}
		if prev.path == b.path {
			balanceTail(prev, &b, minTokens, sizeTokens)
		}
		if b.tokens >= minTokens {
			out = append(out, b)
			continue
		}
		mergeBlock(prev, b)
	}
	return absorbPreface(out, minTokens, sizeTokens)
}

// absorbPreface 把文档开头过短的前言并入紧随其后的第一块：前言指文档首个标题之前、标题路径为空
// 的块，估算不足下限且文档中还存在后续非原子块时，其正文按原顺序并入后一块（沿用后一块的标题
// 路径），并入后超出预算的部分再按预算均分重排，因此既不留下碎片块、也不丢正文；文档只有前言且
// 不足下限时原样保留。
func absorbPreface(blocks []chunkBlock, minTokens, sizeTokens int) []chunkBlock {
	if len(blocks) < 2 {
		return blocks
	}
	first, next := blocks[0], blocks[1]
	if first.atomic || next.atomic || first.path != "" || first.tokens >= minTokens {
		return blocks
	}
	merged := make([]chunkPiece, 0, len(first.pieces)+len(next.pieces))
	merged = append(merged, first.pieces...)
	// 后一块前导的复用片段来自上一块尾部，并入时丢弃以免同一段正文在块内重复
	merged = append(merged, trimOverlap(next.pieces)...)
	return append(reflowPieces(merged, next.path, minTokens, sizeTokens), blocks[2:]...)
}

// reflowPieces 把片段序列按预算重新结算为块：总量不超上限时合成一块；否则按「块数尽量少、各块
// 尽量均分」结算，使各块尽量落在 [minTokens, sizeTokens]。片段顺序与分隔符原样保留，拼接即还原
// 并入前的正文；片段放不进当前块而又单句超长时按句界拆开补齐，尾块仍不足下限时并入上一块（该块
// 允许略超上限），不留下碎片块。
func reflowPieces(pieces []chunkPiece, path string, minTokens, sizeTokens int) []chunkBlock {
	total := EstimateTokens(piecesText(pieces))
	if total <= sizeTokens {
		return []chunkBlock{newChunkBlock(pieces, path)}
	}
	count := (total + sizeTokens - 1) / sizeTokens
	target := total / count
	out := make([]chunkBlock, 0, count)
	cur := make([]chunkPiece, 0, len(pieces))
	acc := 0
	flush := func() {
		out = append(out, newChunkBlock(cur, path))
		cur, acc = make([]chunkPiece, 0, len(pieces)), 0
	}
	for _, pc := range pieces {
		if len(cur) > 0 {
			cost := piecesCost(cur, pc)
			switch {
			case len(out) >= count-1:
				// 已到最后一块：只在放不下时结算，其余全部累积
				if acc+cost > sizeTokens {
					flush()
				}
			case acc >= target:
				// 已达到均分目标：结算当前块
				flush()
			case acc+cost <= sizeTokens:
				// 尚未达到目标但放得下：继续累积
			default:
				// 尚未达到目标又放不下：按句界拆出能补齐目标的整句，其余顺延到下一块
				head, tail := fillRemainder(pc, target-acc)
				if len(head) == 0 {
					flush()
					break
				}
				cur = append(cur, head...)
				acc = EstimateTokens(piecesText(cur))
				flush()
				pc = tail
			}
		}
		if pc.text == "" {
			continue
		}
		cost := piecesCost(cur, pc)
		cur = append(cur, pc)
		acc += cost
	}
	if len(cur) > 0 {
		flush()
	}
	if last := len(out) - 1; last > 0 && out[last].tokens < minTokens {
		tail := out[last]
		prev := &out[last-1]
		mergeBlock(prev, tail)
		out = out[:last]
	}
	return out
}

// newChunkBlock 由片段序列构造块候选，正文估算按拼接结果精确计算。
func newChunkBlock(pieces []chunkPiece, path string) chunkBlock {
	return chunkBlock{pieces: pieces, path: path, tokens: EstimateTokens(piecesText(pieces))}
}

// piecesCost 返回在已有片段序列后追加 pc 时的 token 增量：块首片段不计分隔符。
func piecesCost(cur []chunkPiece, pc chunkPiece) int {
	if len(cur) == 0 {
		return EstimateTokens(pc.text)
	}
	return EstimateTokens(pc.sep + pc.text)
}

// fillRemainder 在句界上把片段拆成「能放进 budget 预算的整句」（head）与「剩余部分」（tail）：
// 句界拆分保持正文与标点完整，head 的首片段沿用原片段分隔符，tail 至少保留一句。预算容不下任何
// 整句或片段只有一句时返回空 head，由调用方整体结算。
func fillRemainder(pc chunkPiece, budget int) (head []chunkPiece, tail chunkPiece) {
	sentences := splitSentences(pc.text)
	if len(sentences) <= 1 || budget <= 0 {
		return nil, pc
	}
	used, n := 0, 0
	for i := 0; i < len(sentences)-1; i++ {
		cost := EstimateTokens(sentences[i])
		if i == 0 {
			cost = EstimateTokens(pc.sep + sentences[i])
		}
		if used+cost > budget {
			break
		}
		used += cost
		n++
	}
	if n == 0 {
		return nil, pc
	}
	head = make([]chunkPiece, 0, n)
	for i := 0; i < n; i++ {
		sep := ""
		if i == 0 {
			sep = pc.sep
		}
		head = append(head, chunkPiece{sep: sep, text: sentences[i], overlap: pc.overlap})
	}
	return head, chunkPiece{text: strings.Join(sentences[n:], "")}
}

// balanceTail 从 prev 末尾移入整句（列表、引用为整行）到 next，直到 next 达到下限或 prev 只剩
// 一个片段；移入会让 next 超过上限时停止，交由合并处理。next 前导的复用片段先被丢弃，避免同一段
// 正文在块内重复。
func balanceTail(prev, next *chunkBlock, minTokens, sizeTokens int) {
	next.pieces = trimOverlap(next.pieces)
	next.tokens = EstimateTokens(piecesText(next.pieces))
	for next.tokens < minTokens && len(prev.pieces) > 1 {
		moved := prev.pieces[len(prev.pieces)-1]
		moved.overlap = false
		candidate := append([]chunkPiece{moved}, next.pieces...)
		tokens := EstimateTokens(piecesText(candidate))
		if tokens > sizeTokens {
			break
		}
		next.pieces, next.tokens = candidate, tokens
		prev.pieces = prev.pieces[:len(prev.pieces)-1]
		prev.tokens = EstimateTokens(piecesText(prev.pieces))
	}
}

// mergeBlock 把 next 并入 prev：沿用 prev 的标题路径，丢弃 next 复用的前导片段（正文已在 prev
// 尾部），其余片段以空行分隔追加。合并后的块允许略超上限。
func mergeBlock(prev *chunkBlock, next chunkBlock) {
	for i, pc := range trimOverlap(next.pieces) {
		if i == 0 {
			pc.sep = "\n\n"
		}
		prev.pieces = append(prev.pieces, pc)
	}
	prev.tokens = EstimateTokens(piecesText(prev.pieces))
}

// trimOverlap 去掉片段序列开头的复用片段（来自上一块尾部，已在上一块正文里）。
func trimOverlap(pieces []chunkPiece) []chunkPiece {
	i := 0
	for i < len(pieces) && pieces[i].overlap {
		i++
	}
	return pieces[i:]
}
