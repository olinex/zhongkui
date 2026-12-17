package http

import (
	"context"
	"database/sql"
	"math/big"

	"github.com/kelindar/bitmap"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/ml"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// nodeRecordBuilder 把树节点转换为指定存储模型，sequence 为本次前序遍历序号。
// 历史批次（ClickHouse）与 head 快照（PostgreSQL）共用同一套遍历与批量写入流程，
// 仅存储模型不同。
type nodeRecordBuilder[T any] func(node *Node, sequence uint32) *T

// metaRecordBuilder 把生成的 API 元信息转换为指定存储模型。
type metaRecordBuilder[T any] func(meta *api.HttpApiMeta) *T

// DumpApiMeta 将 API 树中所有 API 元信息批量导出到历史批次表 http_api_meta。
// 该表仍位于 ClickHouse raw 库，按 batch 分区并在 24 小时后过期。
//
// 参数：
//   - ctx: 上下文，用于控制导出过程的取消与超时
//   - db: 目标数据库连接（raw 库）
//   - batchSize: 每批写入的数据条数
//
// 返回值：
//   - total: 成功导出的元信息总条数
//   - err: 遍历或写入过程中遇到的任何错误
func (t *Tree) DumpApiMeta(ctx context.Context, db *database.DB, batchSize int) (total uint32, err error) {
	table := (&api.HttpApiMeta{}).TableName()
	return dumpMetas(t, ctx, db, table, batchSize, func(meta *api.HttpApiMeta) *api.HttpApiMeta {
		return meta
	})
}

// DumpApiNode 将 API 树中所有节点批量导出到历史批次表 http_api_nodes。
// 该表仍位于 ClickHouse raw 库，批次号、父节点标识与序号都会随节点一并持久化，
// 供按批次追溯与审计；重建树只读取 head 快照表。
//
// 参数：
//   - ctx: 上下文，用于控制导出过程的取消与超时
//   - db: 目标数据库连接（raw 库）
//   - batchSize: 每批写入的数据条数
//
// 返回值：
//   - total: 成功导出的节点总条数
//   - err: 遍历或写入过程中遇到的任何错误
func (t *Tree) DumpApiNode(ctx context.Context, db *database.DB, batchSize int) (total uint32, err error) {
	table := (&api.HttpApiNode{}).TableName()
	return dumpNodes(t, ctx, db, table, batchSize, func(node *Node, sequence uint32) *api.HttpApiNode {
		return &api.HttpApiNode{
			Batch:                        t.Batch(),
			ID:                           node.ID,
			Parent:                       parentID(node),
			Sequence:                     sequence,
			NType:                        node.NType,
			VType:                        node.VType,
			Key:                          node.Key,
			Depth:                        node.Depth,
			Hits:                         node.Hits,
			Variants:                     string(node.Variants.ToBytes()),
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
	})
}

// parentID 返回节点的父节点标识；根节点没有父节点，使用全零 UUID 表达。
func parentID(node *Node) serializer.HexUUID {
	if node.Parent != nil {
		return node.Parent.ID
	}
	return serializer.NewNilHexUUIDv4()
}

// dumpNodes 按前序遍历把整棵树写入指定表，记录由 build 构造函数决定。
// 遍历与写入通过通道解耦，内存占用与 batchSize 而非树的总节点数相关。
func dumpNodes[T any](
	t *Tree, ctx context.Context, db *database.DB, table string, batchSize int, build nodeRecordBuilder[T],
) (total uint32, err error) {
	c := make(chan *Node, batchSize)
	wg, ctx := errgroup.WithContext(ctx)
	// load node from tree
	wg.Go(func() error {
		defer close(c)
		return t.GenerateNode(c)
	})
	// dump data to database
	wg.Go(func() error {
		total = 0
		buffer := make([]*T, 0, batchSize)
		flush := func() error {
			if len(buffer) == 0 {
				return nil
			}
			if err := db.WithContext(ctx).Table(table).CreateInBatches(buffer, batchSize).Error; err != nil {
				return errors.WithStack(err)
			}
			buffer = buffer[:0]
			return nil
		}
		for node := range c {
			buffer = append(buffer, build(node, total))
			total += 1
			if len(buffer) >= batchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		return flush()
	})
	err = wg.Wait()
	return
}

// dumpMetas 把整棵树的 API 元信息写入指定表，记录由 build 构造函数决定。
func dumpMetas[T any](
	t *Tree, ctx context.Context, db *database.DB, table string, batchSize int, build metaRecordBuilder[T],
) (total uint32, err error) {
	c := make(chan *api.HttpApiMeta, batchSize)
	wg, ctx := errgroup.WithContext(ctx)
	// load meta from tree
	wg.Go(func() error {
		// GenerateApiMeta 在遍历结束后自行关闭通道，此处不能重复关闭
		return t.GenerateApiMeta(c)
	})
	// dump data to database
	wg.Go(func() error {
		total = 0
		buffer := make([]*T, 0, batchSize)
		flush := func() error {
			if len(buffer) == 0 {
				return nil
			}
			if err := db.WithContext(ctx).Table(table).CreateInBatches(buffer, batchSize).Error; err != nil {
				return errors.WithStack(err)
			}
			buffer = buffer[:0]
			return nil
		}
		for meta := range c {
			buffer = append(buffer, build(meta))
			total += 1
			if len(buffer) >= batchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		return flush()
	})
	err = wg.Wait()
	return
}

// LoadToTree 从 head 快照表加载最新一份树。
// head 表位于 PostgreSQL core 库且只保存一份完整快照，因此无需按批次过滤，直接按 sequence 遍历即可；
// 表为空时返回 (nil, 0, nil)，由调用方决定如何初始化空树。
// 节点类型与键都随快照保存，租户节点按普通节点原样重建，租户隔离不因进程重启而丢失。
//
// 读取在只读 REPEATABLE READ 事务中完成：多条 SELECT 属于同一快照，
// 不会因为并发的 head 替换事务提交而重建出「半新半旧」的树；只读事务不阻塞写入。
//
// 参数：
//   - ctx: 上下文，用于控制加载过程的取消与超时
//   - db: 数据来源数据库连接（core 库）
//   - batchSize: 每批读取的数据条数
//
// 返回值：
//   - tree: 重建得到的 API 树；head 为空时为 nil
//   - batch: 快照所属批次号；head 为空时为 0
//   - err: 读取数据、解析特征值或重建树时遇到的任何错误
func LoadToTree(ctx context.Context, db *database.DB, batchSize int) (tree *Tree, batch uint32, err error) {
	var loaded *Tree
	// rows 用于区分「head 为空」与「head 正常包含节点」，避免把空通道误判成零值节点树
	var rows int64
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		c := make(chan NodeMeta, batchSize)
		wg, loadCtx := errgroup.WithContext(ctx)
		wg.Go(func() error {
			defer close(c)
			var buffer []*api.HttpApiNodeHead
			return tx.WithContext(loadCtx).
				Table((&api.HttpApiNodeHead{}).TableName()).
				Order("sequence").
				FindInBatches(&buffer, batchSize, func(_ *database.DB, _ int) error {
					for _, data := range buffer {
						if batch == 0 {
							batch = data.Batch
						}
						meta, err := nodeMetaFromRow(data)
						if err != nil {
							return err
						}
						rows++
						select {
						case c <- meta:
						case <-loadCtx.Done():
							return loadCtx.Err()
						}
					}
					buffer = buffer[:0]
					return nil
				}).Error
		})
		wg.Go(func() error {
			var buildErr error
			loaded, buildErr = NewFromChan(c)
			return buildErr
		})
		return wg.Wait()
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	if rows == 0 {
		return nil, 0, nil
	}
	// 从数据库还原的树必须带回批次，否则后续导出会落到错误的批次
	loaded.batch = convertBatchToTime(batch)
	return loaded, batch, nil
}

// nodeMetaFromRow 把数据库节点行还原为用于重建树的 NodeMeta。
// 聚类统计特征以十进制大整数字符串存储，解析失败说明该行已损坏，直接返回错误。
func nodeMetaFromRow(data *api.HttpApiNodeHead) (NodeMeta, error) {
	childsPopularityN, ok := big.NewInt(0).SetString(data.ChildsPopularityN, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsPopularityN, data.Batch, data.Sequence)
	}
	childsPopularityLS, ok := big.NewInt(0).SetString(data.ChildsPopularityLineSum, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsPopularityLineSum, data.Batch, data.Sequence)
	}
	childsPopularitySS, ok := big.NewInt(0).SetString(data.ChildsPopularitySquareSum, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsPopularitySquareSum, data.Batch, data.Sequence)
	}
	childsDispersionN, ok := big.NewInt(0).SetString(data.ChildsDispersionN, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsDispersionN, data.Batch, data.Sequence)
	}
	childsDispersionLS, ok := big.NewInt(0).SetString(data.ChildsDispersionLineSum, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsDispersionLineSum, data.Batch, data.Sequence)
	}
	childsDispersionSS, ok := big.NewInt(0).SetString(data.ChildsDispersionSquareSum, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsDispersionSquareSum, data.Batch, data.Sequence)
	}
	childsConcentrationN, ok := big.NewInt(0).SetString(data.ChildsConcentrationN, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsConcentrationN, data.Batch, data.Sequence)
	}
	childsConcentrationLS, ok := big.NewInt(0).SetString(data.ChildsConcentrationLineSum, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsConcentrationLineSum, data.Batch, data.Sequence)
	}
	childsConcentrationSS, ok := big.NewInt(0).SetString(data.ChildsConcentrationSquareSum, 10)
	if !ok {
		return NodeMeta{}, errors.Newf(`Bad big int %s WHERE batch = %d AND sequence = %d`, data.ChildsConcentrationSquareSum, data.Batch, data.Sequence)
	}
	return NodeMeta{
		ID:       data.ID,
		NType:    data.NType,
		VType:    data.VType,
		Key:      data.Key,
		Depth:    data.Depth,
		Hits:     data.Hits,
		Variants: bitmap.FromBytes(data.Variants),
		ChildsPopularity: &ml.BrichClusterFeature{
			N:         childsPopularityN,
			LineSum:   childsPopularityLS,
			SquareSum: childsPopularitySS,
		},
		ChildsDispersion: &ml.BrichClusterFeature{
			N:         childsDispersionN,
			LineSum:   childsDispersionLS,
			SquareSum: childsDispersionSS,
		},
		ChildsConcentration: &ml.BrichClusterFeature{
			N:         childsConcentrationN,
			LineSum:   childsConcentrationLS,
			SquareSum: childsConcentrationSS,
		},
		CreateTime:  data.CreateTime,
		LastHitTime: data.LastHitTime,
	}, nil
}
