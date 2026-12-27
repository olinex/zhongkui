package tagengine

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// DetectionSubject 标签事件规则的检测主体：一条规则的全部条件共用同一份模型、维度、维度值与标识细分开关。
// 主体由规则承载且创建后不可变，条件只描述在该主体上的判定口径；检测 SQL 的过滤与分组、
// 事件实例键、抑制指纹都由主体决定。
type DetectionSubject struct {
	// Model 可打标模型键过滤，空表示不限制
	Model models.TaggableModelKey
	// Dimension 标签维度过滤，空表示不限制
	Dimension models.Dimension
	// Item 标签维度具体值过滤，空表示维度值不限（事件按实际维度值分别成实例）
	Item string
	// SubdivideClientID 是否按客户端标识细分事件实例：开启后分组在（维度, item）之上叠加 client_id 轴，
	// 检测 SQL 的 SELECT 与 GROUP BY 增加 client_id 列，命中明细携带该标识值
	SubdivideClientID bool
	// SubdivideUserID 是否按用户标识细分事件实例：开启后叠加 user_id 轴。两个开关相互独立，可同时开启
	SubdivideUserID bool
}

// DetectionRule 一条标签事件规则的运行时形态：规则主体 + 规则头 + 条件集合，
// 由 core 库 tag_event_rules / tag_event_conditions 行或 dry-run 请求映射。
type DetectionRule struct {
	// Tenant 规则所属租户，同时作为检测 SQL 的租户过滤
	Tenant string
	// RuleID 规则 ID
	RuleID uint
	// RuleName 规则名称
	RuleName string
	// MatchAll 是否要求同一主体实例下全部条件均命中才触发
	MatchAll bool
	// SuppressWindow 规则级抑制窗口（纳秒），0 表示不抑制；引擎不参与判定，随规则透传给抑制环节
	SuppressWindow serializer.DurationNS
	// Subject 规则主体：全部条件共用的模型、维度、维度值与标识细分开关
	Subject DetectionSubject
	// Conditions 规则下的启用条件集合，其顺序即命中明细在同一实例内的输出顺序
	Conditions []DetectionCondition
}

// DetectionCondition 标签事件条件的运行时形态，只描述在规则主体上的判定口径：
// 窗口内命中次数超过阈值即视为该条件命中。租户、模型、维度、维度值与标识细分开关
// 由所属 DetectionRule 的主体承载，条件不冗余携带。
type DetectionCondition struct {
	// ConditionID 条件 ID
	ConditionID uint
	// ConditionName 条件名称
	ConditionName string
	// Window 时间窗口
	Window serializer.DurationNS
	// Threshold 阈值
	Threshold int
	// Expression 标签组合布尔表达式
	Expression string
}

// DetectionHit 标签事件检测查询结果行，按 (tenant, model, dimension, item[, client_id][, user_id]) 分组聚合。
// client_id / user_id 仅在规则主体开启对应标识细分时由检测 SQL 选出，否则为空串（该轴未参与分组）。
type DetectionHit struct {
	// ConditionID 命中分组所属条件的 ID
	ConditionID uint `gorm:"column:condition_id"`
	// Tenant 命中分组所属租户
	Tenant string `gorm:"column:tenant"`
	// Model 命中分组的可打标模型键
	Model models.TaggableModelKey `gorm:"column:model"`
	// Dimension 命中分组的标签维度
	Dimension models.Dimension `gorm:"column:dimension"`
	// Item 命中分组的标签维度具体值
	Item string `gorm:"column:item"`
	// ClientID 命中分组的客户端标识；规则主体未开启客户端标识细分时为空串
	ClientID string `gorm:"column:client_id"`
	// UserID 命中分组的用户标识；规则主体未开启用户标识细分时为空串
	UserID string `gorm:"column:user_id"`
	// Total 命中分组在时间窗口内的命中总次数
	Total uint64 `gorm:"column:total"`
	// IDs 该命中分组去重聚合后的原始记录 ID 列表（如 http_transports.id）
	IDs serializer.HexUUIDs `gorm:"column:ids"`
}

