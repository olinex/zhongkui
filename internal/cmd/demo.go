package cmd

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pterm/pterm"
	"github.com/samber/do/v2"
	"github.com/spf13/cobra"
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/demo"
)

// demoCountLabels 按固定顺序列出注入计数的键与对应的翻译键，保证输出顺序稳定。
var demoCountLabels = []struct {
	// Key 对应 demo.Plan.Counts / demo.Result.Counts 的键名。
	Key string
	// Label 计数项的翻译键。
	Label string
}{
	{Key: "users", Label: "cli.demo.count.users"},
	{Key: "groups", Label: "cli.demo.count.groups"},
	{Key: "roles", Label: "cli.demo.count.roles"},
	{Key: "memberships", Label: "cli.demo.count.memberships"},
	{Key: "accessKeys", Label: "cli.demo.count.access-keys"},
	{Key: "capturers", Label: "cli.demo.count.capturers"},
	{Key: "channels", Label: "cli.demo.count.channels"},
	{Key: "targets", Label: "cli.demo.count.targets"},
	{Key: "targetGroups", Label: "cli.demo.count.target-groups"},
	{Key: "notificationRecords", Label: "cli.demo.count.notification-records"},
	{Key: "datasources", Label: "cli.demo.count.datasources"},
	{Key: "tagRules", Label: "cli.demo.count.tag-rules"},
	{Key: "tagSamples", Label: "cli.demo.count.tag-samples"},
	{Key: "eventRules", Label: "cli.demo.count.event-rules"},
	{Key: "eventRecords", Label: "cli.demo.count.event-records"},
	{Key: "eventHits", Label: "cli.demo.count.event-hits"},
	{Key: "skills", Label: "cli.demo.count.skills"},
	{Key: "httpTransports", Label: "cli.demo.count.http-transports"},
	{Key: "http2Transports", Label: "cli.demo.count.http2-transports"},
	{Key: "tcpTransports", Label: "cli.demo.count.tcp-transports"},
	{Key: "tcp6Transports", Label: "cli.demo.count.ipv6-tcp-transports"},
	{Key: "networkStacks", Label: "cli.demo.count.network-stacks"},
	{Key: "aiDocs", Label: "cli.demo.count.ai-docs"},
	{Key: "aiSessions", Label: "cli.demo.count.ai-sessions"},
	{Key: "aiMessages", Label: "cli.demo.count.ai-messages"},
	{Key: "aiMemories", Label: "cli.demo.count.ai-memories"},
	{Key: "periodicPlans", Label: "cli.demo.count.periodic-plans"},
}

// newDemoDeps 从依赖注入器装配演示数据工具链的外部依赖：数据库为必填项，
// etcd / 策略引擎 / AI 运行时 / 学习器 / 日志为可选增强，缺失时对应能力被跳过。
func newDemoDeps(ctx context.Context, i do.Injector, now time.Time) demo.Deps {
	return demo.Deps{
		Core:     provider.MustInvokeCoreDatabase(i),
		Raw:      provider.MustInvokeRawDatabase(i),
		Etcd:     provider.MustInvokeEtcdClient(i),
		Enforcer: provider.MustInvokeRbac(i),
		AI:       provider.MustInvokeAi(ctx, i),
		// 识别器与 API 树重建共用：重建 head 后直接把新树替换进识别器快照
		Recognizer: provider.MustInvokeApiRecognizer(i),
		// 配置变更总线：重建 head 后广播 apitree 变更信号，通知在线实例加载新批次
		HotSync: provider.MustInvokeHotSync(i),
		Logger:  provider.MustInvokeDefaultLogger(i),
		Now:     now,
	}
}

