package demo

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/creasty/defaults"
	"gorm.io/datatypes"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

const (
	// rawBatchSize 是 raw 库批量写入的每批行数。
	// 流量表列数很多（如 http_transports 约 250 列），驱动把整批行展开进同一条 INSERT：
	// 单条语句过大时服务端会在数据阶段失步（UNEXPECTED_PACKET_FROM_CLIENT）；
	// 同时单条 INSERT 的服务端内存随行数增长——实测 5 行约 17MiB、20 行约 67MiB，
	// 3.5GiB 的开发实例会在后台 merge 高峰因此报内存超限。
	// 取 10 行兼顾写入次数（语句数）与单次查询的内存占用。
	rawBatchSize = 10
	// rawStackBatchSize 是网络协议栈的每批行数：该表只有 17 列、头部为短 JSON，
	// 单批 200 行的语句仍然很小，可显著减少写入往返（每条 HTTP 传输产生 4 层记录）。
	rawStackBatchSize = 200
	// rawDeleteStatement 是 raw 库按租户清理的语句模板。
	//
	// ClickHouse 的 ALTER TABLE ... DELETE 默认是异步 mutation：语句返回时数据可能仍在，
	// 紧接着的审计会误报残留。SETTINGS mutations_sync = 2 要求语句等待本副本（含该语句
	// 涉及的副本）上的 mutation 执行完毕再返回，使「删除成功」与「数据已不可见」对齐。
	rawDeleteStatement = "ALTER TABLE %s DELETE WHERE tenant = ? SETTINGS mutations_sync = 2"
)

// rawTenantTables 是 raw 库中按租户隔离、需要随租户一并清理的表。
var rawTenantTables = []string{
	"http_transports",
	"http2_transports",
	"packet_ipv4_tcps",
	"packet_ipv6_tcps",
	"network_stacks",
	"tag_summings",
	"dimension_summings",
}

// rawRetryBackoffs 是内存压力重试的退避时长：下标即重试序号，长度即最大重试次数，
// 因而总共最多尝试 len(rawRetryBackoffs)+1 = 3 次。
var rawRetryBackoffs = []time.Duration{2 * time.Second, 5 * time.Second}

// rawMemoryPressureMarkers 是 ClickHouse 内存压力错误的特征文本，比较时统一转小写。
var rawMemoryPressureMarkers = []string{"memory_limit_exceeded", "memory limit exceeded"}

