// 本文件声明基准数据集的三档规模（small / medium / large）与确定性裁剪逻辑：文档按 ID
// 升序取前缀，查询按「qrels 与已选文档有交集」过滤后再按 ID 升序取前缀，保证同一数据集与
// 档位每次得到完全相同的子集，使跨轮次基准结果可比。

package ragbench

import (
	"sort"
	"strings"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/ragquality"
)

// Scale 是基准数据集规模档位的取值类型。
type Scale string

// 数据集规模档位取值。
const (
	// ScaleSmall 小规模：快速冒烟与本地联调。
	ScaleSmall Scale = "small"
	// ScaleMedium 中规模：覆盖足够文档与查询的常规基准。
	ScaleMedium Scale = "medium"
	// ScaleLarge 大规模：使用数据集全量语料与查询。
	ScaleLarge Scale = "large"
)

// scaleValues 是档位取值空间的唯一声明，声明顺序即错误提示中的顺序。
var scaleValues = []Scale{ScaleSmall, ScaleMedium, ScaleLarge}

// ParseScale 把命令行字符串解析为档位：空值按 medium，其余必须是三档之一。
func ParseScale(raw string) (Scale, error) {
	value := Scale(strings.ToLower(strings.TrimSpace(raw)))
	if value == "" {
		return ScaleMedium, nil
	}
	for _, candidate := range scaleValues {
		if value == candidate {
			return value, nil
		}
	}
	return "", errors.Newf("ragbench: unknown scale %q (valid: small, medium, large)", raw)
}

// Caps 是单个档位的文档数与查询数上限，0 表示不限。
type Caps struct {
	// Docs 文档数上限
	Docs int
	// Queries 查询数上限
	Queries int
}

// CapsOf 返回档位对应的裁剪上限：small 100 文档 / 50 查询，medium 1000 / 200，
// large 全量（两者均为 0）。
func CapsOf(scale Scale) Caps {
	switch scale {
	case ScaleSmall:
		return Caps{Docs: 100, Queries: 50}
	case ScaleMedium:
		return Caps{Docs: 1000, Queries: 200}
	default:
		return Caps{}
	}
}

// SubsetStats 记录裁剪前后的规模，供报告与终端输出。
type SubsetStats struct {
	// TotalDocs 数据集文档总数
	TotalDocs int
	// UsedDocs 实际参与基准的文档数
	UsedDocs int
	// TotalQueries 数据集查询总数
	TotalQueries int
	// UsedQueries 实际参与基准的查询数
	UsedQueries int
}

// Subset 按档位裁剪数据集：文档按 ID 升序取前缀；查询保留「qrels 与已选文档有交集」的条目、
// 把 DocIDs 收敛为交集，再按 ID 升序取前缀；BEIR 形态的 Qrels 同步收敛到已选文档。
// 裁剪后没有文档或没有可评估查询时返回错误（该档位无法产生有意义的指标）。
func Subset(ds ragquality.Dataset, scale Scale) (ragquality.Dataset, SubsetStats, error) {
	caps := CapsOf(scale)
	docs := make([]ragquality.Document, len(ds.Documents))
	copy(docs, ds.Documents)
	sort.Slice(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	if caps.Docs > 0 && len(docs) > caps.Docs {
		docs = docs[:caps.Docs]
	}
	selected := make(map[string]bool, len(docs))
	for _, doc := range docs {
		selected[doc.ID] = true
	}

	queries := make([]ragquality.Query, 0, len(ds.Queries))
	for _, query := range ds.Queries {
		relevant := make([]string, 0, len(query.DocIDs))
		for _, id := range query.DocIDs {
			if selected[id] {
				relevant = append(relevant, id)
			}
		}
		if len(relevant) == 0 {
			continue
		}
		query.DocIDs = relevant
		queries = append(queries, query)
	}
	sort.Slice(queries, func(i, j int) bool { return queries[i].ID < queries[j].ID })
	if caps.Queries > 0 && len(queries) > caps.Queries {
		queries = queries[:caps.Queries]
	}

	stats := SubsetStats{
		TotalDocs:    len(ds.Documents),
		UsedDocs:     len(docs),
		TotalQueries: len(ds.Queries),
		UsedQueries:  len(queries),
	}
	if len(docs) == 0 {
		return ragquality.Dataset{}, stats, errors.New("ragbench: the selected scale contains no document")
	}
	if len(queries) == 0 {
		return ragquality.Dataset{}, stats, errors.New("ragbench: the selected scale contains no query with a relevant document")
	}

	qrels := make(map[string]map[string]int, len(queries))
	if ds.External {
		for _, query := range queries {
			scores := ds.Qrels[query.ID]
			if len(scores) == 0 {
				continue
			}
			kept := make(map[string]int, len(query.DocIDs))
			for _, id := range query.DocIDs {
				if score, ok := scores[id]; ok {
					kept[id] = score
				}
			}
			qrels[query.ID] = kept
		}
	}
	return ragquality.Dataset{
		Documents: docs,
		Queries:   queries,
		Qrels:     qrels,
		External:  ds.External,
	}, stats, nil
}