// createDemoCmd 创建并注入一个演示租户：租户名默认按当前时间生成，
// 数据规模与随机种子可显式指定，可选依赖缺失时跳过对应能力并给出说明。
var createDemoCmd = &cobra.Command{
	Use:     "demo",
	Short:   "cmd.create.demo.short",
	Long:    "cmd.create.demo.long",
	Example: "cmd.create.demo.example",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, i := cmdToolBox(cmd)
		v := provider.MustInvokeViper(i)

		tenant := strings.TrimSpace(v.GetString("tenant"))
		if tenant != "" && !demo.TenantNameValid(tenant) {
			return errors.New(translate.T("cli.demo.tenant-invalid", map[string]any{"Tenant": tenant}))
		}
		scale, err := demo.ParseScale(v.GetString("scale"))
		if err != nil {
			return errors.New(translate.T("cli.demo.scale-invalid", map[string]any{
				"Value": v.GetString("scale"),
				"Valid": "small, medium, large",
				"Err":   err,
			}))
		}

		now := time.Now().UTC()
		seed := v.GetInt64("seed")
		// 种子为 0 时以当前时间的纳秒值代替，并在输出中回显，便于复现同一份数据
		autoSeed := seed == 0
		if autoSeed {
			seed = now.UnixNano()
		}
		opts := demo.Options{Tenant: tenant, Scale: scale, Seed: seed, Now: now}
		plan, err := demo.BuildPlan(opts)
		if err != nil {
			return err
		}

		deps := newDemoDeps(ctx, i, now)
		ctx, cancel := context.WithTimeout(ctx, v.GetDuration("timeout"))
		defer cancel()

		pterm.Info.Println(translate.T("cli.demo.creating", map[string]any{
			"Tenant": plan.Tenant,
			"Scale":  string(scale),
		}))
		res, err := demo.Seed(ctx, deps, plan)
		if err != nil {
			return err
		}

		pterm.Success.Println(translate.T("cli.demo.create-success", map[string]any{
			"Tenant": res.Tenant,
			"Scale":  string(scale),
		}))
		printDemoCredentials(res, seed, autoSeed)
		printDemoCounts(res.Counts)
		printDemoNotes(res.Skipped, res.Warnings)
		return nil
	},
}

