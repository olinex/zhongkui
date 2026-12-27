package tag

import (
	// 标准库
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/traffic"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	message "zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"

	core "zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
)

// TagEventRecordListOut 定义标签事件记录列表的输出项结构。
// 嵌入 BaseItemOut 携带审计字段、BaseTotalOut 支持分页总数统计；
// 展示触发规则快照、是否全命中与事件状态等核心信息。
type TagEventRecordListOut struct {
	utils.BaseItemOut
	// RuleID 所属标签事件规则 ID
	RuleID uint `json:"ruleID"`
	// RuleName 规则名称快照
	RuleName string `json:"ruleName"`
	// MatchAll 规则 MatchAll 快照
	MatchAll bool `json:"matchAll"`
	// Status 事件状态：pending/alerting/suppressed/closed，取值来自枚举类 tagAlertStatus
	Status models.AlertStatus `json:"status"`
	// DetectedAt 检测时间
	DetectedAt time.Time `json:"detectedAt"`
	utils.BaseTotalOut
}

// TagEventRecordHitOut 定义标签事件记录命中明细输出项。
// 展示某条事件条件在时间窗口内对特定维度值的命中统计。
type TagEventRecordHitOut struct {
	// ID 命中明细 ID
	ID uint `json:"id"`
	// ConditionName 条件名称快照
	ConditionName string `json:"conditionName"`
	// Model 目标模型类型键，取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model"`
	// Dimension 标签维度类型，取值来自枚举类 tagEventDimension
	Dimension models.Dimension `json:"dimension"`
	// Item 维度具体值
	Item string `json:"item"`
	// ClientID 命中分组所属的客户端标识；恒非空，未提取到标识或该条件未按客户端标识细分时为 anonymous
	ClientID string `json:"clientId"`
	// UserID 命中分组所属的用户标识；恒非空，未提取到标识或该条件未按用户标识细分时为 anonymous
	UserID string `json:"userId"`
	// Count 分组命中次数
	Count uint64 `json:"count"`
	// Threshold 条件阈值
	Threshold int `json:"threshold"`
	// Window 条件时间窗口（可读字符串，如 "5s"）
	Window serializer.DurationNS `json:"window"`
	// IDs 原始记录 ID 列表
	IDs serializer.HexUUIDs `json:"ids"`
}

// TagEventRecordSendOut 定义标签事件关联的通知发送记录输出项。
// 数据来自 notification_records（event_type=tag_event_record 且 event_id=事件记录ID），
// 目标名/渠道名为尽力补全，相关目标或渠道已删除时为空字符串。
type TagEventRecordSendOut struct {
	// ID 发送记录 ID
	ID uint `json:"id"`
	// TargetID 通知目标 ID
	TargetID uint `json:"targetID"`
	// TargetName 通知目标名称（尽力补全）
	TargetName string `json:"targetName"`
	// ChannelID 发送通知的渠道 ID
	ChannelID uint `json:"channelID"`
	// ChannelName 渠道名称（尽力补全）
	ChannelName string `json:"channelName"`
	// ChannelType 渠道类型键快照，取值来自枚举类 channelType
	ChannelType message.ChannelType `json:"channelType"`
	// Status 通知发送状态：pending/success/failed，取值来自枚举类 notificationRecordStatus
	Status models.NotificationRecordStatus `json:"status"`
	// MessageID 渠道返回的消息 ID
	MessageID string `json:"messageID"`
	// Error 发送失败时的错误信息，成功时为空字符串
	Error string `json:"error"`
	// Payload 通知负载（JSON 文本）快照
	Payload string `json:"payload"`
	// NotifiedAt 通知实际发送成功的时间，nil 表示尚未发送成功
	NotifiedAt *time.Time `json:"notifiedAt"`
}

// TagEventRecordDetailOut 定义标签事件记录详情输出结构。
// 嵌入 BaseItemOut 携带审计字段；除事件基础信息外，还携带命中明细（Hits）
// 及其关联的多条通知发送记录（Sends）。
type TagEventRecordDetailOut struct {
	utils.BaseItemOut
	// RuleID 所属标签事件规则 ID
	RuleID uint `json:"ruleID"`
	// RuleName 规则名称快照
	RuleName string `json:"ruleName"`
	// MatchAll 规则 MatchAll 快照
	MatchAll bool `json:"matchAll"`
	// Status 事件状态：pending/alerting/suppressed/closed，取值来自枚举类 tagAlertStatus
	Status models.AlertStatus `json:"status"`
	// DedupKey 抑制指纹（SHA-256 十六进制）
	DedupKey string `json:"dedupKey"`
	// DetectedAt 检测时间
	DetectedAt time.Time `json:"detectedAt"`
	// Hits 该事件记录下的命中明细
	Hits []TagEventRecordHitOut `json:"hits"`
	// Sends 关联的通知发送记录列表
	Sends []TagEventRecordSendOut `json:"sends"`
}

