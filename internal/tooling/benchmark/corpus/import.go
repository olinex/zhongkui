// 本文件承载基准语料的索引装置：按数据集名称派生基准租户、创建租户、清空租户文档与分块，并把
// 语料逐篇写入知识库后调用真实索引器。切片基准与 RAG 端到端基准共用同一套导入口径，保证两侧
// 的语料与切片完全一致。
package corpus

import (
	// 标准库
	"context"
	"strconv"
	"strings"

	// 第三方
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	coremodel "zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// tenantPrefix 是基准租户名称前缀。
	tenantPrefix = "bench-"
	// TenantNameMax 是租户名列宽（VARCHAR(32)）。
	TenantNameMax = 32
)

// IndexDeps 是基准导入与在线检索所需的外部依赖，由命令层从 AI 运行时与 core 库注入。
type IndexDeps struct {
	// Core core 库连接（基准租户与知识文档读写）
	Core *database.DB
	// Knowledge 知识库索引器（清洗、切片、向量化与落库）
	Knowledge *knowledge.Knowledge
	// Retriever 知识库混合检索器（真实检索链路）
	Retriever *knowledge.Retriever
	// Params 行为参数读取器（读取当前切片模式与预算用于报告）
	Params *config.Params
	// Chat 答案级评测使用的对话客户端（可空）：只在启用答案级评测时用到，由调用方按检索重排
	// 同一档位解析后注入。
	Chat llmaccess.ChatGenerator
}

// CountProgress 是按条数的进度回调：done 为已完成数，total 为总数。
type CountProgress func(done, total int)

// BenchmarkTenantName 由数据集名称派生基准租户名：bench-<名称>，名称只保留小写字母、数字与
// 连字符并截断到租户列宽；派生结果为空或等于 system 时返回错误。
func BenchmarkTenantName(dataset string) (string, error) {
	var builder strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(dataset)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			builder.WriteRune(r)
		default:
			builder.WriteRune('-')
		}
	}
	name := strings.Trim(builder.String(), "-")
	if name == "" {
		return "", errors.New("rag: dataset name is empty after normalization")
	}
	tenant := tenantPrefix + name
	if len(tenant) > TenantNameMax {
		tenant = strings.TrimRight(tenant[:TenantNameMax], "-")
	}
	if tenant == tenantPrefix || tenant == "system" {
		return "", errors.Newf("rag: derived tenant name %q is invalid", tenant)
	}
	return tenant, nil
}

// ResolveTenant 解析导入目标租户：显式指定优先并校验列宽，否则由数据集名称派生。
func ResolveTenant(explicit, dataset string) (string, error) {
	if tenant := strings.TrimSpace(explicit); tenant != "" {
		if len(tenant) > TenantNameMax {
			return "", errors.Newf("rag: tenant name %q exceeds %d characters", tenant, TenantNameMax)
		}
		return tenant, nil
	}
	return BenchmarkTenantName(dataset)
}

// EnsureTenant 确保基准租户存在：不存在时按「系统自身开通」创建一个可用租户。
func EnsureTenant(ctx context.Context, coreDB *database.DB, tenant, dataset string) error {
	var existing coremodel.Tenant
	err := coreDB.WithContext(ctx).Where("name = ?", tenant).First(&existing).Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		row := &coremodel.Tenant{
			Name:        tenant,
			Description: "RAG 基准数据集 " + dataset,
			Status:      models.TenantStatusActive,
			CreatedBy:   serializer.NewNilHexUUIDv4(),
		}
		if createErr := coreDB.WithContext(ctx).Create(row).Error; createErr != nil {
			return errors.Wrapf(createErr, "rag: create benchmark tenant %s", tenant)
		}
		return nil
	default:
		return errors.Wrapf(err, "rag: read benchmark tenant %s", tenant)
	}
}

// ImportDocuments 清空后导入并索引全部文档，返回「内部文档 ID → 数据集文档 ID」映射。
func ImportDocuments(ctx context.Context, deps IndexDeps, tenant string, ds Dataset,
	progress CountProgress) (map[string]string, error) {
	mapping := make(map[string]string, len(ds.Documents))
	total := len(ds.Documents)
	for i, item := range ds.Documents {
		doc := &modelsai.KnowledgeDocument{
			TenantName: tenant,
			Title:      item.ID,
			Content:    serializer.NewCrypto([]byte(item.Text)),
			Format:     docconv.FormatMarkdown,
			Status:     models.KnowledgeDocStatusReady,
		}
		if err := deps.Core.WithContext(ctx).Create(doc).Error; err != nil {
			return nil, errors.Wrapf(err, "rag: create document %s", item.ID)
		}
		if err := deps.Knowledge.IndexDocument(ctx, doc); err != nil {
			return nil, errors.Wrapf(err, "rag: index document %s", item.ID)
		}
		mapping[strconv.FormatUint(uint64(doc.ID), 10)] = item.ID
		if progress != nil {
			progress(i+1, total)
		}
	}
	return mapping, nil
}

// ClearTenantDocuments 硬删除基准租户的全部知识分块与文档（含软删除行），供重复运行前清空
// 与 --cleanup 复用；租户行本身保留，避免每次基准都重建租户。
func ClearTenantDocuments(ctx context.Context, coreDB *database.DB, tenant string) error {
	return coreDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Where("tenant_name = ?", tenant).Delete(&modelsai.KnowledgeChunk{}).Error; err != nil {
			return errors.Wrapf(err, "rag: clear chunks of tenant %s", tenant)
		}
		if err := tx.Unscoped().Where("tenant_name = ?", tenant).Delete(&modelsai.KnowledgeDocument{}).Error; err != nil {
			return errors.Wrapf(err, "rag: clear documents of tenant %s", tenant)
		}
		return nil
	})
}

// CleanupTenant 清理基准租户的文档与分块（保留租户行），供命令在 --cleanup 时调用。
func CleanupTenant(ctx context.Context, coreDB *database.DB, tenant string) error {
	if coreDB == nil {
		return errors.New("rag: cleanup requires a core database connection")
	}
	if strings.TrimSpace(tenant) == "" {
		return errors.New("rag: cleanup requires a tenant name")
	}
	return ClearTenantDocuments(ctx, coreDB, tenant)
}