// printDemoCredentials 输出演示租户管理员凭据与本次实际使用的随机种子。
func printDemoCredentials(res *demo.Result, seed int64, autoSeed bool) {
	rows := [][]string{
		{translate.T("cli.demo.table-item", nil), translate.T("cli.demo.table-value", nil)},
		{translate.T("cli.demo.admin-username", nil), res.AdminUsername},
		{translate.T("cli.demo.admin-password", nil), res.AdminPassword},
	}
	if autoSeed {
		rows = append(rows, []string{
			translate.T("cli.demo.seed-used", nil),
			strconv.FormatInt(seed, 10),
		})
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
}

// printDemoCounts 以表格输出各类演示数据的实际写入条数。
func printDemoCounts(counts map[string]int) {
	if len(counts) == 0 {
		return
	}
	rows := [][]string{{translate.T("cli.demo.table-category", nil), translate.T("cli.demo.table-count", nil)}}
	for _, item := range demoCountLabels {
		rows = append(rows, []string{
			translate.T(item.Label, nil),
			strconv.Itoa(counts[item.Key]),
		})
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
}

// printDemoNotes 输出跳过的能力与告警信息。
func printDemoNotes(skipped, warnings []string) {
	if len(skipped) > 0 {
		pterm.Warning.Println(translate.T("cli.demo.skipped-header", map[string]any{"Count": len(skipped)}))
		for _, message := range skipped {
			pterm.Warning.Println(translate.T("cli.demo.skipped-item", map[string]any{"Message": translate.T(message, nil)}))
		}
	}
	if len(warnings) > 0 {
		pterm.Warning.Println(translate.T("cli.demo.warnings-header", map[string]any{"Count": len(warnings)}))
		for _, message := range warnings {
			pterm.Warning.Println(translate.T("cli.demo.warning-item", map[string]any{"Message": message}))
		}
	}
}

// clearDemoCmd 清理演示租户：仅处理 demo- 前缀的租户，清理后逐个审计，
// 存在残留或清理失败时以非零状态退出。
var clearDemoCmd = &cobra.Command{
	Use:     "demo",
	Short:   "cmd.clear.demo.short",
	Long:    "cmd.clear.demo.long",
	Example: "cmd.clear.demo.example",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, i := cmdToolBox(cmd)
		v := provider.MustInvokeViper(i)

		tenant := strings.TrimSpace(v.GetString("tenant"))
		all := v.GetBool("all")
		// --yes 为显式的非交互开关（自动化/CI 使用），默认仍需随机串二次确认
		yes := v.GetBool("yes")
		// --tenant 与 --all 必须且只能指定一个：同时给出或都不给出都无法确定清理目标
		if (tenant != "") == all {
			return errors.New(translate.T("cli.demo.select-one", nil))
		}
		if tenant != "" && !demo.TenantNameValid(tenant) {
			return errors.New(translate.T("cli.demo.tenant-invalid", map[string]any{"Tenant": tenant}))
		}

		now := time.Now().UTC()
		deps := newDemoDeps(ctx, i, now)
		ctx, cancel := context.WithTimeout(ctx, v.GetDuration("timeout"))
		defer cancel()

		targets := []string{tenant}
		if all {
			tenants, err := demo.ListDemoTenants(ctx, deps.Core)
			if err != nil {
				return err
			}
			if len(tenants) == 0 {
				pterm.Info.Println(translate.T("cli.demo.no-tenants", nil))
				return nil
			}
			targets = tenants
			// 清理范围直接决定删除量，执行前完整列出待确认
			pterm.Warning.Println(translate.T("cli.demo.clear-list-header", map[string]any{"Count": len(targets)}))
			for _, name := range targets {
				pterm.Warning.Println(translate.T("cli.demo.clear-list-item", map[string]any{"Tenant": name}))
			}
		}

		// --yes 时完全跳过二次确认：不生成随机串、不提示，便于脚本与 CI 清理
		if !yes {
			random, err := crypto.GenerateRandomString(6)
			if err != nil {
				return errors.WithStack(err)
			}
			if err := staticInputDoubleCheck(random); err != nil {
				return errors.WithStack(err)
			}
		}

		var failures []string
		for _, name := range targets {
			res, err := demo.Cleanup(ctx, deps, name)
			if err != nil {
				message := translate.T("cli.demo.cleanup-failed", map[string]any{"Tenant": name, "Err": err})
				pterm.Error.Println(message)
				failures = append(failures, message)
				continue
			}
			printDemoCleanupResult(res, name)

			residues, err := demo.Audit(ctx, deps, name)
			if err != nil {
				message := translate.T("cli.demo.audit-failed", map[string]any{"Tenant": name, "Err": err})
				pterm.Error.Println(message)
				failures = append(failures, message)
				continue
			}
			if len(residues) > 0 {
				message := translate.T("cli.demo.audit-residue", map[string]any{
					"Tenant": name,
					"Count":  len(residues),
				})
				pterm.Error.Println(message)
				printDemoResidues(residues)
				failures = append(failures, message)
				continue
			}
			pterm.Success.Println(translate.T("cli.demo.audit-passed", map[string]any{"Tenant": name}))
		}
		if len(failures) > 0 {
			return errors.New(strings.Join(failures, "\n"))
		}
		pterm.Success.Println(translate.T("cli.demo.clear-complete", map[string]any{"Count": len(targets)}))
		return nil
	},
}

// printDemoCleanupResult 以表格输出单个租户的清理结果与告警。
func printDemoCleanupResult(res *demo.CleanResult, tenant string) {
	if res == nil {
		return
	}
	pterm.Success.Println(translate.T("cli.demo.cleanup-done", map[string]any{"Tenant": tenant}))
	if len(res.Removed) > 0 {
		keys := make([]string, 0, len(res.Removed))
		for key := range res.Removed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		rows := [][]string{
			{translate.T("cli.demo.table-table", nil), translate.T("cli.demo.table-count", nil)},
		}
		for _, key := range keys {
			rows = append(rows, []string{key, strconv.Itoa(res.Removed[key])})
		}
		_ = pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
	}
	for _, warning := range res.Warnings {
		pterm.Warning.Println(translate.T("cli.demo.warning-item", map[string]any{"Message": warning}))
	}
}

// printDemoResidues 输出审计发现的残留明细。
func printDemoResidues(residues []demo.Residue) {
	rows := [][]string{{
		translate.T("cli.demo.table-table", nil),
		translate.T("cli.demo.table-count", nil),
		translate.T("cli.demo.table-detail", nil),
	}}
	for _, residue := range residues {
		rows = append(rows, []string{residue.Table, strconv.Itoa(residue.Count), residue.Detail})
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
}

func init() {
	flags := createDemoCmd.Flags()
	flags.String("tenant", "", "flag.create.demo.tenant")
	flags.String("scale", string(demo.ScaleMedium), "flag.create.demo.scale")
	flags.Int64("seed", 0, "flag.create.demo.seed")
	flags.Duration("timeout", 10*time.Minute, "flag.create.demo.timeout")

	flags = clearDemoCmd.Flags()
	flags.String("tenant", "", "flag.clear.demo.tenant")
	flags.Bool("all", false, "flag.clear.demo.all")
	flags.Bool("yes", false, "flag.clear.demo.yes")
	flags.Duration("timeout", 10*time.Minute, "flag.clear.demo.timeout")
}