// TagEventRecordListGet 处理获取标签事件记录列表的请求。
// 支持分页、排序与过滤（时间/规则名/状态/是否全命中），仅返回当前租户内的记录。
func TagEventRecordListGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in views.TagEventRecordListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	var items []*TagEventRecordListOut
	db := deps.Core.Database(c).Model(&tag.TagEventRecord{}).Where("tenant_name = ?", tenant)
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **TagEventRecordListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// TagEventRecordDetailGet 处理获取标签事件记录详情的请求。
// 仅允许访问当前租户内的记录；返回事件基础信息、命中明细（Hits）
// 以及该事件触发的关联通知发送记录（Sends，来自 notification_records，
// 目标名/渠道名为尽力补全）。
func TagEventRecordDetailGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	id, ok := views.GetUint64Param(c, "id")
	if !ok {
		return
	}
	db := deps.Core.Database(c)
	instance := tag.TagEventRecord{}
	if err := db.Where("id = ? AND tenant_name = ?", id, tenant).First(&instance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	out := newTagEventRecordDetailOut(&instance)

	// 查询命中明细
	var hits []*tag.TagEventRecordHit
	if err := db.Where("tag_event_record_id = ?", id).Order("id ASC").Find(&hits).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	out.Hits = make([]TagEventRecordHitOut, 0, len(hits))
	for _, hit := range hits {
		out.Hits = append(out.Hits, newTagEventRecordHitOut(hit))
	}

	// 查询关联的通知发送记录
	var sends []*core.NotificationRecord
	if err := db.
		Where("tenant_name = ? AND event_type = ? AND event_id = ?", tenant, models.EventTypeTagEventRecord, id).
		Order("id ASC").Find(&sends).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	out.Sends = make([]TagEventRecordSendOut, 0, len(sends))
	for _, send := range sends {
		out.Sends = append(out.Sends, newTagEventRecordSendOut(send))
	}
	enrichTagEventRecordSendNames(c, db, tenant, out.Sends)
	response.SimpleOK.AbortWithGinW(c, out)
}

// newTagEventRecordDetailOut 将 TagEventRecord 转换为详情输出结构的基础事件字段。
// 命中明细与关联发送记录的组装由调用方 TagEventRecordDetailGet 完成。
func newTagEventRecordDetailOut(record *tag.TagEventRecord) TagEventRecordDetailOut {
	return TagEventRecordDetailOut{
		BaseItemOut: utils.BaseItemOut{
			ID:        record.ID,
			CreatedAt: record.CreatedAt,
			UpdatedAt: record.UpdatedAt,
		},
		RuleID:     record.RuleID,
		RuleName:   record.RuleName,
		MatchAll:   record.MatchAll,
		Status:     record.Status,
		DedupKey:   record.DedupKey,
		DetectedAt: record.DetectedAt,
	}
}

// newTagEventRecordHitOut 将 TagEventRecordHit 转换为命中明细输出结构。
func newTagEventRecordHitOut(hit *tag.TagEventRecordHit) TagEventRecordHitOut {
	return TagEventRecordHitOut{
		ID:            hit.ID,
		ConditionName: hit.ConditionName,
		Model:         hit.Model,
		Dimension:     hit.Dimension,
		Item:          hit.Item,
		// 标识值原样透传：NULL 表示该条件未按该轴细分，anonymous 表示按该轴分组且为匿名标识
		ClientID:  hit.ClientID,
		UserID:    hit.UserID,
		Count:     hit.Count,
		Threshold: hit.Threshold,
		Window:    hit.Window,
		IDs:       hit.IDs,
	}
}

// newTagEventRecordSendOut 将 NotificationRecord 转换为关联发送记录输出结构。
func newTagEventRecordSendOut(record *core.NotificationRecord) TagEventRecordSendOut {
	return TagEventRecordSendOut{
		ID:          record.ID,
		TargetID:    record.TargetID,
		ChannelID:   record.ChannelID,
		ChannelType: record.ChannelType,
		Status:      record.Status,
		MessageID:   record.MessageID,
		Error:       record.Error,
		Payload:     record.Payload,
		NotifiedAt:  record.NotifiedAt,
	}
}

