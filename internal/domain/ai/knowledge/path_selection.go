// 本文件实现「路内选择集合」与「融合并集」的纯计算：CAR 前移到每一路之后，用各路入选的
// 分块引用集合在融合结果上取并集，作为 LLM 精排输入的宽度（替代固定 2×TopK）。
package knowledge

import "zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"

// chunkRef 是分块引用键（文档 ID + 块序号），与融合去重使用的 chunkKey 口径一致：
// 同一分块在两路各出现一次时视为同一个引用，并集只计一次。
type chunkRef struct {
	// docID 文档 ID（字符串形式）
	docID string
	// index 分块在文档内的序号
	index int
}

// pathSelection 记录某一路 CAR 的入选项引用集合；空集合（nil）表示该路未启用或没有命中。
type pathSelection map[chunkRef]struct{}

// refOf 提取检索结果的分块引用键；nil 结果返回零值键（调用方不应传入 nil）。
func refOf(hit *retrieval.RetrievalResult) chunkRef {
	return chunkRef{docID: hit.DocumentID, index: hit.ChunkIndex}
}

// selectionOf 取某一路（已按相关度降序）前 limit 条的引用集合：limit 非正数或没有命中时返回
// 空集合。该路条数由路内 CAR 决定（见 Retriever.pathTopK），本函数只做截取与建键。
func selectionOf(hits []*retrieval.RetrievalResult, limit int) pathSelection {
	if limit <= 0 || len(hits) == 0 {
		return nil
	}
	out := make(pathSelection, min(limit, len(hits)))
	for i, hit := range hits {
		if i >= limit {
			break
		}
		if hit == nil {
			continue
		}
		out[refOf(hit)] = struct{}{}
	}
	return out
}

// unionOf 按 cands 原顺序（融合序）返回属于任一集合的命中：无集合或 cands 为空时返回 nil。
// 集合为空不影响结果；同一分块在多个集合中出现只保留一次（cands 本身已按引用去重）。
func unionOf(cands []*retrieval.RetrievalResult, sels ...pathSelection) []*retrieval.RetrievalResult {
	if len(cands) == 0 || len(sels) == 0 {
		return nil
	}
	union := make(pathSelection)
	for _, sel := range sels {
		for ref := range sel {
			union[ref] = struct{}{}
		}
	}
	if len(union) == 0 {
		return nil
	}
	out := make([]*retrieval.RetrievalResult, 0, min(len(union), len(cands)))
	for _, cand := range cands {
		if cand == nil {
			continue
		}
		if _, ok := union[refOf(cand)]; ok {
			out = append(out, cand)
		}
	}
	return out
}
