#!/usr/bin/env bash
# check.sh - 代码检查统一入口
#
# 封装 gofmt、构建、vet、测试、基准基线、注释、许可证、文档、前端与部署配置漂移检查；
# 文档生成等构建输入维护仍由 make docs / make rag-snapshot 负责。
#
# 用法：
#   scripts/check.sh fmt          # gofmt 格式检查
#   scripts/check.sh build        # go build ./...
#   scripts/check.sh vet          # go vet ./...
#   scripts/check.sh test [args]  # go test ./...，额外参数原样传入
#   scripts/check.sh bench        # 黄金基准回归（固定 medium 参数，缺环境时跳过）
#   scripts/check.sh lint         # 注释完备性检查
#   scripts/check.sh arch         # internal 六层依赖方向的架构门禁
#   scripts/check.sh license      # 第三方依赖许可证门禁
#   scripts/check.sh docs         # 文档生成物与 RAG 快照漂移检查
#   scripts/check.sh web          # 前端门禁：lint / lint:style / type-check / test / conventions（缺 pnpm 时跳过）
#   scripts/check.sh tsgen        # 前端协议类型生成物漂移检查
#   scripts/check.sh paramsgen    # 参数出厂 fixture 与双语文案骨架漂移检查
#   scripts/check.sh config       # 部署配置样例漂移检查（需要 helm）
#
# 退出码：0 通过；非零表示存在失败项。
set -euo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT_DIR" || exit 2

# macOS 上 gopacket/pcap (cgo) 会重复链接 -lpcap，抑制 ld 警告（与 Makefile 保持一致）
if [ "$(uname -s)" = "Darwin" ]; then
	export CGO_LDFLAGS="${CGO_LDFLAGS:+$CGO_LDFLAGS }-Wl,-no_warn_duplicate_libraries"
fi

usage() {
	sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
}

case "${1:-}" in
-h | --help | "")
	usage
	exit 0
	;;
esac

sub="$1"
shift

case "$sub" in
fmt)
	# git ls-files 会列出「已跟踪但在工作区被删除」的文件，直接交给 gofmt 会因
	# lstat 失败而中断；先过滤出磁盘上仍存在的文件再检查。
	file_list=$(mktemp)
	trap 'rm -f "$file_list"' EXIT
	{
		git ls-files -z '*.go'
		git ls-files -z --others --exclude-standard '*.go'
	} | while IFS= read -r -d '' file; do
		[ -f "$file" ] && printf '%s\0' "$file"
	done >"$file_list"

	unformatted=""
	if [ -s "$file_list" ]; then
		unformatted=$(xargs -0 gofmt -l <"$file_list")
	fi
	if [ -n "$unformatted" ]; then
		echo "以下文件未通过 gofmt:"
		echo "$unformatted"
		exit 1
	fi
	;;
build)
	go build ./...
	;;
vet)
	go vet ./...
	;;
test)
	go test ./... "$@"
	;;