// TagEventRecord 标签事件记录识别结果，作为检测入库的持久化数据源或 dry-run 响应返回。
type TagEventRecord struct {
	// Tenant 事件所属租户
	Tenant string `json:"tenant"`
	// RuleID 触发事件的规则 ID
	RuleID uint `json:"ruleID"`
	// RuleName 触发事件的规则名称
	RuleName string `json:"ruleName"`
	// MatchAll 触发规则是否要求所有条件命中
	MatchAll bool `json:"matchAll"`
	// DetectedAt 事件检测时间
	DetectedAt time.Time `json:"detectedAt"`
	// Hits 事件包含的命中分组列表
	Hits []TagEventRecordHit `json:"hits"`
}

// TagEventRecordHit 标签事件记录中的单条命中分组信息。
type TagEventRecordHit struct {
	// ConditionID 命中分组所属条件的 ID
	ConditionID uint `json:"conditionID"`
	// ConditionName 命中分组所属条件的名称
	ConditionName string `json:"conditionName"`
	// Model 命中分组的可打标模型键
	Model models.TaggableModelKey `json:"model"`
	// Dimension 命中分组的标签维度
	Dimension models.Dimension `json:"dimension"`
	// Item 命中分组的标签维度具体值
	Item string `json:"item"`
	// ClientID 命中分组的客户端标识；恒非空，未提取到标识或规则主体未按客户端标识细分时为
	// network.IdentityAnonymous（anonymous）
	ClientID string `json:"clientId"`
	// UserID 命中分组的用户标识；恒非空，未提取到标识或规则主体未按用户标识细分时为
	// network.IdentityAnonymous（anonymous）
	UserID string `json:"userId"`
	// Count 命中分组在时间窗口内的命中次数
	Count uint64 `json:"count"`
	// Threshold 条件触发阈值
	Threshold int `json:"threshold"`
	// Window 统计时间窗口（纳秒）
	Window serializer.DurationNS `json:"window"`
	// IDs 命中分组去重聚合后的原始记录 ID 列表
	IDs serializer.HexUUIDs `json:"ids"`
}

// ConditionStat 单条检测条件的统计结果：按阈值判定命中与否，并给出该条件的最大命中次数。
// 未命中条件同样产出统计，使「未命中贴近阈值」与「命中超出阈值」两侧都有可观测的余量口径。
type ConditionStat struct {
	// ConditionID 条件 ID
	ConditionID uint
	// RuleID 条件所属规则 ID
	RuleID uint
	// RuleName 条件所属规则名称
	RuleName string
	// Threshold 条件阈值
	Threshold int
	// MaxTotal 该条件在窗口内各分组的最大命中次数
	MaxTotal uint64
	// Hit 该条件是否达到阈值（MaxTotal > Threshold）
	Hit bool
}

// TranslateExpression 将标签组合布尔表达式翻译为 GORM clause 表达式树。
// 每个标签标识符转换为 clause.Expr{SQL: "has(tags, ?)", Vars: [label]}，
// AND/OR/NOT/括号分别由 clause.And/clause.Or/clause.Not 与嵌套表达式表达，
// 括号渲染与参数绑定均由 GORM 负责，无需手工拼接 SQL 片段。
func TranslateExpression(expr string) (clause.Expression, error) {
	ast, err := tag.ParseBoolExpr(expr)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return boolExprToClause(ast)
}

