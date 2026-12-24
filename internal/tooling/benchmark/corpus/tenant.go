// 本文件承载基准租户的生成、校验与生命周期。租户名采用「固定前缀 + 随机后缀」，不再由数据集名称
// 与规模档位在代码里拼装映射规则；「哪份索引属于哪份语料」由基准侧落盘的绑定文件记录（见
// rag.TenantBinding），代码只保证名称合法与租户可用。
package corpus

import (
	// 标准库
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	// 第三方
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	coremodel "zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// tenantPrefix 是基准租户名称前缀：只用于识别「这是基准租户」，不承载数据集或档位语义
	tenantPrefix = "bench-"
	// TenantNameMax 是租户名列宽（VARCHAR(32)）
	TenantNameMax = 32
	// tenantRandomBytes 是随机后缀的字节数：16 位十六进制，与前缀合计 22 字符，远低于列宽
	tenantRandomBytes = 8
)

// NewTenantName 生成一个合法的基准租户名（bench- + 16 位随机十六进制）：随机名与数据集、规模
// 无关，避免用命名规则隐式编码「租户 ↔ 语料」的对应关系，该对应关系由绑定文件显式记录。
func NewTenantName() (string, error) {
	buf := make([]byte, tenantRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.Wrapf(err, "rag: generate benchmark tenant name")
	}
	return tenantPrefix + hex.EncodeToString(buf), nil
}

// ValidateTenantName 校验显式传入的基准租户名：非空、不超过租户列宽、只含小写字母、数字与连字符。
func ValidateTenantName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return errors.New("rag: tenant name is empty")
	}
	if len(trimmed) > TenantNameMax {
		return errors.Newf("rag: tenant name %q exceeds %d characters", trimmed, TenantNameMax)
	}
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return errors.Newf("rag: tenant name %q contains an invalid character %q", trimmed, r)
		}
	}
	return nil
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
