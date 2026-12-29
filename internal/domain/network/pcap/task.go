// Package pcap 定义 PCAP 抓包文件导入的任务类型与载荷：投递侧（reporter）据此编码任务，
// 消费侧（worker 的 pcap 处理器）据此解码载荷并定位 S3 原件。
//
// 本包只承载任务契约，不含抓包解析与落库逻辑；对象键格式由 pkg/s3 统一定义，避免领域层
// 反向依赖采集适配器。
package pcap

import (
	// 标准库
	"encoding/json"
	"time"

	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// PcapS3Object 表示从 S3 获取的 PCAP 文件的对象信息。
// 包含会话 ID、时间戳、租户、名称和版本等元数据。
type PcapS3Object struct {
	SessionID string    `json:"sessionID"` // 会话唯一标识符
	Timestamp time.Time `json:"timestamp"` // 文件时间戳
	Tenant    string    `json:"tenant"`    // 租户
	Name      string    `json:"name"`      // 文件名称
	Version   string    `json:"version"`   // 版本号
	SecretKey string    `json:"secretKey"` // 密钥
}

// GetObjectKey 获取 S3 对象的完整键名。
// 根据租户、名称、版本、时间戳和会话 ID 构建对象键。
func (o *PcapS3Object) GetObjectKey() string {
	return s3.BuildCaptureObjectKey(
		o.Tenant,
		o.Name,
		o.Version,
		o.Timestamp,
		serializer.MustHexUUIDv4FromString(o.SessionID),
	)
}

// pcapImportUniqueTTL 是导入任务的入队幂等窗口：同一对象键在该时长内最多入队一次。
// 窗口需覆盖「Feedback 重连重发 + 任务排队 + 执行」的总时长，取 24 小时。
const pcapImportUniqueTTL = 24 * time.Hour

// NewPcapS3ObjectTask 创建一个新的 PCAP 导入异步任务。
// 将 PcapS3Object 序列化为 JSON 并包装为 asynq.Task。
// 任务标识固定为对象键并启用入队去重：Feedback 是至少一次语义，重复上报不应产生重复导入。
func NewPcapS3ObjectTask(value *PcapS3Object) (*asynq.Task, error) {
	bytes, err := json.Marshal(value)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return asynq.NewTask(jobs.PcapImport, bytes,
		asynq.MaxRetry(0),
		asynq.TaskID(value.GetObjectKey()),
		asynq.Unique(pcapImportUniqueTTL),
	), nil
}
