// 本文件提供带用量的向量化封装：embedder 支持用量时一并返回 token 统计，否则回退为零用量。
package llmaccess

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// EmbedStringsWithUsage 向量化文本并尽力取回 token 用量：emb 实现 UsageEmbedder 时调用其带用量
// 的方法并把 embedding.TokenUsage 转为 contract.EmbedUsage；否则回退 EmbedStrings 并返回零值
// contract.EmbedUsage。错误一律经 errors.WithStack 包装。
func EmbedStringsWithUsage(ctx context.Context, emb Embedder, texts []string) ([][]float64, contract.EmbedUsage, error) {
	if withUsage, ok := emb.(UsageEmbedder); ok {
		vectors, usage, err := withUsage.EmbedStringsWithUsage(ctx, texts)
		if err != nil {
			return nil, contract.EmbedUsage{}, errors.WithStack(err)
		}
		return vectors, contract.EmbedUsage{
			PromptTokens:     usage.PromptTokens,
			CompletionTokens: usage.CompletionTokens,
			TotalTokens:      usage.TotalTokens,
		}, nil
	}
	vectors, err := emb.EmbedStrings(ctx, texts)
	if err != nil {
		return nil, contract.EmbedUsage{}, errors.WithStack(err)
	}
	return vectors, contract.EmbedUsage{}, nil
}
