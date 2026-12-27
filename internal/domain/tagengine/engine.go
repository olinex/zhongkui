package tagengine

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-policy-agent/opa/v1/rego"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// Engine 基于 OPA 的标签识别引擎。
// 规则按（Tenant, Model, Kind）分组加载并编译缓存，对结构体实例评估产出标签
// 或提取客户端 / 用户标识。引擎实现 hotsync.Reconciler，只负责本地缓存收敛；
// 规则变更的发布与订阅统一由配置变更总线承担。
// Engine 并发安全，rego.PreparedEvalQuery 可并发评估。
//
// 第三方数据源采用按租户池（vtab.Pools）：各租户独立持有自己的
// SQLitePool，vtable 以裸名注册。求值前引擎按目标实例的租户解析对应池并绑定到
// 求值 ctx（WithDatasourcePool），sqlite.query builtin 从中读取，故 rego 规则可直接
// 引用裸名、无需租户前缀。未绑定 pools 时引擎不提供第三方数据源查询。
type Engine struct {
	// db core 库连接，用于读取标签规则。
	db *database.DB
	// logger 日志记录器。
	logger *logging.Logger
	// pools 按租户隔离的第三方数据源池（nil 时不提供第三方数据源查询）。
	pools *vtab.Pools
	// s3Loader S3 加密对象读取器（nil 时不支持 crypto.reveal 读取 S3Crypto 字段）。
	s3Loader S3ObjectLoader
	// key: groupKey(string) → *compiledGroup
	cache sync.Map
	// s3CryptoMaxBytes S3Crypto 字段正文读取上限（字节），超限报错。
	s3CryptoMaxBytes int64
}

// tagRuleKinds 引擎参与分组缓存的全部规则类别：标签规则与两类身份规则。
// 三类规则各自独立编译成组，缓存失效按类别逐一进行。
var tagRuleKinds = []models.TagRuleKind{
	models.TagRuleKindTag,
	models.TagRuleKindClientIdentity,
	models.TagRuleKindUserIdentity,
}

// groupKey 计算分组的缓存键。
// 租户参与分组键，不同租户的规则组互不串扰；kind 参与分组键，同一租户同一模型下的
// 标签组与两类身份组各自独立编译、互不复用。
// 模型取全局模型键：分组键由反射推导的任意目标模型键构成，不要求调用方先收窄。
func groupKey(tenant string, model models.ModelKey, kind models.TagRuleKind) string {
	return fmt.Sprintf(`%s:%s:%s`, tenant, model, kind)
}

// EngineOption 是 Engine 的函数式配置选项。
type EngineOption func(*Engine)

// NewEngine 创建标签识别引擎，绑定 core 数据库读取规则。
// 可选通过 variadic 选项注入第三方数据源按租户池（WithDatasourcePools）与
// 敏感字段运行时（WithSensitiveRuntime）等。
func NewEngine(db *database.DB, logger *logging.Logger, opts ...EngineOption) *Engine {
	engine := &Engine{
		db:     db,
		logger: logger,
	}
	for _, opt := range opts {
		opt(engine)
	}
	return engine
}

// WithDatasourcePools 注入按租户隔离的第三方数据源池，供求值路径将各租户池
// 绑定到求值 ctx 以供 sqlite.query 查询裸名 vtable。
func WithDatasourcePools(pools *vtab.Pools) EngineOption {
	return func(e *Engine) {
		e.pools = pools
	}
}

// WithSensitiveRuntime 注入敏感字段解密运行时：S3 对象读取器与正文大小上限。
// loader 为 nil 时不支持 crypto.reveal 读取 S3Crypto 字段，Crypto 字段不受影响。
func WithSensitiveRuntime(loader S3ObjectLoader, maxBytes int64) EngineOption {
	return func(e *Engine) {
		e.s3Loader = loader
		e.s3CryptoMaxBytes = maxBytes
	}
}

// RuntimeContext 返回绑定了敏感字段解密运行时的 ctx。
// 未注入 S3 读取器时原样返回；供引擎识别、视图 dry-run 与样例校验复用同一运行时。
func (e *Engine) RuntimeContext(ctx context.Context) context.Context {
	if e.s3Loader == nil {
		return ctx
	}
	return WithSensitiveRuntimeContext(ctx, e.s3Loader, e.s3CryptoMaxBytes)
}

