package demo

import (
	"time"

	"github.com/casbin/casbin/v2"

	"zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// Deps 是注入演示数据所需的外部依赖。
//
// Core 与 Raw 为必填项（Core 承载租户与全部业务元数据，Raw 承载流量样例）；
// 其余依赖为可选：缺失时对应能力被跳过并在 Result.Skipped 中给出说明，
// 不会中断其余数据的写入，也不会 panic。
type Deps struct {
	// Core core 库（PostgreSQL）连接，必填。
	Core *database.DB
	// Raw raw 库（ClickHouse）连接，必填（Seed 要求，用于写入流量样例）。
	Raw *database.DB
	// Etcd etcd 客户端，可选：用于写入采集器配置/状态与广播 RBAC 变更。
	Etcd *etcd.EtcdClient
	// Enforcer Casbin 策略引擎，可选：用于写入成员关系（g 行）与物化用户组 p 行。
	Enforcer *casbin.SyncedEnforcer
	// AI AI 运行时，可选：用于写入知识库文档、会话与长期记忆。
	AI *ai.Runtime
	// Recognizer API 识别器，可选：重建 API 树后为演示流量回填 API 归属
	// （api / api_id / 置信度 / 批次），使 API 聚合页能按 API 维度展示标签统计。
	Recognizer *recognizer.Recognizer
	// HotSync 统一配置变更总线，可选：重建 API 树 head 后经其广播快照变更信号，
	// 让在线实例低延迟加载新批次（nil 时跳过广播，在线实例仍由周期兜底对齐）。
	HotSync *hotsync.Bus
	// Logger 日志记录器，可选：记录回滚与可选能力降级的告警。
	Logger *logging.Logger
	// Now 注入基准时间；零值时按 time.Now().UTC() 处理。
	Now time.Time
}

// Result 是演示数据注入结果。
type Result struct {
	// Tenant 注入的演示租户名称。
	Tenant string
	// AdminUsername 租户管理员用户名（计划中的第 1 位用户）。
	AdminUsername string
	// AdminPassword 租户管理员明文密码，便于演示登录；仅本次输出中出现，不落日志。
	AdminPassword string
	// Counts 实际写入的各类实体数量，键名与 Plan.Counts 一致。
	Counts map[string]int
	// Skipped 因可选依赖缺失或不可用而被跳过的能力说明（去重）。
	Skipped []string
	// Warnings 非致命问题说明（可选增强失败等，去重）。
	Warnings []string
}

// CleanResult 是演示数据清理结果，供后续清理阶段复用。
type CleanResult struct {
	// Tenant 被清理的演示租户名称。
	Tenant string
	// Removed 清理的各类数据条数，键名为表名或逻辑实体名。
	Removed map[string]int
	// Warnings 清理过程中遇到的非致命问题（如 ClickHouse 删除失败）。
	Warnings []string
}

// Residue 描述清理后仍残留的数据，供审计阶段报告不一致。
type Residue struct {
	// Table 残留数据所在的表名。
	Table string
	// Count 残留行数。
	Count int
	// Detail 残留说明（已本地化文本，如租户名或定位条件）。
	Detail string
}