// notificationTargetRow 通知目标名称补全用的 GORM 扫描容器。
type notificationTargetRow struct {
	// ID 通知目标 ID
	ID uint
	// Name 通知目标名称
	Name string
}

// notificationChannelRow 通知渠道名称补全用的 GORM 扫描容器。
type notificationChannelRow struct {
	// ID 通知渠道 ID
	ID uint
	// Name 通知渠道名称
	Name string
}

// enrichTagEventRecordSendNames 批量补全关联发送记录的目标名称与渠道名称。
// 一次性收集全部去重目标/渠道 ID 分别查询，缺失（目标或渠道已删除）的名称保持空字符串，
// 补全为尽力而为，查询失败仅记录、不中断详情响应。
func enrichTagEventRecordSendNames(c *gin.Context, db *gorm.DB, tenant string, sends []TagEventRecordSendOut) {
	targetIDs := make([]uint, 0, len(sends))
	targetSeen := make(map[uint]bool)
	channelIDs := make([]uint, 0, len(sends))
	channelSeen := make(map[uint]bool)
	for i := range sends {
		if sends[i].TargetID != 0 && !targetSeen[sends[i].TargetID] {
			targetSeen[sends[i].TargetID] = true
			targetIDs = append(targetIDs, sends[i].TargetID)
		}
		if sends[i].ChannelID != 0 && !channelSeen[sends[i].ChannelID] {
			channelSeen[sends[i].ChannelID] = true
			channelIDs = append(channelIDs, sends[i].ChannelID)
		}
	}
	if len(targetIDs) > 0 {
		targetNames := make(map[uint]string)
		var targets []*notificationTargetRow
		if err := db.Model(&core.NotificationTarget{}).
			Select("id", "name").
			Where("tenant_name = ? AND id IN ?", tenant, targetIDs).
			Find(&targets).Error; err != nil {
			middlewares.GetLogger(c).Warnf(c, nil, "enrich tag event record target names failed, err=%v", err)
		} else {
			for _, t := range targets {
				targetNames[t.ID] = t.Name
			}
			for i := range sends {
				sends[i].TargetName = targetNames[sends[i].TargetID]
			}
		}
	}
	if len(channelIDs) > 0 {
		channelNames := make(map[uint]string)
		var channels []*notificationChannelRow
		if err := db.Model(&core.NotificationChannel{}).
			Select("id", "name").
			Where("tenant_name = ? AND id IN ?", tenant, channelIDs).
			Find(&channels).Error; err != nil {
			middlewares.GetLogger(c).Warnf(c, nil, "enrich tag event record channel names failed, err=%v", err)
		} else {
			for _, ch := range channels {
				channelNames[ch.ID] = ch.Name
			}
			for i := range sends {
				sends[i].ChannelName = channelNames[sends[i].ChannelID]
			}
		}
	}
}

// TagEventRecordBatchClose 批量关闭标签事件记录（置为 closed）。
// 仅关闭当前租户内未关闭（status != closed）的事件记录；不存在或已关闭的 ID 幂等跳过，
// 全部视为成功并返回 BatchResultOut 汇总（成功条数 = 请求 ID 数）。
func TagEventRecordBatchClose(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagEventRuleBatchIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	ids := []uint64(in.Ids)
	if !views.ValidFlexLen(c, ids) {
		return
	}
	db := deps.Core.Database(c)
	if err := db.Model(&tag.TagEventRecord{}).
		Where("tenant_name = ? AND id IN ? AND status != ?", tenant, ids, models.EventStatusClosed).
		Update("status", models.EventStatusClosed).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, views.BatchResultOut{Succeeded: len(ids), Failed: []views.BatchFailureOut{}})
}

// TagEventRecordHitRecordsIn 定义标签事件记录命中条件原始数据反查入参。
// Model/IDs 来自详情命中明细（TagEventRecordHitOut），CreatedAtFrom/CreatedAtTo 为原始记录
// 入库时间预筛范围（前端由事件检测时间 detectedAt 与条件窗口 window 推导），
// 供后端在 ClickHouse 查询时按 created_at 分区裁剪；两端时间字段零值表示不限制。
type TagEventRecordHitRecordsIn struct {
	// Model 可打标模型键（来自命中明细），取值来自枚举类 tagRuleModel
	Model models.TaggableModelKey `json:"model" binding:"omitempty,enum=tagRuleModel"`
	// IDs 原始记录 ID 列表（来自命中明细）
	IDs serializer.HexUUIDs `json:"ids"`
	// CreatedAtFrom 原始记录入库时间范围下界（检测时间 - 条件窗口），零值不限制
	CreatedAtFrom time.Time `json:"createdAtFrom"`
	// CreatedAtTo 原始记录入库时间范围上界（检测时间），零值不限制
	CreatedAtTo time.Time `json:"createdAtTo"`
}