// isMemoryPressure 判断错误是否由 ClickHouse 内存压力引起（大小写不敏感）。
func isMemoryPressure(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range rawMemoryPressureMarkers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// retryOnMemoryPressure 执行一次 ClickHouse 操作，仅在错误属于内存压力时有限重试，
// 返回实际尝试次数与最终错误。
//
// 开发实例内存受限（本机 3.5GiB），后台 merge / mutation 会短时占满内存，INSERT 与
// ALTER TABLE ... DELETE 会偶发 MEMORY_LIMIT_EXCEEDED；这类失败与数据和语句本身无关，
// 等待片刻即可能成功，故最多尝试 3 次（退避时长见 rawRetryBackoffs）。重试次数有限且
// 只针对内存压力，非内存压力错误立即返回，避免掩盖真实的写入/删除问题。
func retryOnMemoryPressure(ctx context.Context, op func() error) (int, error) {
	for attempt := 1; ; attempt++ {
		err := op()
		if err == nil {
			return attempt, nil
		}
		if !isMemoryPressure(err) || attempt > len(rawRetryBackoffs) {
			return attempt, err
		}
		// 退避期间尊重取消：调用方超时或中断时立即返回 ctx 错误，不再继续重试。
		timer := time.NewTimer(rawRetryBackoffs[attempt-1])
		select {
		case <-ctx.Done():
			timer.Stop()
			return attempt, ctx.Err()
		case <-timer.C:
		}
	}
}

// writeRaw 把流量样例批量写入 raw 库；空切片直接跳过，任一表写入失败即返回错误。
//
// 宽表（http_transports 约 250 列、TCP 报文表约 80 列）用较小的批，控制单条 INSERT 的
// 服务端内存；网络协议栈是窄表（17 列、头部为短 JSON），且每条 HTTP 传输都要 4 层，
// 行数最多，用较大的批以减少往返次数。
func writeRaw(ctx context.Context, raw *database.DB, p *Plan) error {
	if err := insertRawBatches(ctx, raw, p.HTTP, "HTTP transports", rawBatchSize); err != nil {
		return err
	}
	if err := insertRawBatches(ctx, raw, p.HTTP2, "HTTP/2 transports", rawBatchSize); err != nil {
		return err
	}
	if err := insertRawBatches(ctx, raw, p.TCP, "TCP packets", rawBatchSize); err != nil {
		return err
	}
	if err := insertRawBatches(ctx, raw, p.TCP6, "IPv6 TCP packets", rawBatchSize); err != nil {
		return err
	}
	return insertRawBatches(ctx, raw, p.Stacks, "network stacks", rawStackBatchSize)
}

// insertRawBatches 把一类流量样例按 batchSize 行一批写入 raw 库，空切片直接跳过。
//
// raw 库为 ClickHouse，下列写法由实测驱动行为决定：
//   - 自行控制分片而不是把整片交给 CreateInBatches：行数超过单批容量时它会再套一层事务，
//     ClickHouse 的执行会话无法承载「事务内多条插入」，会以 UNEXPECTED_PACKET_FROM_CLIENT 失败；
//   - 每批使用独立的会话与语句，避免语句状态跨批复用导致连接失步；
//   - 单批行数由调用方按表宽决定：列越多单条语句越大，越容易在内存紧张时失步；
//   - 每批 INSERT 在内存压力下有限重试（retryOnMemoryPressure），吸收开发实例的内存抖动。
func insertRawBatches[T any](ctx context.Context, raw *database.DB, rows []T, label string, batchSize int) error {
	if batchSize <= 0 {
		batchSize = rawBatchSize
	}
	for start := 0; start < len(rows); start += batchSize {
		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[start:end]
		attempts, err := retryOnMemoryPressure(ctx, func() error {
			// 第二个参数取本批实际行数，保证 GORM 只生成一条 INSERT 语句（不再套事务分级）。
			return raw.WithContext(ctx).CreateInBatches(batch, len(batch)).Error
		})
		if err != nil {
			return errors.Wrapf(err, "failed to write samples %d~%d of %s after %d attempts", start+1, end, label, attempts)
		}
	}
	return nil
}

// annotateTagProvenance 为演示流量回填「标签 → 规则」归属。
//
// 演示数据与传输一起直接写入 raw 库，不经过抓包标签识别流水线，因此不会带上识别阶段
// 写出的 TagRules。缺少归属的标签在传输详情里会被判定为历史数据，反馈入口提示
// 「重新识别后才能反馈」。这里按标签规则的产出声明（TagRulePlan.Tags）反查规则 ID，
// 以与识别阶段相同的结构（标签 → 规则 ID 集合）写入归属。
func annotateTagProvenance(p *Plan, seed *coreSeed) error {
	if p == nil || seed == nil {
		return nil
	}
	// 标签 → 产生该标签的规则 ID（同一标签可由多条规则产生）
	tagRuleIDs := make(map[string][]uint)
	for name, tags := range seed.tagRuleTags {
		ruleID, ok := seed.tagRuleIDs[name]
		if !ok {
			continue
		}
		for _, tag := range tags {
			tagRuleIDs[tag] = append(tagRuleIDs[tag], ruleID)
		}
	}
	if len(tagRuleIDs) == 0 {
		return nil
	}
	for tag, ids := range tagRuleIDs {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		deduped := ids[:1]
		for _, id := range ids[1:] {
			if id != deduped[len(deduped)-1] {
				deduped = append(deduped, id)
			}
		}
		tagRuleIDs[tag] = deduped
	}
	// marshalTagRules 只保留演示规则实际产出的标签：演示流量上的标签若没有对应规则，
	// 归属保持为空，与识别阶段的「识别不到归属」一致
	marshalTagRules := func(tags []string) (datatypes.JSON, error) {
		owned := make(map[string][]uint, len(tags))
		for _, tag := range tags {
			if ids, ok := tagRuleIDs[tag]; ok {
				owned[tag] = ids
			}
		}
		return network.MarshalTagRules(owned)
	}
	for _, row := range p.HTTP {
		if row == nil {
			continue
		}
		raw, err := marshalTagRules(row.Tags)
		if err != nil {
			return errors.WithStack(err)
		}
		row.TagRules = raw
	}
	for _, row := range p.HTTP2 {
		if row == nil {
			continue
		}
		raw, err := marshalTagRules(row.Tags)
		if err != nil {
			return errors.WithStack(err)
		}
		row.TagRules = raw
	}
	return nil
}

// apiTreeWindow 是演示流量进入 API 树的保留窗口：与树默认的 ClearTimeout（24 小时）一致。
// 更早的节点会被合并阶段清理，因此只把窗口内的传输追加进树，使聚合数据与保留策略一致。
const apiTreeWindow = 24 * time.Hour

// collectAPITreeTransports 收集进入 API 树的演示传输：只取保留窗口内的记录，
// 转换失败的行跳过并计入 skipped；返回顺序与入参一致，保证命中计数稳定。
func collectAPITreeTransports(rows []*network.HttpTransport, now time.Time) ([]*apithttp.Transport, int) {
	cutoff := now.Add(-apiTreeWindow)
	out := make([]*apithttp.Transport, 0, len(rows))
	skipped := 0
	for _, row := range rows {
		if row == nil || row.CreatedAt.Before(cutoff) {
			continue
		}
		tran, err := recognizer.ToTransport(recognizer.HTTP1Input(row))
		if err != nil {
			skipped++
			continue
		}
		out = append(out, tran)
	}
	return out, skipped
}

// rebuildAPITree 用演示流量重建 API 树 head 快照（Postgres 的 http_api_nodes_head /
// http_api_meta_head），并同步本进程的识别器快照。
//
// 不直接调用 Learner：它按小时批次推进，head 已对齐当前小时时会跳过，导致同一小时内
// 重复注入的演示租户在 API 聚合页完全没有数据。这里直接加载现有 head 树 → 追加保留窗口内
// 的全部演示传输 → 合并 → 原子写回 head，效果等价于「一次学习覆盖整个保留窗口」，因此 API
// 聚合的数据与演示 HTTP 流量严格对应（同一租户的 API、命中次数、状态码都来自这些流量）。
// 返回是否成功写回 head；失败只追加告警，不影响其余演示数据。
func rebuildAPITree(ctx context.Context, deps Deps, p *Plan, result *Result, now time.Time) bool {
	if deps.Core == nil {
		return false
	}
	var cfg recognizer.Config
	if err := defaults.Set(&cfg); err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-config-failed", map[string]any{"Err": err}))
		return false
	}
	transports, skipped := collectAPITreeTransports(p.HTTP, now)
	if len(transports) == 0 {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-no-traffic", nil))
		return false
	}
	if skipped > 0 {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-convert-skipped", map[string]any{"Count": skipped}))
	}
	batch := apithttp.BatchOf(now)
	tree, _, err := apithttp.LoadToTree(ctx, deps.Core, cfg.BatchSize)
	if err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-load-failed", map[string]any{"Err": err}))
		return false
	}
	if tree == nil {
		tree = apithttp.NewTree(apithttp.BatchTime(batch))
	}
	tree.SetBatch(apithttp.BatchTime(batch))
	// 通道容量取传输总数：一次性投递后关闭，避免消费端提前返回时发送方永久阻塞
	ch := make(chan *apithttp.Transport, len(transports))
	for _, tran := range transports {
		ch <- tran
	}
	close(ch)
	if err := tree.AppendTransports(ch, cfg.Similarity()); err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-append-failed", map[string]any{"Err": err}))
		return false
	}
	if err := tree.Merge(cfg.Similarity()); err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-merge-failed", map[string]any{"Err": err}))
		return false
	}
	nodes, metas, err := tree.DumpHead(ctx, deps.Core, cfg.BatchSize)
	if err != nil {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.apitree-dump-failed", map[string]any{"Err": err}))
		return false
	}
	if deps.Recognizer != nil {
		deps.Recognizer.Replace(&recognizer.Snapshot{Tree: tree, Batch: batch})
	}
	if deps.HotSync != nil {
		// 平台级变更（API 树快照全局重建），租户留空
		if err := deps.HotSync.Broadcast(ctx, hotsync.ScopeAPITree, "", recognizer.ChangeKey(batch), "demo-inject"); err != nil {
			result.Warnings = appendUnique(result.Warnings,
				translate.T("demo.warning.apitree-broadcast-failed", map[string]any{"Err": err}))
		}
	}
	if deps.Logger != nil {
		deps.Logger.Ctx(ctx).Infof("demo apitree rebuilt, batch=%d transports=%d nodes=%d metas=%d",
			batch, len(transports), nodes, metas)
	}
	return true
}