// getRulesFromDB 返回指定租户下该模型该类别启用的规则。
func (e *Engine) getRulesFromDB(ctx context.Context, tenant string, model models.ModelKey, kind models.TagRuleKind) ([]*tag.TagRule, error) {
	var rules []*tag.TagRule
	if err := e.db.WithContext(ctx).
		Where("tenant_name = ? AND model = ? AND kind = ? AND enabled = ?", tenant, model, kind, true).
		Find(&rules).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return rules, nil
}

// loadGroup 加载并编译指定租户下该模型该类别的规则组（带缓存）。
// 参数取全局模型键：目标模型由反射推导，未注册模型自然查无规则（空组降级）。
// 组级编译的查询路径由 kind 决定（见 regoContractFor）。
func (e *Engine) loadGroup(ctx context.Context, tenant string, model models.ModelKey, kind models.TagRuleKind) (*compiledGroup, error) {
	key := groupKey(tenant, model, kind)
	if cached, ok := e.cache.Load(key); ok {
		return cached.(*compiledGroup), nil
	}
	rules, err := e.getRulesFromDB(ctx, tenant, model, kind)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	group, err := CompileGroupWithQuery(ctx, rules, RegoQueryFor(kind))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	e.cache.Store(key, group)
	return group, nil
}

// Recognize 对目标结构体实例执行标签识别，返回命中的标签集合（去重排序）。
// 规则组按目标实例的租户隔离加载；无租户字段时回退到未归属租户规则。
// 使用组级合并查询进行单次评估，适合高吞吐热路径；不返回命中的规则名。
// 求值前按目标实例租户解析第三方数据源池并绑定到求值 ctx（若引擎已注入 pools）。
// 埋点口径：每个受检记录只记一次 evaluations（命中 / 未命中 / 出错）与一次耗时；
// 命中时另记 findings（标签数）与 rule_hit_share（命中规则数占组内规则数）；
// 无规则组不构成受检单元，只记 skips{no_rules}。
func (e *Engine) Recognize(ctx context.Context, target any) ([]string, error) {
	start := time.Now()
	tenant := extractTenant(target)
	ev := metrics.TagEvent{Event: metrics.Event{Tenant: tenant, Domain: models.IdentificationDomainTag, Stage: metrics.StageRecognize}}
	// evaluated 标记本次是否构成受检单元：跳过不计入耗时样本
	evaluated := false
	defer func() {
		if !evaluated {
			return
		}
		metrics.Duration(ctx, ev, time.Since(start))
	}()

	targetType, err := utils.TypeKey(target)
	if err != nil {
		// 类型键只能由具名结构体推导，推导失败即「目标类型不支持」。
		evaluated = true
		recordError(ctx, ev)
		return nil, errors.WithStack(ErrUnsupportedTarget)
	}
	// 埋点记录模型键（与规则组查询同一取值）；后续规则组查询 / 敏感字段绑定按全局模型键传递，
	// 未注册模型在注册表查询处按未命中处理（既有降级语义），不做宽→窄收窄。
	ev.Model = models.ModelKey(targetType)
	group, err := e.loadGroup(ctx, tenant, models.ModelKey(targetType), models.TagRuleKindTag)
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return nil, errors.WithStack(err)
	}
	if group.group == nil {
		metrics.Skips(ctx, ev, metrics.SkipNoRules)
		return nil, nil
	}
	input, err := BuildInput(target)
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return nil, errors.WithStack(err)
	}
	ctx = e.withRevealContext(ctx, tenant, group)
	ctx = WithSensitiveTarget(e.RuntimeContext(ctx), models.ModelKey(targetType), target)
	tags, err := group.Recognize(ctx, rego.EvalInput(input))
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return nil, err
	}
	evaluated = true
	if len(tags) > 0 {
		hit := ev
		hit.Outcome = metrics.OutcomeHit
		metrics.Evaluations(ctx, hit)
		metrics.Findings(ctx, hit, int64(len(tags)))
		metrics.TagRuleHitShare(ctx, hit, ruleHitShare(len(tags), len(group.rules)))
		return tags, nil
	}
	miss := ev
	miss.Outcome = metrics.OutcomeMiss
	metrics.Evaluations(ctx, miss)
	return tags, nil
}

