// 本文件实现基准报告文件的识别与读取：按顶层键区分端到端、基准臂、切片与抓包四类报告，
// 未知结构以「文件名 + 实际顶层键」报错，避免把内容不符的 JSON 静默渲染成空报告。
package report

import (
	// 标准库
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	capturebench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/chunking"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// Kind 是基准报告的种类。
type Kind string

// 报告种类取值。
const (
	// KindRAGE2E RAG 端到端评测报告
	KindRAGE2E Kind = "rag-e2e"
	// KindRAGArms RAG 基准臂评测报告
	KindRAGArms Kind = "rag-arms"
	// KindChunking 切片基准报告（离线或在线）
	KindChunking Kind = "chunking"
	// KindCapture 抓包基准报告
	KindCapture Kind = "capture"
)

// Source 是一条输入报告文件与它的种类。
type Source struct {
	// Path 输入文件路径（原样保留，用于展示）
	Path string
	// Kind 识别出的报告种类
	Kind Kind
}

// Load 读取并聚合全部输入文件：同一路径只读取一次，各自按顶层键识别种类，返回按输入顺序排列的
// 来源与分类后的报告。任一文件不可读、结构非法或无法识别时返回带文件名与原因的错误。
func Load(paths []string) (Document, error) {
	doc := Document{GeneratedAt: time.Now(), Sources: make([]Source, 0, len(paths))}
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		key := path
		if abs, err := filepath.Abs(path); err == nil {
			key = abs
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		data, err := os.ReadFile(path)
		if err != nil {
			return Document{}, errors.Wrapf(err, "report: read benchmark report %s", path)
		}
		kind, err := detect(path, data)
		if err != nil {
			return Document{}, err
		}
		switch kind {
		case KindRAGE2E:
			var item rag.Report
			if err := json.Unmarshal(data, &item); err != nil {
				return Document{}, errors.Wrapf(err, "report: parse RAG e2e report %s", path)
			}
			doc.RAG = append(doc.RAG, item)
			doc.ragPaths = append(doc.ragPaths, filepath.Base(path))
		case KindRAGArms:
			var item rag.ArmReport
			if err := json.Unmarshal(data, &item); err != nil {
				return Document{}, errors.Wrapf(err, "report: parse RAG arms report %s", path)
			}
			doc.Arms = append(doc.Arms, item)
			doc.armPaths = append(doc.armPaths, filepath.Base(path))
		case KindChunking:
			var item chunking.Report
			if err := json.Unmarshal(data, &item); err != nil {
				return Document{}, errors.Wrapf(err, "report: parse chunking report %s", path)
			}
			doc.Chunking = append(doc.Chunking, item)
			doc.chunkingPaths = append(doc.chunkingPaths, filepath.Base(path))
		case KindCapture:
			var item capturebench.Report
			if err := json.Unmarshal(data, &item); err != nil {
				return Document{}, errors.Wrapf(err, "report: parse capture report %s", path)
			}
			doc.Capture = append(doc.Capture, item)
			doc.capturePaths = append(doc.capturePaths, filepath.Base(path))
		}
		doc.Sources = append(doc.Sources, Source{Path: path, Kind: kind})
	}
	if len(doc.Sources) == 0 {
		return Document{}, errors.New("report: no benchmark report input")
	}
	doc.Stages = buildStages(doc)
	doc.Anomalies = collectAnomalies(doc)
	doc.GateSummary = summarizeGates(doc)
	return doc, nil
}

// detect 按顶层键识别报告种类：四类报告的顶层字段互不重叠（臂报告必有 dimension 与 arms，
// 切片报告必有 offline 或 online，抓包报告必有 platform 与 outcomes，端到端报告必有 profile 与
// index），因此无需额外声明类型。
func detect(path string, data []byte) (Kind, error) {
	var probe struct {
		Dimension json.RawMessage `json:"dimension"`
		Arms      json.RawMessage `json:"arms"`
		Offline   json.RawMessage `json:"offline"`
		Online    json.RawMessage `json:"online"`
		Platform  json.RawMessage `json:"platform"`
		Outcomes  json.RawMessage `json:"outcomes"`
		Profile   json.RawMessage `json:"profile"`
		Index     json.RawMessage `json:"index"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return "", errors.Wrapf(err, "report: parse benchmark report %s", path)
	}
	switch {
	case len(probe.Dimension) > 0 && len(probe.Arms) > 0:
		return KindRAGArms, nil
	case len(probe.Offline) > 0 || len(probe.Online) > 0:
		return KindChunking, nil
	case len(probe.Platform) > 0 && len(probe.Outcomes) > 0:
		return KindCapture, nil
	case len(probe.Profile) > 0 && len(probe.Index) > 0:
		return KindRAGE2E, nil
	default:
		return "", errors.Newf("report: unrecognized benchmark report %s (top-level keys: %s)",
			path, strings.Join(topLevelKeys(data), ", "))
	}
}

// topLevelKeys 返回 JSON 对象的顶层键（升序）：用于把无法识别的文件诊断到具体结构。
func topLevelKeys(data []byte) []string {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || len(raw) == 0 {
		return []string{"<none>"}
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