// TagEventRecordHitRecordsOut 定义标签事件记录命中条件原始数据反查输出。
// Items 为该命中条件对应的原始数据明细（当前为 http_transports 全字段行）。
type TagEventRecordHitRecordsOut struct {
	// Items 该命中条件对应的原始数据明细列表
	Items []*traffic.HttpTransportListGetListItemOut `json:"items"`
}

// TagEventRecordHitRecordsGet 处理标签事件记录命中条件原始数据反查的请求。
// 入参由前端从标签事件详情透传（详情接口已校验事件记录归属当前租户），
// 后端仅按模型与 ID 列表从 raw 库查询明细行。
// 查询附带 created_at 范围预筛：http_transports 按 toStartOfHour(created_at) 分区，
// 时间范围限定后 ClickHouse 仅扫描命中分区，避免全表扫描。
// 未知/未注册模型的命中返回空列表（200，命中模型为历史快照，目标模型注册表可能已变更）。
func TagEventRecordHitRecordsGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	var in TagEventRecordHitRecordsIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	out := TagEventRecordHitRecordsOut{Items: []*traffic.HttpTransportListGetListItemOut{}}
	if len(in.IDs) == 0 {
		response.SimpleOK.AbortWithGinW(c, out)
		return
	}
	// 转字符串切片绑定，规避 HexUUIDs 实现 driver.Valuer 在 GORM IN ? 展开时的不确定性
	ids := make([]string, 0, len(in.IDs))
	for _, id := range in.IDs {
		ids = append(ids, id.String())
	}
	// 防御性截断：单条件原始记录过多时限制单次查询量
	if len(ids) > 500 {
		ids = ids[:500]
	}
	// 可打标模型键直接比对子集常量：命中的 Model 存完整类型键（入参已由 enum=tagRuleModel
	// 限定为 tagRuleModel 的 value），无需再经短展示键归一。
	switch in.Model {
	case models.TaggableModelKeyHttpTransport:
		// 当前唯一注册目标模型：http_transports，逐行复用流量列表全字段映射；
		// 新增目标模型时再抽出 recordQuerier 函数类型按模型分发
		query := deps.Raw.Database(c).Model(&network.HttpTransport{}).
			Where("tenant = ?", tenant)
		// 精确过滤（正确性）：检测窗口 minute ∈ [now-window, now] 由 toStartOfMinute(timestamp)
		// 对齐，故原始记录时间戳满足 timestamp ∈ [now-window, now+1min)（上界 +1 分钟补偿分钟桶边界）。
		// 必须基于 timestamp（流量时间）而非 created_at（入库时间）：created_at 为行构造/写入时刻，
		// 与 timestamp 存在毫秒~分钟级偏差（实时处理延迟、pcap 回放），按 created_at 过滤会把
		// 窗口边界记录误排（如 timestamp 14:18:59 的包 created_at 已越过 14:19:00 上界）。
		if !in.CreatedAtFrom.IsZero() {
			query = query.Where("timestamp >= ?", database.ToUTCDatetime64(in.CreatedAtFrom, 6))
		}
		if !in.CreatedAtTo.IsZero() {
			query = query.Where("timestamp < ?", database.ToUTCDatetime64(in.CreatedAtTo.Add(time.Minute), 6))
		}
		// 分区预筛（性能）：http_transports 按 toStartOfHour(created_at) 分区，仅以 created_at 下界
		// 裁剪早于窗口的分区。created_at >= timestamp 恒成立（行构造时刻不早于捕获时刻），
		// 故 from 下界不会误裁；上界不可用 created_at 约束（与 timestamp 偏差无上限），否则会漏数据。
		if !in.CreatedAtFrom.IsZero() {
			query = query.Where("created_at >= ?", database.ToUTCDatetime64(in.CreatedAtFrom, 6))
		}
		var rows []network.HttpTransport
		if err := query.Where("id IN ?", ids).Find(&rows).Error; err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		out.Items = make([]*traffic.HttpTransportListGetListItemOut, 0, len(rows))
		for i := range rows {
			out.Items = append(out.Items, traffic.NewHttpTransportListGetListItemOut(&rows[i]))
		}
	default:
		// 未知/未注册模型：返回空列表（200）
	}
	response.SimpleOK.AbortWithGinW(c, out)
}
