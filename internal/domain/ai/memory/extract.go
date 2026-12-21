// 本文件声明长期记忆抽取的结果载荷：抽取条目 ExtractedMemory 与模型返回的解析载荷，以及容错解析
// ParseExtractedMemories（剥代码围栏、接受对象与裸数组两种形状、按上限截断）。抽取的提示词模板见
// prompt.go，写入的去重与合并见 write.go。

package memory

import (
	"encoding/json"
	"strings"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// ExtractedMemory 是压缩时模型抽取的一条长期记忆（JSON 形状）。
type ExtractedMemory struct {
	// Kind 记忆类别（可缺失，缺省 fact），取值来自枚举类 memoryKind
	Kind models.MemoryKind `json:"kind"`
	// Title 记忆标题（可缺失）
	Title string `json:"title"`
	// Content 记忆正文
	Content string `json:"content"`
}

// extractionPayload 是抽取结果的 JSON 形状：{"memories":[{"kind","title","content"}]}。
type extractionPayload struct {
	Memories []ExtractedMemory `json:"memories"`
}

// ParseExtractedMemories 容错解析抽取结果：先去掉 ```json 代码围栏，再按 {"memories":[...]} 解析，
// 失败时退回裸数组解析；条数超过 max（max>0 时）则截断。空白响应返回英文错误。
func ParseExtractedMemories(content string, max int) ([]ExtractedMemory, error) {
	trimmed := validator.StripJSONFence(content)
	if strings.TrimSpace(trimmed) == "" {
		return nil, errors.New("memory: extraction response is empty")
	}
	var payload extractionPayload
	var items []ExtractedMemory
	if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
		items = payload.Memories
	} else if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil, errors.Newf("memory: cannot parse the extraction response as a memory list: %q", contract.TruncateText(trimmed, 200))
	}
	if max > 0 && len(items) > max {
		items = items[:max]
	}
	return items, nil
}
