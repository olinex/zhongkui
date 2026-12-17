package archcheck

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestLayerOf(t *testing.T) {
	cases := []struct {
		name    string
		pkgPath string
		want    pkgLayer
	}{
		{name: "入口层根包", pkgPath: "zhongkuisec.com/zhongkui/internal/cmd", want: pkgLayer{Kind: LayerEntry}},
		{name: "入口层子包", pkgPath: "zhongkuisec.com/zhongkui/internal/cmd/template", want: pkgLayer{Kind: LayerEntry}},
		{name: "装配层", pkgPath: "zhongkuisec.com/zhongkui/internal/app/provider", want: pkgLayer{Kind: LayerApp}},
		{name: "接口层-http", pkgPath: "zhongkuisec.com/zhongkui/internal/adapter/http/views/admin", want: pkgLayer{Kind: LayerAdapter, Adapter: "http"}},
		{name: "接口层-grpc", pkgPath: "zhongkuisec.com/zhongkui/internal/adapter/grpc/totel", want: pkgLayer{Kind: LayerAdapter, Adapter: "grpc"}},
		{name: "接口层-capture", pkgPath: "zhongkuisec.com/zhongkui/internal/adapter/capture", want: pkgLayer{Kind: LayerAdapter, Adapter: "capture"}},
		{name: "接口层-worker", pkgPath: "zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/notify", want: pkgLayer{Kind: LayerAdapter, Adapter: "worker"}},
		{name: "接口层-空适配器名", pkgPath: "zhongkuisec.com/zhongkui/internal/adapter", want: pkgLayer{Kind: LayerAdapter}},
		{name: "领域层", pkgPath: "zhongkuisec.com/zhongkui/internal/domain/ai/knowledge", want: pkgLayer{Kind: LayerDomain}},
		{name: "平台层-pkg", pkgPath: "zhongkuisec.com/zhongkui/internal/pkg/errors", want: pkgLayer{Kind: LayerPlatform, Platform: "pkg"}},
		{name: "平台层-models", pkgPath: "zhongkuisec.com/zhongkui/internal/models/core", want: pkgLayer{Kind: LayerPlatform, Platform: "models"}},
		{name: "平台层-migrations", pkgPath: "zhongkuisec.com/zhongkui/internal/migrations", want: pkgLayer{Kind: LayerPlatform, Platform: "migrations"}},
		{name: "工具层", pkgPath: "zhongkuisec.com/zhongkui/internal/tooling/lint/archcheck", want: pkgLayer{Kind: LayerTooling}},
		{name: "internal 下未归层", pkgPath: "zhongkuisec.com/zhongkui/internal/legacy", want: pkgLayer{Kind: LayerUnknown}},
		{name: "internal 下未知顶层包", pkgPath: "zhongkuisec.com/zhongkui/internal/legacy/feature", want: pkgLayer{Kind: LayerUnknown}},
		{name: "模块外路径", pkgPath: "github.com/example/pkg", want: pkgLayer{Kind: LayerExternal}},
		{name: "其他模块的 internal 路径", pkgPath: "example.com/other/internal/domain", want: pkgLayer{Kind: LayerExternal}},
		{name: "模块内非 internal 路径", pkgPath: "zhongkuisec.com/zhongkui/cmd/zki", want: pkgLayer{Kind: LayerExternal}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := layerOf(tc.pkgPath)
			if got != tc.want {
				t.Fatalf("layerOf(%q) = %+v，期望 %+v", tc.pkgPath, got, tc.want)
			}
		})
	}
}