bench)
	# 黄金基准回归：固定参数、统一 medium 规模，开发人员与 CI 复跑同一套基线；外部依赖
	# 缺失时跳过并打印原因，ZKI_BENCH_STRICT=1 时跳过即失败。抓包吞吐随机型与负载波动，
	# 默认不跑，ZKI_BENCH_CAPTURE=1 时执行；在线项（在线三路与 RAG 端到端）只在
	# ZKI_BENCH_ONLINE=1 时执行，scripts/ci.sh --with-services 会准备依赖并置位。
	strict=${ZKI_BENCH_STRICT:-0}
	online=${ZKI_BENCH_ONLINE:-0}
	capture=${ZKI_BENCH_CAPTURE:-0}
	goos=$(go env GOOS)
	goarch=$(go env GOARCH)
	platform="$goos-$goarch"
	chunking_dir="internal/tooling/benchmark/chunking"
	skipped=()
	failed=0

	# scifact 数据集缓存：离线基线、在线 RAG 端到端共用同一份本地语料。
	if [ "$goos" = "darwin" ]; then
		scifact_dir="$HOME/Library/Caches/zhongkui/beir/scifact"
	else
		scifact_dir="${XDG_CACHE_HOME:-$HOME/.cache}/zhongkui/beir/scifact"
	fi
	scifact_cached=0
	if [ -f "$scifact_dir/corpus.jsonl" ] && [ -f "$scifact_dir/queries.jsonl" ] && [ -f "$scifact_dir/qrels/test.tsv" ]; then
		scifact_cached=1
	fi

	# 1) 清洗与切片质量回归基线：由包内回归用例读写 testdata/golden/baseline.json。
	go test ./internal/tooling/benchmark/chunking/ -run 'TestGoldenRegression' -count=1 || failed=1

	# 2) 离线确定性基线：仓库内 zh-keyword 数据集，不联网、不依赖数据库。
	go run cmd/zki/main.go benchmark chunking offline \
		--dir "$chunking_dir/testdata/zh-keyword" \
		--scale medium \
		--no-download \
		--baseline-file "$chunking_dir/testdata/golden/zh-keyword-offline.json" || failed=1

	# 3) 抓包吞吐基线：需要回环网卡与抓包权限，基线按 GOOS-GOARCH 隔离；吞吐随机型与负载
	#    波动，默认不纳入快速回归，ZKI_BENCH_CAPTURE=1 时执行（ci.sh --with-services 会开启）。
	capture_baseline="internal/tooling/benchmark/capture/testdata/golden/capture-$platform.json"
	if [ "$capture" != "1" ]; then
		echo "跳过抓包基线：设置 ZKI_BENCH_CAPTURE=1 时执行（scripts/ci.sh --with-services 会自动开启）"
		skipped+=("capture")
	elif [ -f "$capture_baseline" ]; then
		capture_args=(benchmark capture --level smoke --mode copy --wire all --repeat 3 --baseline-file "$capture_baseline")
		if [ "$strict" = "1" ]; then
			capture_args+=(--fail-on-skip)
		fi
		go run cmd/zki/main.go "${capture_args[@]}" || failed=1
	else
		echo "跳过抓包基线：缺少 $capture_baseline；在目标机器执行 go run cmd/zki/main.go benchmark capture --level smoke --mode copy --wire all --repeat 3 --baseline 生成"
		skipped+=("capture")
	fi

	# 4) 外部数据集离线基线：scifact medium（1000 文档 / 200 查询上限），需本地缓存。
	if [ "$scifact_cached" = "1" ]; then
		go run cmd/zki/main.go benchmark chunking offline \
			--dataset scifact \
			--scale medium \
			--no-download \
			--baseline-file "$chunking_dir/testdata/golden/scifact-medium.json" || failed=1
	else
		echo "跳过 scifact 基线：$scifact_dir 未缓存；先执行 go run cmd/zki/main.go benchmark chunking offline --dataset scifact --scale medium --prepare-only 下载数据集"
		skipped+=("scifact")
	fi

	# 5) 在线基线：中文专名集三条检索路 + RAG 端到端，需要 core 库、AI 运行时与已准备索引。
	#    在线三路固定复用 bench-zh-keyword（命令运行前会清空重建），避免随机租户在库里累积、
	#    影响向量索引的候选竞争，使基线与复跑处于同一环境前提。
	if [ "$online" = "1" ]; then
		for path in keyword vector hybrid; do
			go run cmd/zki/main.go benchmark chunking online \
				--dir "$chunking_dir/testdata/zh-keyword" \
				--scale medium \
				--tenant bench-zh-keyword \
				--no-rerank \
				--search "$path" \
				--baseline-file "$chunking_dir/testdata/golden/zh-keyword/$path.json" || failed=1
		done
		if [ "$scifact_cached" = "1" ]; then
			go run cmd/zki/main.go benchmark rag e2e \
				--dataset scifact \
				--scale medium \
				--tenant bench-scifact-medium \
				--no-download || failed=1
		else
			echo "跳过 RAG 端到端基线：$scifact_dir 未缓存；先执行 benchmark chunking offline --dataset scifact --scale medium --prepare-only 下载数据集"
			skipped+=("rag")
		fi
	else
		echo "跳过在线基线：设置 ZKI_BENCH_ONLINE=1 并在已配置 AI 运行时的环境执行（scripts/ci.sh --with-services 会自动开启）"
		skipped+=("online")
	fi

	if [ ${#skipped[@]} -gt 0 ] && [ "$strict" = "1" ]; then
		echo "严格模式下以下基准基线未执行：${skipped[*]}" >&2
		exit 1
	fi
	# 单项失败不阻断其余基线：全部执行完再以非零退出码汇总，避免抓包等环境敏感项掩盖其他结果。
	if [ "$failed" != "0" ]; then
		exit 1
	fi
	;;
lint)
	go run cmd/commentlint/main.go ./...
	;;
arch)
	go test ./internal/tooling/lint/archcheck/ -count=1
	;;
