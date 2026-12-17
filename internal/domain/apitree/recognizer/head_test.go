package recognizer

import (
	"context"
	"net/url"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// testTenant 是 head 快照用例统一使用的租户名。
const testTenant = "tenant-a"

// buildTestTree 构造一棵含单条 API 的内存树，不写库，供 head 快照用例复用。
func buildTestTree(t *testing.T, cfg *Config, at time.Time, path string) *apithttp.Tree {
	t.Helper()
	return buildTenantTree(t, cfg, at, path, testTenant)
}

// buildTenantTree 构造一棵按租户分区的内存树：每个租户各有一条相同的 API 路径。
func buildTenantTree(t *testing.T, cfg *Config, at time.Time, path string, tenants ...string) *apithttp.Tree {
	t.Helper()
	parsed, err := url.Parse("https://api.example.com" + path)
	if err != nil {
		t.Fatalf("parse url failed: %v", err)
	}
	tree := apithttp.NewTree(at)
	tree.SetBatch(at)
	transports := make(chan *apithttp.Transport, len(tenants))
	for _, tenant := range tenants {
		transports <- &apithttp.Transport{
			Tenant:         tenant,
			Method:         "GET",
			UrlParsed:      parsed,
			StatusCode:     200,
			ReqHeaderNames: []string{"UserAgent"},
			ReqTime:        at,
		}
	}
	close(transports)
	if err := tree.AppendTransports(transports, cfg.Similarity()); err != nil {
		t.Fatalf("append transports failed: %v", err)
	}
	if err := tree.Merge(cfg.Similarity()); err != nil {
		t.Fatalf("merge tree failed: %v", err)
	}
	return tree
}

// TestHeadSnapshotSurvivesHistoryExpiry 验证历史批次被 TTL 清空后，
// head 快照仍保留上一份完整树，且下一轮学习以 head 为源继续生长。
func TestHeadSnapshotSurvivesHistoryExpiry(t *testing.T) {
	Convey("历史批次过期不影响 head 快照", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		raw := testdb.Raw(t)
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		logger, err := logging.NewDebugLogger()
		So(err, ShouldBeNil)
		ctx := context.Background()
		engine := New(cfg)
		learner := NewLearner(core, raw, logger, cfg, engine, nil)

		now := time.Now().UTC()
		firstBatch := apithttp.BatchOf(now)
		firstAt := apithttp.BatchTime(firstBatch)
		So(raw.Create(newStoredTransport(firstAt.Add(-10*time.Minute), "/users/123")).Error, ShouldBeNil)
		So(learner.Learn(ctx, now), ShouldBeNil)

		head, has, err := apithttp.HeadBatch(ctx, core)
		So(err, ShouldBeNil)
		So(has, ShouldBeTrue)
		So(head, ShouldEqual, firstBatch)

		// 模拟分区 TTL 到期：历史批次表被整体清空，head 必须不受影响
		So(raw.Exec("TRUNCATE TABLE "+(&api.HttpApiNode{}).TableName()).Error, ShouldBeNil)
		So(raw.Exec("TRUNCATE TABLE "+(&api.HttpApiMeta{}).TableName()).Error, ShouldBeNil)

		next := now.Add(time.Hour)
		nextBatch := apithttp.BatchOf(next)
		nextAt := apithttp.BatchTime(nextBatch)
		So(raw.Create(newStoredTransport(nextAt.Add(-10*time.Minute), "/orders/456")).Error, ShouldBeNil)
		So(learner.Learn(ctx, next), ShouldBeNil)

		head, has, err = apithttp.HeadBatch(ctx, core)
		So(err, ShouldBeNil)
		So(has, ShouldBeTrue)
		So(head, ShouldEqual, nextBatch)

		// 上一轮学到的路径仍应存在于 head 中（树从 head 继续生长，而非从空树重建）
		var keys []string
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("batch = ?", nextBatch).
			Pluck("key", &keys).Error, ShouldBeNil)
		So(keys, ShouldContain, "users")
		So(keys, ShouldContain, "orders")
	})
}

