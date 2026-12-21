package http

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// truncateTables 清空指定表（表名来自模型 TableName 的字面量，不接受外部输入）。
func truncateTables(db *gorm.DB, tables ...string) error {
	if err := db.Exec("TRUNCATE TABLE " + strings.Join(tables, ", ")).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// swapTables 在调用方事务内交换 head 与 staging 的表名：
// head → 临时名 → staging → head → 临时名 → staging。
// DDL 具备事务性，失败回滚不会留下半交换状态。
func swapTables(tx *gorm.DB, head, staging string) error {
	trash := head + "_old"
	if err := tx.Exec("ALTER TABLE " + head + " RENAME TO " + trash).Error; err != nil {
		return errors.WithStack(err)
	}
	if err := tx.Exec("ALTER TABLE " + staging + " RENAME TO " + head).Error; err != nil {
		return errors.WithStack(err)
	}
	if err := tx.Exec("ALTER TABLE " + trash + " RENAME TO " + staging).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// HeadBatch 返回 head 快照当前所属的批次号。
// head 表始终只保存一份快照，因此取任意一行的批次即可；表为空时 has 为 false。
//
// 参数：
//   - ctx: 上下文，用于控制查询的超时
//   - db: 数据来源数据库连接（core 库）
//
// 返回值：
//   - batch: head 快照的批次号
//   - has: 是否存在 head 快照
//   - err: 查询过程中遇到的任何错误
func HeadBatch(ctx context.Context, db *database.DB) (batch uint32, has bool, err error) {
	var node api.HttpApiNodeHead
	err = db.WithContext(ctx).
		Table((&api.HttpApiNodeHead{}).TableName()).
		Select("batch").
		Order("batch DESC").
		Limit(1).
		Take(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, errors.WithStack(err)
	}
	return node.Batch, true, nil
}
