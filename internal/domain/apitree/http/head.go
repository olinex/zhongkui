package http

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// DumpHead 通过 staging 表把整棵树原子替换为 head 快照。
//
// 流程分两个阶段：
//  1. 清空 staging（没有读者，TRUNCATE 不会阻塞前端），把节点与元信息完整写入 staging；
//  2. 用一个只含 ALTER TABLE RENAME 的短事务交换 staging 与 head 的表名。
//
// 第一阶段失败只会留下 staging 的半成品（下次写入前会再次清空），head 不受影响；
// 第二阶段是纯元数据操作，读者最多被阻塞毫秒级，DDL 事务回滚不会留下半交换状态。
// 交换后 staging 中保存的是上一份快照，立即清空以释放磁盘，因此不会产生 dead tuple 碎片。
// head 表不设 TTL，是停机恢复时重建 API 树的唯一权威来源。
//
// 参数：
//   - ctx: 上下文，用于控制导出过程的取消与超时
//   - db: 目标数据库连接（core 库）
//   - batchSize: 每批写入的数据条数
//
// 返回值：
//   - nodes: 写入快照的节点总条数
//   - metas: 写入快照的 API 元信息总条数
//   - err: 写入 staging 或交换表名时遇到的任何错误
func (t *Tree) DumpHead(ctx context.Context, db *database.DB, batchSize int) (nodes uint32, metas uint32, err error) {
	nodesHead := (&api.HttpApiNodeHead{}).TableName()
	nodesStaging := (&api.HttpApiNodeHeadStaging{}).TableName()
	metasHead := (&api.HttpApiMetaHead{}).TableName()
	metasStaging := (&api.HttpApiMetaHeadStaging{}).TableName()

	// 阶段一：清空 staging 并写入完整快照。staging 没有读者，清空它不会影响前端。
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := truncateTables(tx, nodesStaging, metasStaging); err != nil {
			return err
		}
		// tenantByDepth 记录前序遍历中「当前路径」每个深度所属的租户。
		// dumpNodes 按前序顺序调用 buildNode，父节点一定先于子节点处理，故子节点可直接
		// 继承 depth-1 的租户；同一深度的兄弟子树会覆盖该值，O(1) 即可得到每行租户，
		// 无需额外遍历或全量映射。
		tenantByDepth := make(map[int64]string)
		buildNode := func(node *Node, sequence uint32) *api.HttpApiNodeHead {
			tenant := ""
			switch node.NType {
			case models.NodeTypeRoot:
				// 根节点不属于任何租户
			case models.NodeTypeTenant:
				tenant = node.Key
			default:
				tenant = tenantByDepth[node.Depth-1]
			}
			tenantByDepth[node.Depth] = tenant

			// 空位图的 ToBytes 返回 nil，BYTEA NOT NULL 不接受 NULL，显式转为空切片
			variants := node.Variants.ToBytes()
			if variants == nil {
				variants = []byte{}
			}
			return &api.HttpApiNodeHead{
				Batch:                        t.Batch(),
				Tenant:                       tenant,
				ID:                           node.ID,
				Parent:                       parentID(node),
				Sequence:                     sequence,
				NType:                        node.NType,
				VType:                        node.VType,
				Key:                          node.Key,
				Depth:                        node.Depth,
				ChildsCount:                  int64(len(node.Childs)),
				Hits:                         node.Hits,
				Variants:                     variants,
				CreateTime:                   node.CreateTime,
				LastHitTime:                  node.LastHitTime,
				ChildsPopularityN:            node.ChildsPopularity.N.String(),
				ChildsPopularityLineSum:      node.ChildsPopularity.LineSum.String(),
				ChildsPopularitySquareSum:    node.ChildsPopularity.SquareSum.String(),
				ChildsDispersionN:            node.ChildsDispersion.N.String(),
				ChildsDispersionLineSum:      node.ChildsDispersion.LineSum.String(),
				ChildsDispersionSquareSum:    node.ChildsDispersion.SquareSum.String(),
				ChildsConcentrationN:         node.ChildsConcentration.N.String(),
				ChildsConcentrationLineSum:   node.ChildsConcentration.LineSum.String(),
				ChildsConcentrationSquareSum: node.ChildsConcentration.SquareSum.String(),
			}
		}
		if nodes, err = dumpNodes(t, ctx, tx, nodesStaging, batchSize, buildNode); err != nil {
			return err
		}

		buildMeta := func(meta *api.HttpApiMeta) *api.HttpApiMetaHead {
			statusCodes := make([]int64, len(meta.StatusCodes))
			for i, code := range meta.StatusCodes {
				statusCodes[i] = int64(code)
			}
			return &api.HttpApiMetaHead{
				Batch:       meta.Batch,
				Tenant:      meta.Tenant,
				Protocol:    meta.Protocol,
				ID:          meta.ID,
				Method:      meta.Method,
				Api:         meta.Api,
				Hits:        meta.Hits,
				StatusCodes: statusCodes,
				CreateTime:  meta.CreateTime,
				LastHitTime: meta.LastHitTime,
			}
		}
		if metas, err = dumpMetas(t, ctx, tx, metasStaging, batchSize, buildMeta); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	// 阶段二：只含表名重命名的短事务，是 head 的原子提交点。
	if err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := swapTables(tx, nodesHead, nodesStaging); err != nil {
			return err
		}
		return swapTables(tx, metasHead, metasStaging)
	}); err != nil {
		return 0, 0, err
	}

	// 交换后 staging 中是上一份快照；清空释放磁盘，失败不影响 head 正确性。
	_ = truncateTables(db, nodesStaging, metasStaging)
	return nodes, metas, nil
}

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