// TestDumpHeadAtomicallyReplacesSnapshot 验证 head 只保留最新一份完整快照：
// 连续写入两个批次后，旧批次不残留。
func TestDumpHeadAtomicallyReplacesSnapshot(t *testing.T) {
	Convey("DumpHead 原子替换 head 快照", t, func() {
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		ctx := context.Background()

		firstAt := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
		first := buildTestTree(t, cfg, firstAt, "/users/123")
		nodes, metas, err := first.DumpHead(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)
		So(nodes, ShouldBeGreaterThan, uint32(0))
		So(metas, ShouldBeGreaterThan, uint32(0))

		// 快照写入时按前序深度计算租户：根为空串，租户节点及其后代均为该租户名；
		// childs_count 同样按内存树固化为直接子节点数量
		var rootRow struct {
			Tenant      string
			ChildsCount int64
		}
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Select("tenant", "childs_count").
			Where("n_type = ?", models.NodeTypeRoot).
			Take(&rootRow).Error, ShouldBeNil)
		So(rootRow.Tenant, ShouldEqual, "")
		So(rootRow.ChildsCount, ShouldEqual, 1)

		var tenantRow struct {
			Key         string
			Tenant      string
			ChildsCount int64
		}
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Select("key", "tenant", "childs_count").
			Where("n_type = ?", models.NodeTypeTenant).
			Take(&tenantRow).Error, ShouldBeNil)
		So(tenantRow.Key, ShouldEqual, testTenant)
		So(tenantRow.Tenant, ShouldEqual, testTenant)
		So(tenantRow.ChildsCount, ShouldEqual, 1)

		var descendantCount int64
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("tenant = ? AND n_type NOT IN ?", testTenant, []int64{int64(models.NodeTypeRoot), int64(models.NodeTypeTenant)}).
			Count(&descendantCount).Error, ShouldBeNil)
		So(descendantCount, ShouldBeGreaterThan, int64(0))

		secondAt := firstAt.Add(time.Hour)
		second := buildTestTree(t, cfg, secondAt, "/orders/456")
		_, _, err = second.DumpHead(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)

		var oldCount int64
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("batch = ?", first.Batch()).
			Count(&oldCount).Error, ShouldBeNil)
		So(oldCount, ShouldEqual, 0)

		var newCount int64
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("batch = ?", second.Batch()).
			Count(&newCount).Error, ShouldBeNil)
		So(newCount, ShouldBeGreaterThan, int64(0))

		// 交换后 staging 中应是上一份快照，并已被清空
		var staged int64
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHeadStaging{}).TableName()).
			Count(&staged).Error, ShouldBeNil)
		So(staged, ShouldEqual, 0)
	})
}

// TestDumpHeadFailureKeepsPreviousSnapshot 验证 head 替换是单事务提交：
// 写入失败（context 已取消）时事务整体回滚，上一份快照保持完整。
func TestDumpHeadFailureKeepsPreviousSnapshot(t *testing.T) {
	Convey("DumpHead 失败不改变上一份 head 快照", t, func() {
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		ctx := context.Background()

		firstAt := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
		first := buildTestTree(t, cfg, firstAt, "/users/123")
		_, _, err := first.DumpHead(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)

		secondAt := firstAt.Add(time.Hour)
		second := buildTestTree(t, cfg, secondAt, "/orders/456")
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, _, err = second.DumpHead(canceled, core, cfg.BatchSize)
		So(err, ShouldNotBeNil)

		var firstCount int64
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("batch = ?", first.Batch()).
			Count(&firstCount).Error, ShouldBeNil)
		So(firstCount, ShouldBeGreaterThan, int64(0))

		var secondCount int64
		So(core.WithContext(ctx).
			Table((&api.HttpApiNodeHead{}).TableName()).
			Where("batch = ?", second.Batch()).
			Count(&secondCount).Error, ShouldBeNil)
		So(secondCount, ShouldEqual, 0)
	})
}