license)
	go run cmd/licensecheck/main.go --root .
	;;
docs)
	go run cmd/zki/main.go create docs --check
	go run cmd/docsnap/main.go -root . -check
	;;
web)
	# 前端门禁统一由本子命令串联，CI 只调这一处；缺 pnpm 时打印跳过原因并返回 0，
	# 与 license 的 WebSkipped 口径一致——本地没有前端工具链不应阻断其余检查。
	if ! command -v pnpm >/dev/null 2>&1; then
		echo "跳过前端门禁：未找到 pnpm，可先运行 scripts/install-tools.sh ts 安装后重试"
		exit 0
	fi
	scripts/web.sh lint
	scripts/web.sh lint:style
	scripts/web.sh type-check
	scripts/web.sh test
	scripts/web.sh conventions
	;;
tsgen)
	go run cmd/tsgen/main.go -check
	;;
paramsgen)
	go run cmd/paramsgen/main.go -check
	;;
config)
	# 以 `zki create default-config` 为唯一权威源，校验部署配置样例漂移：
	# 二进制 / Compose 样例、Helm 渲染出的 config.toml，以及 ZKI_* 覆盖键。
	HELM=${HELM_BIN:-}
	if [ -z "$HELM" ]; then
		HELM=$(command -v helm || true)
	fi
	if [ -z "$HELM" ]; then
		echo "未找到 helm：请安装 helm，或通过 HELM_BIN 指定可执行文件" >&2
		exit 2
	fi

	tmp=$(mktemp -d "${TMPDIR:-/tmp%/}/zki-config-check.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT

	# 1) 生成权威配置
	authority="$tmp/authority.toml"
	if ! go run cmd/zki/main.go create default-config -o "$authority" --force >/dev/null; then
		echo "生成权威配置失败" >&2
		exit 2
	fi
	if [ ! -s "$authority" ]; then
		echo "权威配置为空：$authority" >&2
		exit 2
	fi

	# 2) 渲染 Helm Chart 中的 config.toml（检查只关心键集合与类型，口令用占位值通过安全校验）
	configmap="$tmp/configmap.yaml"
	if ! "$HELM" template zhongkui deploys/helm/zhongkui \
		--set config.redis.cachePassword=config-check \
		--show-only templates/configmap.yaml >"$configmap" 2>"$tmp/helm.err"; then
		echo "helm template 失败：" >&2
		cat "$tmp/helm.err" >&2
		exit 2
	fi

	helm_config="$tmp/helm-config.toml"
	awk '
		/^[[:space:]]*config\.toml:[[:space:]]*\|[[:space:]]*$/ {
			match($0, /^[[:space:]]*/)
			need = RLENGTH + 2
			found = 1
			next
		}
		found {
			match($0, /^[[:space:]]*/)
			if (RLENGTH >= need) {
				print substr($0, need + 1)
				next
			}
			exit
		}
	' "$configmap" >"$helm_config"

	if [ ! -s "$helm_config" ]; then
		echo "未能从 Helm 渲染结果中提取 config.toml" >&2
		exit 2
	fi

	# 3) 比对键集合、标量类型与 ZKI_* 覆盖键
	go run cmd/configcheck/main.go \
		--authority "$authority" \
		--toml "binary=deploys/binary/config.example.toml" \
		--toml "compose=deploys/compose/config.example.toml" \
		--toml "helm=$helm_config" \
		--env "compose-env=deploys/compose/docker-compose.yml" \
		--env "helm-env=deploys/helm/zhongkui/templates/_helpers.tpl"
	;;
*)
	echo "未知子命令: $sub" >&2
	usage >&2
	exit 2
	;;
esac
