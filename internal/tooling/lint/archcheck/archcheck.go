// Package archcheck 实现 internal 六层依赖方向的架构门禁，供 scripts/check.sh arch 与 CI 调用。
//
// 门禁以 `go/packages` 加载 `./internal/...` 的 import 图（不加载测试文件），按包路径前缀
// 判定层级归属，再依据 spec「依赖规则」校验层间依赖矩阵：
//
//   - cmd（入口层）可依赖所有层，且不得被其他层引用；
//   - app（装配层）可依赖 app / adapter / domain / 平台层；
//   - adapter（接口层）可依赖 domain / 平台层与同适配器子树，不得依赖 app、其他 adapter、tooling；
//   - domain（领域层）可依赖 domain / 平台层，不得依赖 adapter / app / tooling；
//   - 平台层（pkg / models / migrations）只能依赖平台层内部；pkg 不得依赖 models / migrations；
//   - tooling（工具层）可依赖所有层，但运行时包不得依赖它。
package archcheck

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// ModulePath 是本仓库的 Go 模块路径前缀。
const ModulePath = "zhongkuisec.com/zhongkui"

// internalPrefix 是 internal 下全部包的路径前缀。
const internalPrefix = ModulePath + "/internal/"

// Layer 表示 internal 包的层级归属。
type Layer string

const (
	// LayerEntry 是入口层（internal/cmd）。
	LayerEntry Layer = "entry"
	// LayerApp 是装配层（internal/app）。
	LayerApp Layer = "app"
	// LayerAdapter 是接口层（internal/adapter）。
	LayerAdapter Layer = "adapter"
	// LayerDomain 是领域层（internal/domain）。
	LayerDomain Layer = "domain"
	// LayerPlatform 是平台层（internal/pkg、internal/models、internal/migrations）。
	LayerPlatform Layer = "platform"
	// LayerTooling 是工具层（internal/tooling）。
	LayerTooling Layer = "tooling"
	// LayerUnknown 表示 internal 下未归入任何层的顶层包，属于违规。
	LayerUnknown Layer = "unknown"
	// LayerExternal 表示 internal 之外的包，不参与门禁。
	LayerExternal Layer = "external"
)

// pkgLayer 描述一个包的层级归属细节。
type pkgLayer struct {
	// Kind 是所属层级。
	Kind Layer
	// Adapter 是 adapter 层下的适配器名（http、grpc、capture、worker），其他层为空。
	Adapter string
	// Platform 是平台层的顶层包名（pkg、models、migrations），其他层为空。
	Platform string
}

// Violation 描述一条违反依赖规则的 import 边。
type Violation struct {
	// Package 是发生违规 import 的包路径。
	Package string
	// Import 是被该包导入的包路径。
	Import string
	// Rule 是违规原因说明。
	Rule string
}

// String 以「来源 -> 目标: 原因」的形式输出单条违规。
func (v Violation) String() string {
	return fmt.Sprintf("%s -> %s: %s", v.Package, v.Import, v.Rule)
}

// Check 加载仓库内 `./internal/...` 的全部包，返回所有越层 import。
func Check(ctx context.Context) ([]Violation, error) {
	cfg := &packages.Config{
		Context: ctx,
		Dir:     moduleRoot(),
		Tests:   false,
		Mode:    packages.NeedName | packages.NeedImports,
	}
	pkgs, err := packages.Load(cfg, "./internal/...")
	if err != nil {
		return nil, fmt.Errorf("failed to load internal packages: %w", err)
	}

	// 加载失败时 go/packages 只把错误挂在包上，若不显式上抛会退化成「零违规」的假通过。
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no internal packages loaded (working directory %q)", cfg.Dir)
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			return nil, fmt.Errorf("failed to load package %s: %v", pkg.PkgPath, pkg.Errors)
		}
	}

	violations := make([]Violation, 0)
	for _, pkg := range pkgs {
		if !isInternal(pkg.PkgPath) {
			continue
		}
		for importPath := range pkg.Imports {
			if !isInternal(importPath) {
				continue
			}
			if rule := checkImport(pkg.PkgPath, importPath); rule != "" {
				violations = append(violations, Violation{
					Package: pkg.PkgPath,
					Import:  importPath,
					Rule:    rule,
				})
			}
		}
	}

	sort.Slice(violations, func(i, j int) bool {
		if violations[i].Package != violations[j].Package {
			return violations[i].Package < violations[j].Package
		}
		return violations[i].Import < violations[j].Import
	})
	return violations, nil
}