// RecognizeWithDetail 对目标结构体实例执行标签识别，并返回命中的规则名。
// 规则组按目标实例的租户隔离加载；逐规则评估，用于审计与调试场景。
// 求值前同样按租户解析并绑定第三方数据源池。
// 埋点口径与 Recognize 一致（受检单元只记一次 evaluations 与耗时），
// 额外逐条命中规则记 rule_hits（规则维度取命中规则自身的标识与名称），
// 命中时另记 tags_per_record（单条记录的标签数分布）。
func (e *Engine) RecognizeWithDetail(ctx context.Context, target any) (*GroupDetailResult, error) {
	start := time.Now()
	tenant := extractTenant(target)
	ev := metrics.TagEvent{Event: metrics.Event{Tenant: tenant, Domain: models.IdentificationDomainTag, Stage: metrics.StageRecognize}}
	// evaluated 标记本次是否构成受检单元：跳过不计入耗时样本
	evaluated := false
	defer func() {
		if !evaluated {
			return
		}
		metrics.Duration(ctx, ev, time.Since(start))
	}()

	targetType, err := utils.TypeKey(target)
	if err != nil {
		// 类型键只能由具名结构体推导，推导失败即「目标类型不支持」。
		evaluated = true
		recordError(ctx, ev)
		return nil, errors.WithStack(ErrUnsupportedTarget)
	}
	// 埋点记录模型键（与规则组查询同一取值）；后续规则组查询 / 敏感字段绑定按全局模型键传递，
	// 未注册模型在注册表查询处按未命中处理（既有降级语义），不做宽→窄收窄。
	ev.Model = models.ModelKey(targetType)
	group, err := e.loadGroup(ctx, tenant, models.ModelKey(targetType), models.TagRuleKindTag)
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return nil, errors.WithStack(err)
	}
	input, err := BuildInput(target)
	if err != nil {
		evaluated = true
		recordError(ctx, ev)
		return nil, errors.WithStack(err)
	}
	ctx = e.withRevealContext(ctx, tenant, group)
	ctx = WithSensitiveTarget(e.RuntimeContext(ctx), models.ModelKey(targetType), target)
	detail := group.RecognizeWithDetail(ctx, rego.EvalInput(input))
	evaluated = true
	if detail.Error != nil {
		recordError(ctx, ev)
		return detail, nil
	}
	if len(detail.Tags) > 0 {
		hit := ev
		hit.Outcome = metrics.OutcomeHit
		metrics.Evaluations(ctx, hit)
		metrics.Findings(ctx, hit, int64(len(detail.Tags)))
		metrics.TagRuleHitShare(ctx, hit, ruleHitShare(countMatchedRules(detail.Rules), len(detail.Rules)))
		metrics.TagTagsPerRecord(ctx, hit, int64(len(detail.Tags)))
		recordRuleHits(ctx, ev, detail.Rules)
		return detail, nil
	}
	miss := ev
	miss.Outcome = metrics.OutcomeMiss
	metrics.Evaluations(ctx, miss)
	return detail, nil
}

