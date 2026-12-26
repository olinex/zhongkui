// 本文件提供按档位取对话客户端与流式执行的助手：解析失败一律返回英文错误，绝不静默切换档位。

package llmaccess

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// FlashChat 按 flash 档位解析对话客户端：resolver 缺失、档位未绑定或解析失败均返回英文错误，
// 绝不静默切换到其他档位。供严格使用低档位的辅助任务（记忆抽取、检索重排等）复用。
func FlashChat(resolver ChatResolver) (model.BaseChatModel, error) {
	if resolver == nil {
		return nil, errors.New("ai: nil chat resolver")
	}
	chat, err := resolver(models.SlotFlash)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if chat == nil {
		return nil, errors.Newf("ai: no chat model resolved for slot %q", models.SlotFlash)
	}
	return chat, nil
}

// FlashOrFallbackChat 优先按 flash 档位解析对话客户端，失败时回退到本次运行档位；两者都失败返回
// 英文错误。供审核评估、推荐下一步等「优先低成本、允许使用运行档位」的辅助任务复用。
func FlashOrFallbackChat(resolver ChatResolver, runSlot models.Slot) (model.BaseChatModel, error) {
	if resolver == nil {
		return nil, errors.New("ai: nil chat resolver")
	}
	if chat, err := resolver(models.SlotFlash); err == nil && chat != nil {
		return chat, nil
	}
	if chat, err := resolver(runSlot); err == nil && chat != nil {
		return chat, nil
	}
	return nil, errors.Newf("ai: no chat model resolved for slot %q", runSlot)
}

// StreamChat 以流式方式执行一次对话：逐块累积正文，把每个非空正文增量交给 onDelta（可空），
// 并返回完整正文、末帧携带的 token 用量（供应商未返回时为 nil）与本次调用耗时。opts 为本次
// 请求的模型选项（如关闭思考）；onDelta 返回错误（如客户端断开）时立即中止并透传该错误，
// 已累积的正文一并返回。
func StreamChat(ctx context.Context, chat ChatGenerator, messages []*schema.Message, onDelta func(string) error, opts ...model.Option) (string, *schema.TokenUsage, time.Duration, error) {
	start := time.Now()
	reader, err := chat.Stream(ctx, messages, opts...)
	if err != nil {
		return "", nil, time.Since(start), errors.WithStack(err)
	}
	defer reader.Close()
	var sb strings.Builder
	var usage *schema.TokenUsage
	for {
		chunk, recvErr := reader.Recv()
		if recvErr != nil {
			if errors.Is(recvErr, io.EOF) {
				break
			}
			return sb.String(), usage, time.Since(start), errors.WithStack(recvErr)
		}
		if chunk == nil {
			continue
		}
		// 用量常落在不带正文的末帧，故先于正文过滤采集；后到的非空用量覆盖先到的。
		if chunk.ResponseMeta != nil && chunk.ResponseMeta.Usage != nil {
			usage = chunk.ResponseMeta.Usage
		}
		if chunk.Content == "" {
			continue
		}
		sb.WriteString(chunk.Content)
		if onDelta != nil {
			if derr := onDelta(chunk.Content); derr != nil {
				return sb.String(), usage, time.Since(start), errors.WithStack(derr)
			}
		}
	}
	return sb.String(), usage, time.Since(start), nil
}