// apiMatcher 是 API 识别器的抽象，生产实现为 *recognizer.Recognizer。
type apiMatcher interface {
	Match(input recognizer.Input) (recognizer.Result, error)
}

// fillAPIAttribution 用识别结果回填流量上的 API 归属字段，返回成功匹配的条数。
// 未识别的流量保持空值（与入库阶段 apiStage 的语义一致：只记录识别所依据的批次）。
// 落库模型经 HTTP1Input 适配为引擎输入，与学习侧共用同一套字段口径。
func fillAPIAttribution(rows []*network.HttpTransport, matcher apiMatcher) (int, error) {
	matched := 0
	for _, row := range rows {
		if row == nil {
			continue
		}
		result, err := matcher.Match(recognizer.HTTP1Input(row))
		if err != nil {
			return matched, errors.Wrapf(err, "failed to identify API attribution for traffic %s", row.ID)
		}
		if result.Api == "" {
			continue
		}
		row.ApiID = result.ApiID
		row.Api = result.Api
		row.ApiConfidence = result.Confidence
		row.ApiBatch = result.Batch
		matched++
	}
	return matched, nil
}

// annotateAPI 为演示 HTTP 流量回填 API 归属，使 tag_summings 产出 api 维度的标签统计。
//
// 物化视图只在 INSERT 时触发，原地 UPDATE 不会补出 api 维度，因此流程是：
// 学习完成（识别器快照已含演示租户的树）→ 逐条匹配得到与 http_api_meta_head 同源的
// api 模板 / id / 置信度 / 批次 → 删除该租户已写入的 HTTP 明细与其派生聚合 → 带归属重新写入。
// 行 ID 保持不变，风险事件命中的 ids 与 API 元信息的 hits 仍与重写前一致。
func annotateAPI(ctx context.Context, deps Deps, p *Plan, result *Result, learned bool) error {
	if deps.Recognizer == nil {
		result.Skipped = appendUnique(result.Skipped, skipNoAPIRecognizer)
		return nil
	}
	if !learned {
		result.Skipped = appendUnique(result.Skipped, skipAPIAnnotationNoLearning)
		return nil
	}
	matched, err := fillAPIAttribution(p.HTTP, deps.Recognizer)
	if err != nil {
		return err
	}
	if matched == 0 {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.api-no-match", nil))
		return nil
	}
	tables := []string{"http_transports", "tag_summings", "dimension_summings"}
	if errs := purgeRawTables(ctx, deps.Raw, p.Tenant, tables); len(errs) > 0 {
		return errors.Join(errs...)
	}
	if err := insertRawBatches(ctx, deps.Raw, p.HTTP, "HTTP transports (with API attribution)", rawBatchSize); err != nil {
		return err
	}
	if matched < len(p.HTTP) {
		result.Warnings = appendUnique(result.Warnings, translate.T("demo.warning.api-partial-match", map[string]any{
			"Count": len(p.HTTP) - matched,
		}))
	}
	return nil
}

