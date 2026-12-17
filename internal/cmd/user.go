package cmd

import (
	"context"
	"strings"
	"time"

	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/user"
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/cliinput"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// createUserInput 定义命令行创建用户的输入结构体
// 继承 HTTP 注册输入，并额外包含是否为超级管理员的交互式确认
type createUserInput struct {
	user.UserRegisterIn
	Superuser bool `viper:"superuser" prompt:"是否为超级管理员？"`
}

func extractUserInput(v *viper.Viper) (createUserInput, error) {
	var in createUserInput
	if err := cliinput.Extract(v, validator.Validate, &in, ""); err != nil {
		return in, errors.WithStack(err)
	}
	return in, nil
}

func extractUsernamePassword(v *viper.Viper) (username, password string, err error) {
	var in user.UserPasswordLoginIn
	if err := cliinput.Extract(v, validator.Validate, &in, ""); err != nil {
		return "", "", errors.WithStack(err)
	}
	return in.Username, in.Password, nil
}

var createUserCmd = &cobra.Command{
	Use:   "user",
	Short: "cmd.create.user.short",
	Long:  "cmd.create.user.long",
	Run: func(cmd *cobra.Command, args []string) {
		ctx, i := cmdToolBox(cmd)
		_ = provider.MustInvokeKeyDerivation(i)
		v := provider.MustInvokeViper(i)
		timeout := v.GetDuration("timeout")

		userIn, err := extractUserInput(v)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		// 昵称不得与登录用户名相同：与 HTTP 创建入口保持同一约束
		if userIn.NickleName == userIn.Username {
			pterm.Error.Println(translate.T("error.nickleNameEqualsUsername", nil))
			return
		}

		hashedPassword, err := crypto.HashPassword(userIn.Password)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		db := provider.MustInvokeCoreDatabase(i)
		user := &core.User{
			UnionID:     serializer.NewHexUUIDv4(),
			OwnerTenant: base.SystemTenant,
			Username:    userIn.Username,
			NickleName:  userIn.NickleName,
			Password:    serializer.NewCrypto(hashedPassword),
			Email:       userIn.Email,
			Active:      true,
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		if err := user.Create(db.WithContext(ctx)); err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		// 用户创建后经 Casbin 引擎写入成员关系：超管加入 system/superuser（*），
		// 其余用户加入 system/default（system），避免绕过内存策略引擎直写策略表。
		groupKey := core.GroupKey(base.SystemTenant, base.DefaultGroup)
		membershipTenant := base.SystemTenant
		if userIn.Superuser {
			groupKey = core.GroupKey(base.SystemTenant, base.SuperuserGroup)
			membershipTenant = base.WideMatchLabel
		}
		if _, err := provider.MustInvokeRbac(i).AddGroupingPolicy(
			user.UnionID.String(), groupKey, membershipTenant,
		); err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		pterm.Success.Println(translate.T("cli.user.create-success", map[string]any{"Username": user.Username}))
	},
}

var forceResetPasswordCmd = &cobra.Command{
	Use:   "force-reset-password",
	Short: "cmd.force-reset-password.short",
	Run: func(cmd *cobra.Command, args []string) {
		ctx, i := cmdToolBox(cmd)
		_ = provider.MustInvokeKeyDerivation(i)
		v := provider.MustInvokeViper(i)
		timeout := v.GetDuration("timeout")

		db := provider.MustInvokeCoreDatabase(i)
		provider.MustInvokeRbac(i)
		username, password, err := extractUsernamePassword(v)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var user core.User
		if err := db.WithContext(ctx).Take(&user, &core.User{Username: username}).Error; err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		if err := user.ResetPassword(db.WithContext(ctx), password); err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		pterm.Success.Println(translate.T("cli.user.reset-password-success", map[string]any{"Username": username}))
	},
}

type createAccessKeyInput struct {
	Username    string        `viper:"username" prompt:"请输入用户名" binding:"required,min=6,max=32,alphaunicode"`
	Description string        `viper:"description" prompt:"请输入描述" binding:"required,min=6,max=256"`
	Enabled     bool          `viper:"enabled" prompt:"是否启用该访问密钥？"`
	TTL         time.Duration `viper:"ttl" prompt:"请输入有效期 TTL（如 8760h，0 表示永不过期）"`
	// Domains 是访问密钥的可用领域，必须显式指定；flag 默认值为 web，可重复传参覆盖，
	// 未传 flag 时按 prompt 交互输入（逗号分隔，如 web,reporter）
	Domains []string `viper:"domain" prompt:"请输入可用领域"`
	// Tenants 是访问密钥生效的租户，必须显式指定：密钥只在这些租户内可用，
	// flag 可重复传参，未传时按 prompt 交互输入（逗号分隔，如 default,acme）
	Tenants []string `viper:"tenant" prompt:"请输入生效的租户"`
}

var createAccessKeyCmd = &cobra.Command{
	Use:   "access-key",
	Short: "cmd.create.access-key.short",
	Long:  "cmd.create.access-key.long",
	Run: func(cmd *cobra.Command, args []string) {
		ctx, i := cmdToolBox(cmd)
		_ = provider.MustInvokeKeyDerivation(i)
		v := provider.MustInvokeViper(i)
		timeout := v.GetDuration("timeout")

		var in createAccessKeyInput
		if err := cliinput.Extract(v, validator.Validate, &in, ""); err != nil {
			pterm.Error.Println(err.Error())
			return
		}

		// 领域必须显式指定且在固定清单内：缺省或写入非法领域只会得到一把任何服务都不接受的凭据。
		// 入参是字符串，进入领域层前统一转换为枚举类型，校验与写入共用同一份取值
		domains := auth.ParseDomains(in.Domains)
		if len(domains) == 0 {
			pterm.Error.Println(translate.T("cli.user.access-key-domain-invalid", map[string]any{
				"Value": "",
				"Valid": strings.Join(auth.DomainStrings(auth.AllDomains()), ","),
			}))
			return
		}
		if err := auth.ValidateDomains(domains); err != nil {
			pterm.Error.Println(translate.T("cli.user.access-key-domain-invalid", map[string]any{
				"Value": strings.Join(in.Domains, ","),
				"Valid": strings.Join(auth.DomainStrings(auth.AllDomains()), ","),
			}))
			return
		}
		// 租户是密钥的权限上限，必须显式指定：空集会让凭据在任何一个租户内都不可用
		if len(in.Tenants) == 0 {
			pterm.Error.Println(translate.T("cli.user.access-key-tenant-required", nil))
			return
		}

		// 从配置文件读取最大数量，通过 ExtractConfig 获取带默认值的配置
		cfg, err := config.ExtractConfig(v, validator.Validate)
		if err != nil {
			pterm.Error.Println(translate.T("cli.user.extract-config-failed", map[string]any{"Err": err}))
			return
		}
		maxCount := int(cfg.Auth.AccessKeyCount)

		db := provider.MustInvokeCoreDatabase(i)

		// 查找用户
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var user core.User
		if err := db.WithContext(ctx).Take(&user, &core.User{Username: in.Username}).Error; err != nil {
			pterm.Error.Println(translate.T("cli.user.not-found", map[string]any{"Username": in.Username, "Err": err}))
			return
		}

		// 租户缓存是存在性校验的数据源，CLI 进程需先绑定数据库并加载，否则所有名称都会被判为不存在
		core.Cache.SetDB(db)
		if err := core.Cache.Load(ctx); err != nil {
			pterm.Error.Println(translate.T("cli.user.access-key-create-failed", map[string]any{"Err": err}))
			return
		}
		for _, tenant := range in.Tenants {
			if !core.TenantExist(tenant) {
				pterm.Error.Println(translate.T("cli.user.access-key-tenant-not-found", map[string]any{"Tenant": tenant}))
				return
			}
		}

		// 计算过期时间
		var expiredAt *time.Time
		if in.TTL > 0 {
			expired := time.Now().Add(in.TTL)
			expiredAt = &expired
		}

		// 创建访问密钥对象：领域按 --domain、租户按 --tenant 传入，二者都必须显式非空
		key, err := core.NewAccessKey(&user, in.Enabled, in.Description, expiredAt, domains, in.Tenants)
		if err != nil {
			pterm.Error.Println(translate.T("cli.user.access-key-create-failed", map[string]any{"Err": err}))
			return
		}

		// 使用复用方法在事务中创建
		if err := key.CreateWithLimit(db.WithContext(ctx), maxCount); err != nil {
			if err == core.ErrTooManyAccessKey {
				pterm.Error.Println(translate.T("cli.user.access-key-max", map[string]any{"Username": in.Username, "Max": maxCount}))
			} else {
				pterm.Error.Println(translate.T("cli.user.access-key-create-failed", map[string]any{"Err": err}))
			}
			return
		}

		// 输出访问密钥信息
		pterm.Success.Println(translate.T("cli.user.access-key-created", map[string]any{"Username": in.Username}))
		pterm.Info.Println(translate.T("cli.user.access-key-id", map[string]any{"Value": key.AccessKeyID}))
		pterm.Info.Println(translate.T("cli.user.access-key-secret", map[string]any{"Value": key.Secret()}))
		pterm.Info.Println(translate.T("cli.user.access-key-description", map[string]any{"Value": key.Description}))
		pterm.Info.Println(translate.T("cli.user.access-key-enabled", map[string]any{"Value": key.Enabled}))
		pterm.Info.Println(translate.T("cli.user.access-key-domains", map[string]any{"Value": strings.Join(auth.DomainStrings(key.Domains()), ",")}))
		pterm.Info.Println(translate.T("cli.user.access-key-tenants", map[string]any{"Value": strings.Join(key.Tenants(), ",")}))
		if key.RawExpiredAt != nil {
			pterm.Info.Println(translate.T("cli.user.access-key-expired-at", map[string]any{"Value": key.RawExpiredAt.Format(time.RFC3339)}))
		} else {
			pterm.Info.Println(translate.T("cli.user.access-key-never-expires", nil))
		}
	},
}

func init() {
	flags := createUserCmd.Flags()
	flags.StringP("username", "u", "", "flag.create.user.username")
	flags.StringP("password", "p", "", "flag.create.user.password")
	flags.StringP("nicklename", "n", "", "flag.create.user.nicklename")
	flags.StringP("email", "e", "", "flag.create.user.email")
	flags.Duration("timeout", time.Minute, "flag.create.user.timeout")

	flags = forceResetPasswordCmd.Flags()
	flags.StringP("username", "u", "", "flag.force-reset-password.username")
	flags.StringP("password", "p", "", "flag.force-reset-password.password")
	flags.Duration("timeout", time.Minute, "flag.force-reset-password.timeout")

	flags = createAccessKeyCmd.Flags()
	flags.StringP("username", "u", "", "flag.create.access-key.username")
	flags.StringP("description", "d", "", "flag.create.access-key.description")
	flags.Bool("enabled", true, "flag.create.access-key.enabled")
	flags.Duration("ttl", 0, "flag.create.access-key.ttl")
	// 领域可重复传参；未传时由 cliinput 交互输入（逗号分隔）。领域必须显式指定，故不设默认值
	flags.StringArray("domain", nil, "flag.create.access-key.domain")
	// 生效租户可重复传参；未传时由 cliinput 交互输入（逗号分隔）。租户同样必须显式指定
	flags.StringArray("tenant", nil, "flag.create.access-key.tenant")
	flags.Duration("timeout", time.Minute, "flag.create.access-key.timeout")
}
