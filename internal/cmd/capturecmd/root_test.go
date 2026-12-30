package capturecmd

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"zhongkuisec.com/zhongkui/internal/cmd/cmdkit"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// TestCommandTreeKeysComplete 验证 zki-capture 命令树的所有 i18n key 在 zh-Hans 下均可解析。
func TestCommandTreeKeysComplete(t *testing.T) {
	zh := base.MustParseLanguage("zh-Hans")
	missing := map[string]string{}

	check := func(key string) {
		if key == "" {
			return
		}
		if got := translate.L(zh, key, nil); got == key {
			missing[key] = key
		}
	}

	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		check(c.Short)
		check(c.Long)
		check(c.Example)

		checkFlags := func(fs *pflag.FlagSet) {
			fs.VisitAll(func(f *pflag.Flag) {
				check(f.Usage)
			})
		}
		checkFlags(c.LocalFlags())
		checkFlags(c.InheritedFlags())

		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	root, help := buildRootCommand()
	walk(root)
	walk(help)

	if len(missing) > 0 {
		t.Errorf("命令树存在缺失的 i18n key（zh-Hans 翻译文件未覆盖）:")
		for k := range missing {
			t.Errorf("  %s", k)
		}
	}
}

// TestCommandTreeSurface 验证 zki-capture 只暴露采集与探测相关命令。
func TestCommandTreeSurface(t *testing.T) {
	root := NewRootCommand()
	got := map[string]bool{}
	for _, c := range root.Commands() {
		got[c.Name()] = true
	}
	for _, name := range []string{"run", "version"} {
		if !got[name] {
			t.Errorf("缺少命令 %q", name)
		}
	}
	for _, name := range []string{"describe", "clear", "migrate", "create", "sync", "s3", "benchmark", "web", "worker", "grpc", "completion"} {
		if got[name] {
			t.Errorf("不应包含命令 %q", name)
		}
	}

	runCmd, _, err := root.Find([]string{"run"})
	if err != nil || runCmd == nil {
		t.Fatalf("查找 run 命令失败: %v", err)
	}
	runChildren := map[string]bool{}
	for _, c := range runCmd.Commands() {
		runChildren[c.Name()] = true
	}
	if !runChildren["capture"] {
		t.Errorf("run 下缺少 capture 命令")
	}
	if runChildren["otel"] || runChildren["web"] || runChildren["worker"] || runChildren["grpc"] {
		t.Errorf("run 下不应包含 otel/web/worker/grpc 命令: %v", runChildren)
	}

	// help / version / nic-probe 必须跳过运行依赖初始化
	_, help := buildRootCommand()
	if help == nil || !cmdkit.ShouldSkipInit(help) {
		t.Errorf("help 命令应跳过运行依赖初始化")
	}
	versionCmd, _, _ := root.Find([]string{"version"})
	if versionCmd == nil || !cmdkit.ShouldSkipInit(versionCmd) {
		t.Errorf("version 命令应跳过运行依赖初始化")
	}
	if probe, _, _ := root.Find([]string{"nic-probe"}); probe != nil && probe.Name() == "nic-probe" && !cmdkit.ShouldSkipInit(probe) {
		t.Errorf("nic-probe 命令应跳过运行依赖初始化")
	}
}

// TestDependencyClosureExcludesHeavyPackages 验证独立采集二进制不链接管理端、数据库与 AI 等重依赖。
func TestDependencyClosureExcludesHeavyPackages(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "zhongkuisec.com/zhongkui/cmd/zki-capture").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps 失败: %v\n%s", err, out)
	}
	forbiddenExact := []string{
		"zhongkuisec.com/zhongkui/internal/app/provider",
		"zhongkuisec.com/zhongkui/internal/cmd",
		"zhongkuisec.com/zhongkui/internal/domain/ai",
		"zhongkuisec.com/zhongkui/internal/pkg/database",
		"zhongkuisec.com/zhongkui/internal/pkg/redis",
		"zhongkuisec.com/zhongkui/internal/pkg/etcd",
		"zhongkuisec.com/zhongkui/internal/pkg/pipeline",
		"zhongkuisec.com/zhongkui/internal/pkg/otel/instrument",
		"github.com/gin-gonic/gin",
		"github.com/hibiken/asynq",
	}
	forbiddenPrefix := []string{
		"zhongkuisec.com/zhongkui/internal/adapter/http",
		"zhongkuisec.com/zhongkui/internal/adapter/worker",
		"zhongkuisec.com/zhongkui/internal/adapter/grpc",
		"zhongkuisec.com/zhongkui/internal/models/",
		"gorm.io/driver/",
		"github.com/ClickHouse/clickhouse-go",
		"github.com/redis/go-redis",
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pkg := strings.TrimSpace(line)
		for _, f := range forbiddenExact {
			if pkg == f {
				t.Errorf("依赖闭包包含禁止包 %q", pkg)
			}
		}
		for _, p := range forbiddenPrefix {
			if strings.HasPrefix(pkg, p) {
				t.Errorf("依赖闭包包含禁止包 %q（前缀 %q）", pkg, p)
			}
		}
	}
}