// purgeRawTenant 按租户清理 raw 库数据，返回各表的失败原因。
//
// ClickHouse 的删除是 mutation 而非普通 DELETE，GORM 的 Delete 不会生成对应语句，
// 故统一使用 ALTER TABLE ... DELETE WHERE；语句模板带 SETTINGS mutations_sync = 2，
// 返回时数据已删除（无需等待异步 mutation 收敛）。语句同样在内存压力下有限重试，
// 最终失败仍只记录原因，由调用方决定是否降级为警告。
func purgeRawTenant(ctx context.Context, raw *database.DB, tenant string) []error {
	return purgeRawTables(ctx, raw, tenant, rawTenantTables)
}

// purgeRawTables 按租户清理指定的 raw 表，逐表返回失败原因。
// 表名只能来自调用方的固定清单，不接受外部输入。
func purgeRawTables(ctx context.Context, raw *database.DB, tenant string, tables []string) []error {
	errs := make([]error, 0)
	for _, table := range tables {
		// 表名来自包内固定清单，不参与用户输入拼接。
		statement := fmt.Sprintf(rawDeleteStatement, table)
		if _, err := retryOnMemoryPressure(ctx, func() error {
			return raw.WithContext(ctx).Exec(statement, tenant).Error
		}); err != nil {
			errs = append(errs, errors.Wrapf(err, "failed to clean raw table %s", table))
		}
	}
	return errs
}