func TestCheckImport(t *testing.T) {
	cases := []struct {
		name     string
		from     string
		imported string
		allowed  bool
	}{
		{
			name:     "入口层可依赖装配层",
			from:     "zhongkuisec.com/zhongkui/internal/cmd",
			imported: "zhongkuisec.com/zhongkui/internal/app/provider",
			allowed:  true,
		},
		{
			name:     "入口层可依赖工具层",
			from:     "zhongkuisec.com/zhongkui/internal/cmd",
			imported: "zhongkuisec.com/zhongkui/internal/tooling/demo",
			allowed:  true,
		},
		{
			name:     "入口层内部可互相引用",
			from:     "zhongkuisec.com/zhongkui/internal/cmd/template",
			imported: "zhongkuisec.com/zhongkui/internal/cmd",
			allowed:  true,
		},
		{
			name:     "装配层可依赖接口层与领域层与平台层",
			from:     "zhongkuisec.com/zhongkui/internal/app/provider",
			imported: "zhongkuisec.com/zhongkui/internal/adapter/http",
			allowed:  true,
		},
		{
			name:     "装配层可依赖平台层",
			from:     "zhongkuisec.com/zhongkui/internal/app/provider",
			imported: "zhongkuisec.com/zhongkui/internal/models/core",
			allowed:  true,
		},
		{
			name:     "接口层可依赖领域层",
			from:     "zhongkuisec.com/zhongkui/internal/adapter/http/views",
			imported: "zhongkuisec.com/zhongkui/internal/domain/features",
			allowed:  true,
		},
		{
			name:     "接口层可依赖平台层",
			from:     "zhongkuisec.com/zhongkui/internal/adapter/grpc",
			imported: "zhongkuisec.com/zhongkui/internal/pkg/errors",
			allowed:  true,
		},
		{
			name:     "接口层可依赖同一适配器子包",
			from:     "zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/notify",
			imported: "zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps",
			allowed:  true,
		},
		{
			name:     "领域层可依赖领域层",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/domain/rbac",
			allowed:  true,
		},
		{
			name:     "领域层可依赖平台层",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/pkg/errors",
			allowed:  true,
		},
		{
			name:     "pkg 内部可互相依赖",
			from:     "zhongkuisec.com/zhongkui/internal/pkg/s3",
			imported: "zhongkuisec.com/zhongkui/internal/pkg/errors",
			allowed:  true,
		},
		{
			name:     "tooling 可依赖平台层",
			from:     "zhongkuisec.com/zhongkui/internal/tooling/testdb",
			imported: "zhongkuisec.com/zhongkui/internal/migrations",
			allowed:  true,
		},
		{
			name:     "models 可依赖 pkg",
			from:     "zhongkuisec.com/zhongkui/internal/models/core",
			imported: "zhongkuisec.com/zhongkui/internal/pkg/errors",
			allowed:  true,
		},
		{
			name:     "migrations 可依赖 models",
			from:     "zhongkuisec.com/zhongkui/internal/migrations/core",
			imported: "zhongkuisec.com/zhongkui/internal/models/core",
			allowed:  true,
		},
		{
			name:     "工具层可依赖任意层",
			from:     "zhongkuisec.com/zhongkui/internal/tooling/docs",
			imported: "zhongkuisec.com/zhongkui/internal/adapter/http",
			allowed:  true,
		},
		{
			name:     "非 internal 依赖不参与门禁",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "github.com/samber/do/v2",
			allowed:  true,
		},
		{
			name:     "领域层不得依赖接口层",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/adapter/http",
		},
		{
			name:     "领域层不得依赖装配层",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/app/provider",
		},
		{
			name:     "领域层不得依赖工具层",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/tooling/docs",
		},
		{
			name:     "接口层不得依赖其他适配器",
			from:     "zhongkuisec.com/zhongkui/internal/adapter/http",
			imported: "zhongkuisec.com/zhongkui/internal/adapter/worker",
		},
		{
			name:     "接口层不得依赖装配层",
			from:     "zhongkuisec.com/zhongkui/internal/adapter/http",
			imported: "zhongkuisec.com/zhongkui/internal/app/provider",
		},
		{
			name:     "接口层不得依赖工具层",
			from:     "zhongkuisec.com/zhongkui/internal/adapter/capture",
			imported: "zhongkuisec.com/zhongkui/internal/tooling/demo",
		},
		{
			name:     "装配层不得依赖工具层",
			from:     "zhongkuisec.com/zhongkui/internal/app/provider",
			imported: "zhongkuisec.com/zhongkui/internal/tooling/docs",
		},
		{
			name:     "装配层不得依赖入口层",
			from:     "zhongkuisec.com/zhongkui/internal/app/provider",
			imported: "zhongkuisec.com/zhongkui/internal/cmd",
		},
		{
			name:     "领域层不得依赖入口层",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/cmd",
		},
		{
			name:     "pkg 不得依赖 models",
			from:     "zhongkuisec.com/zhongkui/internal/pkg/s3",
			imported: "zhongkuisec.com/zhongkui/internal/models/core",
		},
		{
			name:     "pkg 不得依赖 migrations",
			from:     "zhongkuisec.com/zhongkui/internal/pkg/s3",
			imported: "zhongkuisec.com/zhongkui/internal/migrations",
		},
		{
			name:     "平台层不得依赖领域层",
			from:     "zhongkuisec.com/zhongkui/internal/models/core",
			imported: "zhongkuisec.com/zhongkui/internal/domain/ai",
		},
		{
			name:     "平台层不得依赖工具层",
			from:     "zhongkuisec.com/zhongkui/internal/pkg/errors",
			imported: "zhongkuisec.com/zhongkui/internal/tooling/lint",
		},
		{
			name:     "internal 下未归层的来源包违规",
			from:     "zhongkuisec.com/zhongkui/internal/legacy",
			imported: "zhongkuisec.com/zhongkui/internal/pkg/errors",
		},
		{
			name:     "internal 下未归层的目标包违规",
			from:     "zhongkuisec.com/zhongkui/internal/domain/ai",
			imported: "zhongkuisec.com/zhongkui/internal/legacy",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule := checkImport(tc.from, tc.imported)
			if tc.allowed {
				if rule != "" {
					t.Fatalf("checkImport(%q, %q) 应放行，实际报违规：%s", tc.from, tc.imported, rule)
				}
				return
			}
			if rule == "" {
				t.Fatalf("checkImport(%q, %q) 应报违规，实际放行", tc.from, tc.imported)
			}
			line := Violation{Package: tc.from, Import: tc.imported, Rule: rule}.String()
			if !strings.Contains(line, tc.from) || !strings.Contains(line, tc.imported) {
				t.Fatalf("违规信息缺少包路径：%s", line)
			}
		})
	}
}

func TestArchitecture(t *testing.T) {
	violations, err := Check(context.Background())
	if err != nil {
		t.Fatalf("架构门禁执行失败: %v", err)
	}
	if len(violations) == 0 {
		return
	}

	var b strings.Builder
	for _, v := range violations {
		fmt.Fprintf(&b, "\n\t%s", v)
	}
	t.Fatalf("发现 %d 条越层依赖：%s", len(violations), b.String())
}