// RecognizeIdentities 对目标结构体实例执行两类身份规则识别，返回客户端标识与用户标识。
// 规则组按（租户, 模型, kind）分别加载：client_identity 组产出 ClientID，
// user_identity 组产出 UserID；该类别无启用规则时跳过，不构建对应求值。
// 输入文档只构建一次，两类规则共用；求值前按各自组的 crypto.reveal 声明绑定解密范围，
// 再绑定敏感字段目标（顺序与 Recognize 一致：敏感字段上下文会固化当前 ctx）。
// 标识值未定义 / 为空串 / 非字符串记为未命中（返回空串，不报错），由调用方按匿名兜底。
// 某类失败时保留另一类的成功结果，错误合并后返回，供调用方记录告警并继续入库。
// 本入口不新增指标埋点：身份提取的异常只走调用方告警日志。
func (e *Engine) RecognizeIdentities(ctx context.Context, target any) (IdentityValues, error) {
	var values IdentityValues
	targetType, err := utils.TypeKey(target)
	if err != nil {
		// 类型键只能由具名结构体推导，推导失败即「目标类型不支持」。
		return values, errors.WithStack(ErrUnsupportedTarget)
	}
	tenant := extractTenant(target)
	model := models.ModelKey(targetType)
	// identityGroup 一个待评估的身份规则组及其类别（决定结果写回字段与错误上下文）。
	type identityGroup struct {
		kind  models.TagRuleKind
		group *compiledGroup
	}
	groups := make([]identityGroup, 0, 2)
	var errs []error
	for _, kind := range []models.TagRuleKind{models.TagRuleKindClientIdentity, models.TagRuleKindUserIdentity} {
		group, err := e.loadGroup(ctx, tenant, model, kind)
		if err != nil {
			errs = append(errs, errors.WithStack(err))
			continue
		}
		// 空组（该类别无启用规则）直接跳过
		if group.group == nil {
			continue
		}
		groups = append(groups, identityGroup{kind: kind, group: group})
	}
	if len(groups) == 0 {
		return values, errors.Join(errs...)
	}
	input, err := BuildInput(target)
	if err != nil {
		errs = append(errs, errors.WithStack(err))
		return values, errors.Join(errs...)
	}
	for _, item := range groups {
		evalCtx := e.withRevealContext(ctx, tenant, item.group)
		evalCtx = WithSensitiveTarget(e.RuntimeContext(evalCtx), model, target)
		value, err := item.group.RecognizeIdentity(evalCtx, rego.EvalInput(input))
		if err != nil {
			errs = append(errs, errors.Wrapf(err, "recognize %s identity", item.kind))
			continue
		}
		switch item.kind {
		case models.TagRuleKindClientIdentity:
			values.ClientID = value
		case models.TagRuleKindUserIdentity:
			values.UserID = value
		}
	}
	return values, errors.Join(errs...)
}

// recordError 记录一次出错：受检单元的 evaluations 按 outcome=error 计数。
func recordError(ctx context.Context, ev metrics.TagEvent) {
	failed := ev
	failed.Outcome = metrics.OutcomeError
	metrics.Evaluations(ctx, failed)
}

// recordRuleHits 逐条记录命中规则的规则命中量：只统计有标签、未出错且带规则标识与名称的规则，
// 规则标识与名称作为属性输出，供 L2 计算规则集中度与规则活跃率。
func recordRuleHits(ctx context.Context, ev metrics.TagEvent, rules map[string]*RuleDetailResult) {
	for name, rule := range rules {
		if rule == nil || rule.Error != nil || len(rule.Tags) == 0 || rule.RuleID == 0 || name == "" {
			continue
		}
		ruleEv := ev
		ruleEv.RuleID = strconv.FormatUint(uint64(rule.RuleID), 10)
		ruleEv.RuleName = name
		metrics.RuleHits(ctx, ruleEv, 1)
	}
}

// ruleHitShare 返回标签域的规则命中占比：命中规则数占组内规则数的比例，上限为 1；
// total 为 0（无规则）时返回 0。
func ruleHitShare(matched, total int) float64 {
	if total <= 0 {
		return 0
	}
	return math.Min(1, float64(matched)/float64(total))
}

// countMatchedRules 统计逐规则结果中真正命中（有标签且未出错）的规则数。
func countMatchedRules(rules map[string]*RuleDetailResult) int {
	matched := 0
	for _, rule := range rules {
		if rule == nil || rule.Error != nil || len(rule.Tags) == 0 {
			continue
		}
		matched++
	}
	return matched
}

// withRevealContext 为识别求值绑定解密相关的安全边界：
//   - 第三方数据源池：按目标记录租户收敛 sqlite.query 的可查范围；
//   - 对象键授权器：S3Crypto 字段的对象键内租户必须等于目标记录租户；
//   - 解密字段范围：仅组内规则在写入期已授权的 crypto.reveal 字段可解密，
//     未声明字段一律拒绝（空集合即全拒绝），避免「规则写权限」等价于明文读取权限。
//
// 必须在 WithSensitiveTarget 之前调用：敏感字段上下文会把当前 ctx 固化进去，
// 之后绑定运行时 / 授权器不会生效。
func (e *Engine) withRevealContext(ctx context.Context, tenant string, group *compiledGroup) context.Context {
	ctx = e.withTenantPool(ctx, tenant)
	ctx = WithS3ObjectAuthorizer(ctx, TenantObjectAuthorizer(tenant))
	return WithRevealFieldScope(ctx, group.RevealFields())
}

