package feedbackloop

import (
	// 标准库
	"context"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/domain/ai"
	domain "zhongkuisec.com/zhongkui/internal/domain/feedbackloop"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// judgeTaskPayload 是定性判定任务的固定参数：缺省值与取值范围由 default / binding 标签声明，
// 抽样与判定口径随任务载荷静态传入域层，域层不持有任何缺省值。
type judgeTaskPayload struct {
	// Window 定性判定窗口长度，覆盖最近一段时间的识别产物。
	Window serializer.DurationNS `json:"window" default:"24h" binding:"required,gt=0"`
	// SampleSize 单指标单租户的主样本抽样条数（有标签请求 / 无标签请求 / 事件 / API 归属）。
	SampleSize int `json:"sampleSize" default:"30" binding:"required,min=1"`
	// BatchSize 单次模型调用的样本条数上限：一次 Generate 最多判定这么多条样本。
	BatchSize int `json:"batchSize" default:"20" binding:"required,min=1"`
	// MinSamples 指标可解读的最小有效样本量：低于该值时快照状态落 insufficient_data。
	MinSamples int `json:"minSamples" default:"30" binding:"required,min=1"`
	// MaxTenants 单次任务最多抽样的租户数：按窗口内 L1 受检量降序取前若干，控制模型调用成本。
	MaxTenants int `json:"maxTenants" default:"5" binding:"required,min=1"`
	// ContextSampleSize 规则 / 标签对 / API 元信息等上下文型样本集的抽样条数。
	ContextSampleSize int `json:"contextSampleSize" default:"30" binding:"required,min=1"`
	// RuleContextLimit 漏判候选提示词里附带的启用标签规则最大条数。
	RuleContextLimit int `json:"ruleContextLimit" default:"20" binding:"required,min=1"`
	// APIContextLimit 漏判候选提示词里附带的 API 元信息最大条数。
	APIContextLimit int `json:"apiContextLimit" default:"50" binding:"required,min=1"`
	// RegoLimit 规则源码进提示词时的截断长度：完整 Rego 过长且对判定意图帮助有限。
	RegoLimit int `json:"regoLimit" default:"2000" binding:"required,min=1"`
	// TagRulesLimit 标签来源 JSON 进提示词时的截断长度。
	TagRulesLimit int `json:"tagRulesLimit" default:"500" binding:"required,min=1"`
	// HitLimit 单条事件命中明细进提示词时的最大条数。
	HitLimit int `json:"hitLimit" default:"5" binding:"required,min=1"`
}

// JudgeHandler 定性判定处理器，消费 identification:judge 任务：
// 抽样识别产物与规则配置，交给对话模型按统一口径打分 / 判定，落 L3 定性窗口快照。
type JudgeHandler struct {
	// logger 日志记录器。
	logger *logging.Logger
	// judge L3 定性判定服务（内部持有 core 库与 raw 库连接）。
	judge *domain.JudgeService
	// runtime AI 运行时，用于每次判定前刷新模型展示标识。
	runtime *ai.Runtime
}

// 编译期断言：确保 JudgeHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*JudgeHandler)(nil)

// NewJudgeHandler 由显式依赖创建定性判定处理器。AI 运行时以回调形式惰性持有：
// 每次任务执行取当前快照的 standard 档位对话客户端，运行时重建后仍取最新实例；
// 取不到模型时返回错误，由服务把相关指标落为 unavailable 快照。
func NewJudgeHandler(d *handlerdeps.Deps) *JudgeHandler {
	logger := d.DatabaseLogger
	rt := d.Ai
	chat := func() (domain.JudgeChat, error) {
		if rt == nil || rt.Current() == nil {
			return nil, errors.New("identification judge: AI runtime is unavailable")
		}
		client, err := rt.Chat(models.SlotStandard)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return client, nil
	}
	judge := domain.NewJudgeService(d.CoreDB, d.RawDB, logger, chat)
	return &JudgeHandler{
		logger:  logger,
		judge:   judge,
		runtime: d.Ai,
	}
}

// refreshModelLabel 从当前运行时快照刷新标准档位模型的展示标识：
// 模型绑定热更新后，下一轮判定的 detail.judgeModel 即反映新模型。
func (h *JudgeHandler) refreshModelLabel() {
	if h.runtime == nil {
		return
	}
	cfg, err := h.runtime.Snapshot().ModelConfig(models.SlotStandard)
	if err != nil {
		h.judge.SetModelLabel("")
		return
	}
	label := cfg.Name
	switch {
	case label != "" && cfg.Model != "":
		label = label + " / " + cfg.Model
	case label == "":
		label = cfg.Model
	}
	h.judge.SetModelLabel(label)
}

// Do 执行一次定性判定：按任务载荷的窗口与判定口径抽样判定。
//
// 失败语义为「仅告警」：库不可用、抽样失败或没有可用模型均记录告警后返回 nil，
// 等待下个 cron 周期重新判定；单指标失败已在服务内降级为 unavailable 快照。
func (h *JudgeHandler) Do(ctx context.Context, task etl.Task) error {
	payload, err := parseJudgeTaskParams(task.Payload())
	if err != nil {
		h.logger.Ctx(ctx).Warnf("identification judge: parse task payload failed: %v", err)
		return errors.WithStack(err)
	}
	h.refreshModelLabel()
	start := time.Now()
	from, to := computeJudgeWindow(time.Now(), payload.Window.Std())

	rows, err := h.judge.Judge(ctx, from, to, domain.JudgeParams{
		SampleSize:        payload.SampleSize,
		BatchSize:         payload.BatchSize,
		MinSamples:        payload.MinSamples,
		MaxTenants:        payload.MaxTenants,
		ContextSampleSize: payload.ContextSampleSize,
		RuleContextLimit:  payload.RuleContextLimit,
		APIContextLimit:   payload.APIContextLimit,
		RegoLimit:         payload.RegoLimit,
		TagRulesLimit:     payload.TagRulesLimit,
		HitLimit:          payload.HitLimit,
	})
	if err != nil {
		h.logger.Ctx(ctx).Warnf("identification judge: judge window %s ~ %s failed after %s: %v",
			from.Format(time.RFC3339), to.Format(time.RFC3339), time.Since(start), err)
		return nil
	}

	h.logger.Ctx(ctx).Infof("identification judge: window %s ~ %s sampleSize=%d minSamples=%d rollups=%d in %s",
		from.Format(time.RFC3339), to.Format(time.RFC3339),
		payload.SampleSize, payload.MinSamples, len(rows), time.Since(start))
	return nil
}

// computeJudgeWindow 计算定性判定窗口：右边界取当前时刻截断到分钟（保证窗口终点已落库），
// 左边界为右边界前移 window。纯函数，便于单测覆盖截断与边界。
func computeJudgeWindow(now time.Time, window time.Duration) (time.Time, time.Time) {
	to := now.Truncate(time.Minute)
	return to.Add(-window), to
}

// parseJudgeTaskParams 从游标任务载荷解码判定参数：default 标签填默认值，binding 标签校验。
func parseJudgeTaskParams(raw []byte) (judgeTaskPayload, error) {
	_, payload, err := pipeline.DecodeCursorTaskPayload[judgeTaskPayload](raw)
	return payload, err
}
