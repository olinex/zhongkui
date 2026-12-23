// 本文件实现检索结果 small-to-big 展开的辅助：收集命中结果的去重文档 ID，并把整篇正文合并回分块
// 结果，整篇展开的总量受一次检索的展开预算约束。
package knowledge

import (
	"strconv"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
)

// resultDocumentIDs 提取检索结果中的去重文档 ID（保持首次出现顺序），非数字 ID 直接跳过。
func resultDocumentIDs(results []*retrieval.RetrievalResult) []uint {
	ids := make([]uint, 0, len(results))
	seen := make(map[uint]struct{}, len(results))
	for _, res := range results {
		if res == nil {
			continue
		}
		id, err := strconv.ParseUint(res.DocumentID, 10, 64)
		if err != nil || id == 0 {
			continue
		}
		if _, dup := seen[uint(id)]; dup {
			continue
		}
		seen[uint(id)] = struct{}{}
		ids = append(ids, uint(id))
	}
	return ids
}

// mergeExpandedResults 以整篇文档文本合并检索结果（纯函数，便于单测）：按原顺序遍历，同文档
// 仅保留首条命中，其内容替换为整篇全文并标记 Complete，同文档其余命中删除；整篇展开的总量受
// limitBytes 约束——单篇超限、或展开后累计超过 limitBytes 的文档一律降级保持原分块结果
// （绝不截断整篇），使一次检索注入模型的整篇内容有确定上界（limitBytes 是「一次检索的展开
// 预算」而非「单篇上限」）；fullTexts 未覆盖的文档原样保留。
func mergeExpandedResults(results []*retrieval.RetrievalResult, fullTexts map[uint]string, limitBytes int) []*retrieval.RetrievalResult {
	if len(results) == 0 || len(fullTexts) == 0 || limitBytes <= 0 {
		return results
	}
	out := make([]*retrieval.RetrievalResult, 0, len(results))
	emitted := make(map[uint]bool, len(fullTexts))
	expanded := 0
	for _, res := range results {
		if res == nil {
			continue
		}
		id, err := strconv.ParseUint(res.DocumentID, 10, 64)
		full, ok := fullTexts[uint(id)]
		if err != nil || !ok {
			out = append(out, res)
			continue
		}
		// 该文档已经展开过：同文档其余命中直接丢弃（内容已由整篇覆盖），不可再作为分块重复返回
		if emitted[uint(id)] {
			continue
		}
		size := len(full)
		if size > limitBytes || expanded+size > limitBytes {
			out = append(out, res)
			continue
		}
		emitted[uint(id)] = true
		expanded += size
		clone := *res
		clone.Content = full
		clone.Complete = true
		out = append(out, &clone)
	}
	return out
}
