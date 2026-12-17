// 本文件定义知识文档导入解析任务（ai:doc:parse）的类型常量与载荷构造器。
//
// 任务契约放在知识库领域包内，使投递侧（HTTP 视图）无需依赖 worker 的消费实现即可编码任务；
// 任务类型字面量统一取自 domain/jobs，避免投递与消费两侧各自复制字面量而失配。
package knowledge

import (
	// 标准库
	"encoding/json"

	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// ParseTask 知识文档导入解析任务类型，载荷为 ParsePayload（文档 ID）。由 web 侧在落库并
// 加密上传原件后投递，仅供 worker 进程消费：worker 拉取解密原件、抽取文本、切块向量化并
// 收敛文档状态。投递使用 asynq.MaxRetry(0)，解析失败不自动重试，由用户经「重新解析」重跑。
const ParseTask = jobs.KnowledgeParse

// ParsePayload 知识文档解析任务载荷，仅携带目标文档 ID。
type ParsePayload struct {
	// DocumentID 待解析的知识文档 ID，必填
	DocumentID uint `json:"documentID" binding:"required"`
}

// NewParseTask 把文档 ID 编码为 ai:doc:parse 异步任务；ID 缺失（为零值）返回错误。
func NewParseTask(documentID uint) (*asynq.Task, error) {
	payload := ParsePayload{DocumentID: documentID}
	if err := validateParsePayload(payload); err != nil {
		return nil, errors.WithStack(err)
	}
	data, err := json.Marshal(&payload)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return asynq.NewTask(ParseTask, data), nil
}

// validateParsePayload 校验解析载荷的必填字段：文档 ID。校验规则声明在 ParsePayload 的
// binding 标签上，经全局 validator 引擎统一执行（validator.Check），错误为
// validator.ValidationErrors。
func validateParsePayload(in ParsePayload) error {
	return errors.WithStack(validator.Check(&in))
}