// TestHeadSnapshotTenantIsolation 验证 head 快照往返保留租户分区：
// 含租户 A/B 相同路径的树经 DumpHead 落库、LoadToTree 重建后，
// 两个租户节点与各自子树都在，跨租户匹配仍返回未识别，元信息 Tenant 正确。
func TestHeadSnapshotTenantIsolation(t *testing.T) {
	Convey("head 快照往返保留租户隔离", t, func() {
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		ctx := context.Background()

		at := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
		tree := buildTenantTree(t, cfg, at, "/users/123", "tenant-a", "tenant-b")
		nodes, metas, err := tree.DumpHead(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)
		So(nodes, ShouldBeGreaterThan, uint32(0))
		So(metas, ShouldEqual, uint32(2))

		loaded, batch, err := apithttp.LoadToTree(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)
		So(loaded, ShouldNotBeNil)
		So(batch, ShouldEqual, tree.Batch())

		// 重建后的树仍含两个租户节点，各自挂着独立的端点子树
		tenants := make(map[string]*apithttp.Node, 2)
		endpoints := 0
		nodeChan := make(chan *apithttp.Node, 100)
		So(loaded.GenerateNode(nodeChan), ShouldBeNil)
		close(nodeChan)
		for node := range nodeChan {
			switch node.NType {
			case models.NodeTypeTenant:
				tenants[node.Key] = node
			case models.NodeTypeEndpoint:
				So(node.Parent, ShouldNotBeNil)
				So(node.Parent.NType, ShouldEqual, models.NodeTypeTenant)
				endpoints++
			}
		}
		So(len(tenants), ShouldEqual, 2)
		So(tenants["tenant-a"], ShouldNotBeNil)
		So(tenants["tenant-b"], ShouldNotBeNil)
		So(endpoints, ShouldEqual, 2)

		parsed, err := url.Parse("https://api.example.com/users/123")
		So(err, ShouldBeNil)
		newMatchTransport := func(tenant string) *apithttp.Transport {
			return &apithttp.Transport{
				Tenant:         tenant,
				Method:         "GET",
				UrlParsed:      parsed,
				StatusCode:     200,
				ReqHeaderNames: []string{"UserAgent"},
				ReqTime:        at,
			}
		}
		metaA, _, same, err := loaded.MatchTransport(newMatchTransport("tenant-a"), cfg.Similarity())
		So(err, ShouldBeNil)
		So(same, ShouldBeTrue)
		So(metaA, ShouldNotBeNil)
		So(metaA.Tenant, ShouldEqual, "tenant-a")

		metaB, _, same, err := loaded.MatchTransport(newMatchTransport("tenant-b"), cfg.Similarity())
		So(err, ShouldBeNil)
		So(same, ShouldBeTrue)
		So(metaB, ShouldNotBeNil)
		So(metaB.Tenant, ShouldEqual, "tenant-b")
		// 相同路径在不同租户下是不同的 API（方法节点各自独立）
		So(metaA.ID, ShouldNotEqual, metaB.ID)

		// 快照中不存在的租户不会命中任何已有租户的子树
		metaC, _, same, err := loaded.MatchTransport(newMatchTransport("tenant-c"), cfg.Similarity())
		So(err, ShouldBeNil)
		So(metaC, ShouldBeNil)
		So(same, ShouldBeFalse)

		// head 元信息中的 Tenant 与该 API 所属租户一致
		var tenantNames []string
		So(core.WithContext(ctx).
			Table((&api.HttpApiMetaHead{}).TableName()).
			Where("batch = ?", batch).
			Distinct().
			Order("tenant").
			Pluck("tenant", &tenantNames).Error, ShouldBeNil)
		So(tenantNames, ShouldResemble, []string{"tenant-a", "tenant-b"})
	})
}

// TestHeadSnapshotRestoresNodeTimes 验证 head 快照往返保留节点时间：
// 每次从 head 重建树必须还原创建时间与最近命中时间，
// 否则加载后的节点时间为零值，界面会展示 0001-01-01 这类无意义日期。
func TestHeadSnapshotRestoresNodeTimes(t *testing.T) {
	Convey("head 快照往返保留节点时间", t, func() {
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		ctx := context.Background()

		at := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
		tree := buildTestTree(t, cfg, at, "/users/123")
		_, _, err := tree.DumpHead(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)

		loaded, _, err := apithttp.LoadToTree(ctx, core, cfg.BatchSize)
		So(err, ShouldBeNil)
		So(loaded, ShouldNotBeNil)

		nodeChan := make(chan *apithttp.Node, 100)
		So(loaded.GenerateNode(nodeChan), ShouldBeNil)
		close(nodeChan)
		checked := 0
		for node := range nodeChan {
			if node.NType != models.NodeTypeMethod {
				continue
			}
			checked++
			So(node.CreateTime.Equal(at), ShouldBeTrue)
			So(node.LastHitTime.Equal(at), ShouldBeTrue)
		}
		So(checked, ShouldBeGreaterThan, 0)
	})
}