// isInternal 判断包路径是否位于 internal 下。
func isInternal(pkgPath string) bool {
	return strings.HasPrefix(pkgPath, internalPrefix)
}

// moduleRoot 从当前工作目录向上查找 go.mod，返回模块根目录；找不到时返回空串（沿用当前目录）。
//
// go test 的工作目录是包目录，若直接按 `./internal/...` 加载会落空，因此需要先定位模块根目录。
func moduleRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// layerOf 依据包路径前缀判定层级归属，并提取适配器名与平台层顶层包名。
func layerOf(pkgPath string) pkgLayer {
	if !isInternal(pkgPath) {
		return pkgLayer{Kind: LayerExternal}
	}

	rest := strings.TrimPrefix(pkgPath, internalPrefix)
	segment, tail, _ := strings.Cut(rest, "/")
	switch segment {
	case "cmd":
		return pkgLayer{Kind: LayerEntry}
	case "app":
		return pkgLayer{Kind: LayerApp}
	case "adapter":
		name, _, _ := strings.Cut(tail, "/")
		return pkgLayer{Kind: LayerAdapter, Adapter: name}
	case "domain":
		return pkgLayer{Kind: LayerDomain}
	case "pkg", "models", "migrations":
		return pkgLayer{Kind: LayerPlatform, Platform: segment}
	case "tooling":
		return pkgLayer{Kind: LayerTooling}
	default:
		return pkgLayer{Kind: LayerUnknown}
	}
}

// checkImport 判断 fromPath 导入 importPath 是否越层，越层时返回原因，允许时返回空串。
//
// 入口层按 spec「cmd 可依赖所有层」放行：开发期命令（如 demo、docs 同步）需要直接驱动
// tooling；运行时层（app / adapter / domain / 平台层）一律不得依赖 tooling。
func checkImport(fromPath, importPath string) string {
	from := layerOf(fromPath)
	to := layerOf(importPath)
	if from.Kind == LayerExternal || to.Kind == LayerExternal {
		return ""
	}

	if from.Kind == LayerUnknown {
		return fmt.Sprintf("包位于 internal 下但未归入六层结构（cmd/app/adapter/domain/平台层/tooling），请按 spec 映射表归档：%s", fromPath)
	}
	if to.Kind == LayerUnknown {
		return fmt.Sprintf("被导入的包位于 internal 下但未归入六层结构（cmd/app/adapter/domain/平台层/tooling），请按 spec 映射表归档：%s", importPath)
	}

	if to.Kind == LayerEntry && from.Kind != LayerEntry {
		return "入口层 internal/cmd 只能被入口层自身引用，其他层不得依赖 CLI 命令，请把共享逻辑下沉到 app/domain/平台层"
	}
	if to.Kind == LayerTooling && from.Kind != LayerTooling && from.Kind != LayerEntry {
		return "工具层 internal/tooling 仅供开发期工具与入口层使用，运行时包不得依赖它，请把共享逻辑下沉到平台层或 domain"
	}

	switch from.Kind {
	case LayerEntry, LayerTooling:
		// 入口层与工具层可依赖所有层（已在上方排除入口被依赖与运行时依赖工具层）。
		return ""
	case LayerApp:
		// 装配层可依赖 app / adapter / domain / 平台层（入口与工具层已在公共规则中拦截）。
		return ""
	case LayerAdapter:
		switch to.Kind {
		case LayerDomain, LayerPlatform:
			return ""
		case LayerAdapter:
			if to.Adapter == from.Adapter {
				return ""
			}
			return fmt.Sprintf("适配器 internal/adapter/%s 不得依赖其他适配器 internal/adapter/%s，共享契约请下沉到 domain 或平台层", from.Adapter, to.Adapter)
		default:
			return "适配器只能依赖 domain、平台层与同一适配器的子包，不得依赖 app 或工具层"
		}
	case LayerDomain:
		switch to.Kind {
		case LayerDomain, LayerPlatform:
			return ""
		default:
			return "领域层只能依赖 domain 与平台层，不得依赖 adapter、app 或工具层"
		}
	case LayerPlatform:
		if to.Kind != LayerPlatform {
			return "平台层只能依赖平台层内部（pkg / models / migrations），不得依赖 adapter、domain、app 或工具层"
		}
		if from.Platform == "pkg" && to.Platform != "pkg" {
			return fmt.Sprintf("平台层 internal/pkg 不得依赖 internal/%s", to.Platform)
		}
		return ""
	default:
		return ""
	}
}