// TenantObjectAuthorizer 构造「对象键须属于指定租户」的授权判定。
// 对象键末段以「{tenant}.」开头（约定见 internal/pkg/s3/key.go），
// 租户为空或键无法解析时一律拒绝（fail-closed）。
//
// 参数:
//   - tenant: 本次求值允许读取的租户
//
// 返回:
//   - S3ObjectAuthorizer: 供引擎在读取对象前调用的判定函数
func TenantObjectAuthorizer(tenant string) S3ObjectAuthorizer {
	return func(objectKey string) error {
		if tenant == "" {
			return ErrObjectKeyNotAuthorized
		}
		keyTenant, ok := s3.ObjectKeyTenant(objectKey)
		if !ok || keyTenant != tenant {
			return ErrObjectKeyNotAuthorized
		}
		return nil
	}
}

// withTenantPool 若引擎已注入按租户池，则把该租户的 SQLitePool 绑定到
// ctx，供求值 sqlite.query 查询该租户的裸名 vtable；未注入或解析失败时原样返回
// ctx（sqlite.query 将报未绑池）。
func (e *Engine) withTenantPool(ctx context.Context, tenant string) context.Context {
	if e.pools == nil {
		return ctx
	}
	return WithDatasourcePool(ctx, e.pools.Pool(tenant))
}

// Invalidate 失效指定租户该模型下全部 kind（标签与两类身份）的分组缓存。
// 变更总线键仍为 tenant:model，故一条变更信号需要收敛该模型下全部类别的缓存；
// 规则写入路径（创建/更新/删除/启用切换）后必须调用以保证一致性。
func (e *Engine) Invalidate(tenant string, model models.ModelKey) {
	for _, kind := range tagRuleKinds {
		e.cache.Delete(groupKey(tenant, model, kind))
	}
}

// InvalidateAll 失效全部分组的已编译查询缓存。
func (e *Engine) InvalidateAll() {
	e.cache.Range(func(k, _ any) bool {
		e.cache.Delete(k)
		return true
	})
}

// Name 返回收敛器名称，用于总线日志与状态上报标识。
func (e *Engine) Name() string {
	return "tagrule"
}

// Reconcile 收敛指定键的本地编译缓存。
// key 为空表示全量信号，失效全部缓存（InvalidateAll）；key 形如 "tenant:model"
// 表示精准信号，失效该租户该模型下全部 kind 的分组缓存（Invalidate）；键无法解析时
// 记录告警并回退全量失效，保证任何异常信号都不会遗漏收敛。
func (e *Engine) Reconcile(ctx context.Context, key string) error {
	if key == "" {
		e.InvalidateAll()
		return nil
	}
	tenant, model, ok := splitChangeKey(key)
	if !ok {
		e.logger.Ctx(ctx).Warnf("tagrule reconcile key %q unparsable, fallback to invalidate all", key)
		e.InvalidateAll()
		return nil
	}
	e.Invalidate(tenant, model)
	return nil
}

// 标签规则配置域在统一变更总线（internal/pkg/hotsync）上的收敛键契约：
// 写路径在 DB 提交后以 ChangeKey 生成形如 "tenant:model" 的精准键发布变更信号，
// 订阅端用 splitChangeKey 解析后交由 Engine 的缓存失效逻辑处理。
// etcd 监听与广播均由统一变更总线承载，本文件只承载键的编码与解析。

// ChangeKey 返回标签规则的精准收敛键，形如 "tenant:model"。
// 写路径在 DB 提交后以该键发布变更信号，订阅端据此只失效单个分组的编译缓存。
// 分隔符必须取 ":"：model 是完整类型键（如
// zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），内部含 "/"。
func ChangeKey(tenant string, model models.TaggableModelKey) string {
	return tenant + ":" + string(model)
}

// splitChangeKey 把精准收敛键解析为租户与模型键。
// 键来自统一变更总线（不保证发布方一定写入子集取值），故按全局模型键解析，
// 交由缓存失效侧按字符串精确匹配；缺少分隔符或任一段为空时返回 false，由调用方回退全量失效。
func splitChangeKey(key string) (string, models.ModelKey, bool) {
	tenant, model, ok := strings.Cut(key, ":")
	if !ok || tenant == "" || model == "" {
		return "", "", false
	}
	return tenant, models.ModelKey(model), true
}