func boolExprToClause(e *tag.BoolExpr) (clause.Expression, error) {
	parts := make([]clause.Expression, 0, len(e.Or))
	for _, term := range e.Or {
		p, err := andTermToClause(term)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		parts = append(parts, p)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return clause.Or(parts...), nil
}

func andTermToClause(t *tag.AndTerm) (clause.Expression, error) {
	parts := make([]clause.Expression, 0, len(t.Not))
	for _, factor := range t.Not {
		p, err := notFactorToClause(factor)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		parts = append(parts, p)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return clause.And(parts...), nil
}

func notFactorToClause(f *tag.NotFactor) (clause.Expression, error) {
	atom, err := atomToClause(f.Atom)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if f.Not {
		return clause.Not(atom), nil
	}
	return atom, nil
}

func atomToClause(a *tag.Atom) (clause.Expression, error) {
	if a == nil {
		return nil, errors.New("tag event expression: empty atom")
	}
	if a.Label != "" {
		return clause.Expr{SQL: "has(tags, ?)", Vars: []any{a.Label}}, nil
	}
	if a.Expr != nil {
		return boolExprToClause(a.Expr)
	}
	return nil, errors.New("tag event expression: atom has neither label nor sub expression")
}

// BuildDetectionQuery 以规则为单位把全部启用条件组装为单条 UNION ALL SQL，一次查询返回所有命中分组。
// 每条（规则, 条件）一个 SELECT 分支：租户、模型、维度、维度值过滤取自规则主体（主体 Item 为空表示
// 维度值不限），条件只贡献时间窗口与标签表达式；分组键固定为 (tenant, model, dimension, item)，
// 主体开启标识细分（SubdivideClientID / SubdivideUserID）时 SELECT 与 GROUP BY 相应增加
// client_id / user_id 列，使分组在（维度, item）之上叠加所选标识轴；两个开关均关闭时不出现标识列，
// SQL 与未引入标识细分时完全一致。HAVING SUM(cnt) > 0 只排除零计数分组。
// 每个分组额外以 arrayDistinct(arrayFlatten(groupArray(ids))) 去重聚合窗口内各分组的原始记录 ID（ids 列），
// 供命中明细回溯到原始记录；时间窗口为 minute >= now-window AND minute <= now，
// 边界用 database.ToUTCDatetime64 格式化为 UTC 微秒精度字符串。
// 阈值判定不在 SQL 中下推：低于阈值的分组同样回传，由 GroupEvents 按条件阈值过滤，
// 从而使「未命中贴近阈值」可观测，扫描量与按阈值过滤时一致（同一时间窗口与同一标签谓词）。
// 各分支由 GORM 链式 API 构造（Select/Where/Group/Having），表达式谓词以 clause 表达式树传入，
// 再通过 db.Raw("? UNION ALL ?", ...) 将子查询展开合并为单条 SQL，避免手工拼接整条查询字符串。
// 表达式翻译失败的条件跳过（加载侧已预校验，此处兜底）。
// 返回 SQL 与按占位符顺序排列的参数；规则集合为空或全部条件无效时返回错误。
func BuildDetectionQuery(db *gorm.DB, rules []DetectionRule, now time.Time) (string, []any, error) {
	if len(rules) == 0 {
		return "", nil, errors.New("tag event detection: no rules to build query")
	}
	subqueries := make([]any, 0, len(rules))
	for _, rule := range rules {
		// 分组列与选择列按规则主体的细分开关动态拼装：关闭时不出现标识列，保持 SQL 与行为等价
		groupCols := "tenant, model, dimension, item"
		identityCols := ""
		if rule.Subject.SubdivideClientID {
			groupCols += ", client_id"
			identityCols += ", client_id"
		}
		if rule.Subject.SubdivideUserID {
			groupCols += ", user_id"
			identityCols += ", user_id"
		}
		for _, cond := range rule.Conditions {
			condClause, err := TranslateExpression(cond.Expression)
			if err != nil {
				continue // 表达式非法跳过该分支（调用方已预校验，此处兜底）
			}
			sub := db.Table("tag_summings").
				Select("? AS condition_id, tenant, model, dimension, item"+identityCols+
					", SUM(cnt) AS total, arrayDistinct(arrayFlatten(groupArray(ids))) AS ids", cond.ConditionID).
				Where("tenant = ?", rule.Tenant).
				Where("minute >= ?", database.ToUTCDatetime64(now.Add(-cond.Window.Std()), 6)).
				Where("minute <= ?", database.ToUTCDatetime64(now, 6)).
				Where(condClause)
			if rule.Subject.Model != "" {
				sub = sub.Where("model = ?", rule.Subject.Model)
			}
			if rule.Subject.Dimension != "" {
				sub = sub.Where("dimension = ?", rule.Subject.Dimension)
			}
			if rule.Subject.Item != "" {
				sub = sub.Where("item = ?", rule.Subject.Item)
			}
			sub = sub.Group(groupCols).Having("SUM(cnt) > 0")
			subqueries = append(subqueries, sub)
		}
	}
	if len(subqueries) == 0 {
		return "", nil, errors.New("tag event detection: no valid conditions to build query")
	}
	// db.Raw 遇到 *gorm.DB 参数时会在 DryRun 下展开子查询 SQL 并合并其占位符参数。
	tx := db.Raw(strings.TrimSuffix(strings.Repeat("? UNION ALL ", len(subqueries)), " UNION ALL "), subqueries...)
	return tx.Statement.SQL.String(), tx.Statement.Vars, nil
}

// eventInstanceKey 是事件实例键：一条规则的主体固定后，实例由维度实际取值与归一后的标识轴区分。
// 同一实例在本轮检测中命中的条件汇总为一条事件，使一条告警对应一个可处置主体。
type eventInstanceKey struct {
	// item 维度实际取值；规则主体 Item 非空时恒为主体取值，为空时按实际值分实例
	item string
	// clientID 归一后的客户端标识：该轴未参与分组或未提取到标识时为 network.IdentityAnonymous
	clientID string
	// userID 归一后的用户标识，归一规则同上
	userID string
}

// GroupEvents 将检测命中的分组按规则主体实例聚合为标签事件。
// 先按 condition_id 建立「条件 -> 规则」索引（同一规则内条件 ID 唯一），不属于给定规则的命中一律忽略；
// 查询已按 SUM(cnt) > 0 放宽，故分组参与聚合前先按所属条件阈值过滤（Total > Threshold 才计命中）。
// 事件实例键为（item 实际值, 归一后的客户端标识, 归一后的用户标识），同一实例内：
// match_all=false 时汇总全部达阈值条件的命中生成一条事件；
// match_all=true 时仅当该实例下每个启用条件都有达阈值命中才生成一条事件，命中明细覆盖全部条件。
// 命中明细逐条来自条件的命中分组，同一实例内按条件在规则内的顺序排列，保证输出稳定。
// 事件租户、规则 ID、规则名与 match_all 取自规则，不同实例互不合并。
func GroupEvents(rules []DetectionRule, hits []DetectionHit, now time.Time) []*TagEventRecord {
	// 条件 -> 规则下标与条件（取阈值）：同一轮检测内条件 ID 视为全局唯一
	ruleIndexOf := make(map[uint]int, len(rules))
	conditionOf := make(map[uint]DetectionCondition, len(rules))
	for i := range rules {
		for _, cond := range rules[i].Conditions {
			ruleIndexOf[cond.ConditionID] = i
			conditionOf[cond.ConditionID] = cond
		}
	}
	// 规则下标 -> (条件 ID -> 达阈值命中分组)
	qualified := make([]map[uint][]DetectionHit, len(rules))
	for i := range qualified {
		qualified[i] = make(map[uint][]DetectionHit, len(rules[i].Conditions))
	}
	for _, hit := range hits {
		ruleIndex, ok := ruleIndexOf[hit.ConditionID]
		if !ok {
			continue // 不属于本轮规则集合的命中（如加载侧已过滤掉的条件）
		}
		if !hitExceedsThreshold(hit, conditionOf[hit.ConditionID].Threshold) {
			continue
		}
		qualified[ruleIndex][hit.ConditionID] = append(qualified[ruleIndex][hit.ConditionID], hit)
	}

	var events []*TagEventRecord
	for i := range rules {
		events = append(events, groupRuleEvents(&rules[i], qualified[i], now)...)
	}
	return events
}

// groupRuleEvents 把单条规则的达阈值命中按主体实例聚合为事件。
// instances 的键为事件实例键，顺序按实例首次出现的顺序，保证输出稳定。
func groupRuleEvents(rule *DetectionRule, hitsByCond map[uint][]DetectionHit, now time.Time) []*TagEventRecord {
	order := make([]eventInstanceKey, 0, len(hitsByCond))
	instances := make(map[eventInstanceKey]map[uint][]DetectionHit, len(hitsByCond))
	for _, cond := range rule.Conditions {
		for _, hit := range hitsByCond[cond.ConditionID] {
			key := eventInstanceKey{
				item:     hit.Item,
				clientID: normalizeHitIdentity(hit.ClientID),
				userID:   normalizeHitIdentity(hit.UserID),
			}
			byCond, ok := instances[key]
			if !ok {
				byCond = make(map[uint][]DetectionHit, len(rule.Conditions))
				instances[key] = byCond
				order = append(order, key)
			}
			byCond[cond.ConditionID] = append(byCond[cond.ConditionID], hit)
		}
	}
	events := make([]*TagEventRecord, 0, len(order))
	for _, key := range order {
		byCond := instances[key]
		if rule.MatchAll && !instanceCoversAllConditions(byCond, rule.Conditions) {
			continue // match_all：该实例下存在未达阈值的条件，不生成残缺事件
		}
		evHits := make([]TagEventRecordHit, 0, len(rule.Conditions))
		for _, cond := range rule.Conditions {
			evHits = append(evHits, toEventHits(cond, byCond[cond.ConditionID])...)
		}
		events = append(events, &TagEventRecord{
			Tenant:     rule.Tenant,
			RuleID:     rule.RuleID,
			RuleName:   rule.RuleName,
			MatchAll:   rule.MatchAll,
			DetectedAt: now,
			Hits:       evHits,
		})
	}
	return events
}

// instanceCoversAllConditions 报告同一实例下每个条件是否都有达阈值命中（match_all 判定口径）。
func instanceCoversAllConditions(instance map[uint][]DetectionHit, conds []DetectionCondition) bool {
	for _, cond := range conds {
		if len(instance[cond.ConditionID]) == 0 {
			return false
		}
	}
	return true
}

// hitExceedsThreshold 报告命中分组是否达到条件阈值：Total > Threshold 才计命中，
// 阈值非正的条件无法判定命中，一律不计（调用方应预先把非法阈值条件排除在查询之外）。
func hitExceedsThreshold(hit DetectionHit, threshold int) bool {
	return threshold > 0 && hit.Total > uint64(threshold)
}

func toEventHits(c DetectionCondition, hits []DetectionHit) []TagEventRecordHit {
	out := make([]TagEventRecordHit, 0, len(hits))
	for _, hit := range hits {
		out = append(out, toEventHit(c, hit))
	}
	return out
}

func toEventHit(c DetectionCondition, hit DetectionHit) TagEventRecordHit {
	return TagEventRecordHit{
		ConditionID:   c.ConditionID,
		ConditionName: c.ConditionName,
		// Model 命中分组的可打标模型键（完整类型键，与 TagRule.Model /
		// TagSumming.Model / TagEventRule.Model 一致）；短展示键只用于 i18n label，
		// 由消费方经 tagRuleModel 枚举类按 enum.tagRuleModel.<短展示键> 推导，
		// 本结构不做 value→key 预转换。
		Model:     hit.Model,
		Dimension: hit.Dimension,
		Item:      hit.Item,
		// 标识值归一：规则主体未开启该轴细分时检测 SQL 未选出该列（空串），统一落为匿名标识，
		// 保证命中明细的标识列恒非空且与「提取到 anonymous」同义。
		ClientID:  normalizeHitIdentity(hit.ClientID),
		UserID:    normalizeHitIdentity(hit.UserID),
		Count:     hit.Total,
		Threshold: c.Threshold,
		Window:    c.Window,
		IDs:       hit.IDs,
	}
}

// normalizeHitIdentity 归一命中分组的标识取值：空串（该轴未参与分组）按匿名标识处理，
// 其余取值原样返回。匿名是合法标识值，参与指纹与展示，不表示「无值」。
func normalizeHitIdentity(value string) string {
	if value == "" {
		return network.IdentityAnonymous
	}
	return value
}

// Detect 执行一次标签事件识别。
// 规则由调用方传入（本函数不主动读取规则库），按指定时间点 now 查询聚合统计并聚合为标签事件结果；
// 供接口层 dry-run 模式复用。条件级统计（余量、贴近度与阈值）由 DetectWithStats 提供，
// 本函数丢弃统计，保持既有签名与行为。
func Detect(ctx context.Context, rawDB *database.DB, rules []DetectionRule, now time.Time) ([]*TagEventRecord, error) {
	events, _, err := DetectWithStats(ctx, rawDB, rules, now)
	return events, err
}

// DetectWithStats 执行一次标签事件识别并返回条件级统计。
// 规则由调用方传入（本函数不主动读取规则库，加载侧负责过滤停用规则与停用条件），
// 按指定时间点 now 查询聚合统计；查询只执行一次，命中分组一方面经 GroupEvents 聚合为标签事件，
// 另一方面按（规则, 条件）汇总为 ConditionStat（最大命中次数、是否越过阈值），
// 供调用方记录命中/未命中与余量、贴近度口径。
// 非法表达式条件被静默跳过，全部条件无效时返回空结果而非错误。
func DetectWithStats(
	ctx context.Context, rawDB *database.DB, rules []DetectionRule, now time.Time,
) ([]*TagEventRecord, []ConditionStat, error) {
	valid := make([]DetectionRule, 0, len(rules))
	for _, rule := range rules {
		conds := make([]DetectionCondition, 0, len(rule.Conditions))
		for _, cond := range rule.Conditions {
			if _, err := TranslateExpression(cond.Expression); err != nil {
				continue // 表达式非法跳过（调用方可预校验以便告警，此处兜底）
			}
			conds = append(conds, cond)
		}
		if len(conds) == 0 {
			continue
		}
		sanitized := rule
		sanitized.Conditions = conds
		valid = append(valid, sanitized)
	}
	if len(valid) == 0 {
		return nil, nil, nil
	}
	query, args, err := BuildDetectionQuery(rawDB, valid, now)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	var hits []DetectionHit
	if err := rawDB.WithContext(ctx).Raw(query, args...).Scan(&hits).Error; err != nil {
		return nil, nil, errors.WithStack(err)
	}
	return GroupEvents(valid, hits, now), conditionStats(valid, hits), nil
}

// conditionStats 按（规则, 条件）汇总查询结果：取该条件各实例分组的最大命中次数并按阈值判定是否命中。
// 未命中的有效条件同样产出统计（MaxTotal 可能为 0），使贴近度口径在零命中时也有样本。
func conditionStats(rules []DetectionRule, hits []DetectionHit) []ConditionStat {
	maxTotals := make(map[uint]uint64, len(hits))
	for _, hit := range hits {
		if hit.Total > maxTotals[hit.ConditionID] {
			maxTotals[hit.ConditionID] = hit.Total
		}
	}
	total := 0
	for i := range rules {
		total += len(rules[i].Conditions)
	}
	stats := make([]ConditionStat, 0, total)
	for _, rule := range rules {
		for _, cond := range rule.Conditions {
			stat := ConditionStat{
				ConditionID: cond.ConditionID,
				RuleID:      rule.RuleID,
				RuleName:    rule.RuleName,
				Threshold:   cond.Threshold,
				MaxTotal:    maxTotals[cond.ConditionID],
			}
			stat.Hit = cond.Threshold > 0 && stat.MaxTotal > uint64(cond.Threshold)
			stats = append(stats, stat)
		}
	}
	return stats
}
