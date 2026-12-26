#!/usr/bin/env bash
# benchmark-report.sh - 基准报告一键生成
#
# 把各基准命令产出的 JSON 汇总为单文件 HTML；可按可运行性先执行基准命令再汇总。
# 报告只读取本地 JSON，不初始化依赖注入器、不连接数据库、不调用模型；
# 在线基准（online / capture）需要 core 库、AI 运行时与抓包权限，缺环境时失败但会继续汇总已有结果。
#
# 用法：
#   scripts/benchmark-report.sh render    # 只汇总 --dir 下已有 JSON
#   scripts/benchmark-report.sh offline   # 先跑离线切片基准，再汇总（无需数据库与模型）
#   scripts/benchmark-report.sh online    # 先跑 RAG 端到端 / 基准臂 / 在线切片，再汇总
#   scripts/benchmark-report.sh capture   # 先跑抓包基准，再汇总（需要抓包权限）
#   scripts/benchmark-report.sh all       # 依次执行 offline / online / capture 后汇总
#
# 选项：
#   --dir <path>        报告 JSON 目录与默认输出目录（默认 reports/benchmark）
#   --out <path>        HTML 输出路径（默认 <dir>/report.html）
#   --dataset <name>    BEIR 数据集名称（默认 scifact）
#   --scale <scale>     small | medium | large（默认 medium）
#   --tenant <name>     RAG 基准租户（默认 bench-<dataset>-<scale>）
#   --top-k <n>         检索条数上限（默认 5）
#   --dimensions <list> online 要跑的臂维度，逗号分隔（默认 paths；可选 rerank / adaptive / rewrite）
#   --prepare-index     online 前先重建索引（耗时在 embedding，首次运行需要）
#   --no-baseline       各基准命令跳过基线比较（报告门禁显示「未比较」）
#   --refresh-baseline  以本次结果重写各基准基线（离线/在线/臂/抓包均落到默认基线路径）
#   --strict            任一基准步骤失败即以非零退出（默认只告警，仍生成报告）
#   --open              生成后打开 HTML
#
# 退出码：0 报告已生成；1 报告生成失败，或 --strict 下有基准步骤失败。
set -uo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT_DIR" || exit 2

usage() {
	sed -n '2,29p' "$0" | sed 's/^# \{0,1\}//'
}

ACTION=""
DIR="reports/benchmark"
OUT=""
DATASET="scifact"
SCALE="medium"
TENANT=""
TOP_K="5"
DIMENSIONS="paths"
PREPARE_INDEX=0
NO_BASELINE=0
REFRESH_BASELINE=0
STRICT=0
OPEN=0

while [ $# -gt 0 ]; do
	case "$1" in
	render | offline | online | capture | all)
		ACTION="$1"
		shift
		;;
	--dir)
		DIR="${2:?--dir 需要路径}"
		shift 2
		;;
	--out)
		OUT="${2:?--out 需要路径}"
		shift 2
		;;
	--dataset)
		DATASET="${2:?--dataset 需要名称}"
		shift 2
		;;
	--scale)
		SCALE="${2:?--scale 需要取值}"
		shift 2
		;;
	--tenant)
		TENANT="${2:?--tenant 需要名称}"
		shift 2
		;;
	--top-k)
		TOP_K="${2:?--top-k 需要数值}"
		shift 2
		;;
	--dimensions)
		DIMENSIONS="${2:?--dimensions 需要维度清单}"
		shift 2
		;;
	--prepare-index)
		PREPARE_INDEX=1
		shift
		;;
	--no-baseline)
		NO_BASELINE=1
		shift
		;;
	--refresh-baseline)
		REFRESH_BASELINE=1
		shift
		;;
	--strict)
		STRICT=1
		shift
		;;
	--open)
		OPEN=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "ERROR: 未知参数 $1" >&2
		usage >&2
		exit 2
		;;
	esac
done

if [ -z "$ACTION" ]; then
	usage
	exit 0
fi

case "$SCALE" in
small | medium | large) ;;
*)
	echo "ERROR: 非法的 --scale ${SCALE}（取值：small / medium / large）" >&2
	exit 2
	;;
esac

case "$TOP_K" in
'' | *[!0-9]*)
	echo "ERROR: 非法的 --top-k ${TOP_K}（需要正整数）" >&2
	exit 2
	;;
esac

if [ "$TOP_K" -le 0 ]; then
	echo "ERROR: 非法的 --top-k ${TOP_K}（需要正整数）" >&2
	exit 2
fi

if [ -z "$TENANT" ]; then
	TENANT="bench-${DATASET}-${SCALE}"
fi
# 在线切片会把语料导入自己的租户（导入前清空该租户文档），因此与 RAG 评测分开，避免互相覆盖索引
CHUNKING_TENANT="${TENANT}-chunking"
if [ -z "$OUT" ]; then
	OUT="$DIR/report.html"
fi
mkdir -p "$DIR" || exit 1

# macOS 上 gopacket/pcap (cgo) 会重复链接 -lpcap，抑制 ld 警告（与 Makefile 保持一致）
if [ "$(uname -s)" = "Darwin" ]; then
	export CGO_LDFLAGS="${CGO_LDFLAGS:+$CGO_LDFLAGS }-Wl,-no_warn_duplicate_libraries"
fi

ZKI=(go run cmd/zki/main.go)
EXTRA=()
if [ "$NO_BASELINE" = "1" ] && [ "$REFRESH_BASELINE" = "1" ]; then
	echo "ERROR: --no-baseline 与 --refresh-baseline 不能同时使用" >&2
	exit 2
fi
if [ "$NO_BASELINE" = "1" ]; then
	EXTRA+=(--no-baseline)
fi
if [ "$REFRESH_BASELINE" = "1" ]; then
	EXTRA+=(--baseline)
fi
FAILED=()

# run_step 执行一个基准步骤：失败只记录并告警，不中断后续步骤与报告生成。
run_step() {
	local name="$1"
	shift
	echo
	echo "==> $name"
	if "${ZKI[@]}" "$@" ${EXTRA[@]+"${EXTRA[@]}"}; then
		return 0
	fi
	FAILED+=("$name")
	echo "WARN: $name 失败，继续后续步骤（--strict 时最终以非零退出）" >&2
	return 1
}

# run_offline 执行离线切片基准：不依赖配置文件、数据库与模型。
run_offline() {
	run_step "离线切片基准" benchmark chunking offline \
		--dataset "$DATASET" --scale "$SCALE" --top-k "$TOP_K" \
		--out "$DIR/chunking-offline.json"
}

# run_online 执行在线基准：RAG 端到端、指定维度的基准臂、在线切片。
run_online() {
	if [ "$PREPARE_INDEX" = "1" ]; then
		run_step "准备 RAG 基准索引" benchmark rag e2e \
			--dataset "$DATASET" --scale "$SCALE" --tenant "$TENANT" --prepare-index
	fi
	run_step "RAG 端到端基准" benchmark rag e2e \
		--dataset "$DATASET" --scale "$SCALE" --tenant "$TENANT" --top-k "$TOP_K" \
		--out "$DIR/rag-e2e.json"
	local dimension
	while IFS= read -r dimension; do
		dimension=$(echo "$dimension" | tr -d '[:space:]')
		case "$dimension" in
		rerank | adaptive | rewrite | paths)
			run_step "RAG 基准臂（${dimension}）" benchmark rag arms \
				--dataset "$DATASET" --scale "$SCALE" --tenant "$TENANT" --top-k "$TOP_K" \
				--dimension "$dimension" --out "$DIR/rag-arms-${dimension}.json"
			;;
		'')
			;;
		*)
			echo "WARN: 跳过未知维度 ${dimension}（可选：rerank / adaptive / rewrite / paths）" >&2
			;;
		esac
	done < <(printf '%s' "$DIMENSIONS" | tr ',' '\n')
	run_step "在线切片基准" benchmark chunking online \
		--dataset "$DATASET" --scale "$SCALE" --tenant "$CHUNKING_TENANT" --top-k "$TOP_K" \
		--no-rerank --search hybrid --out "$DIR/chunking-online-hybrid.json"
}

# run_capture 执行抓包基准：需要回环网卡与抓包权限，基线按 GOOS-GOARCH 隔离。
run_capture() {
	local platform
	platform="$(go env GOOS)-$(go env GOARCH)"
	run_step "抓包基准" benchmark capture \
		--level smoke --mode copy --wire all --repeat 3 \
		--out "$DIR/capture-${platform}.json"
}

# collect_inputs 收集目录下的一层 JSON 报告（按路径排序，保证多次运行顺序稳定）。
collect_inputs() {
	INPUTS=()
	local file
	while IFS= read -r file; do
		INPUTS+=("$file")
	done < <(find "$DIR" -maxdepth 1 -type f -name '*.json' | sort)
}

# render_report 汇总已有 JSON 并写出 HTML。
render_report() {
	collect_inputs
	if [ "${#INPUTS[@]}" -eq 0 ]; then
		echo "ERROR: $DIR 下没有可汇总的 *.json；先执行 offline / online / capture，或把已有报告放进该目录" >&2
		return 1
	fi
	mkdir -p "$(dirname "$OUT")" || return 1
	echo
	echo "==> 汇总报告"
	"${ZKI[@]}" benchmark report ${INPUTS[@]+"${INPUTS[@]}"} --out "$OUT"
}

case "$ACTION" in
render) ;;
offline) run_offline ;;
online) run_online ;;
capture) run_capture ;;
all)
	run_offline
	run_online
	run_capture
	;;
esac

if ! render_report; then
	exit 1
fi

if [ "${#FAILED[@]}" -gt 0 ]; then
	echo >&2
	echo "以下基准步骤失败，报告只包含已成功产出的部分：" >&2
	for step_name in "${FAILED[@]}"; do
		echo "  - $step_name" >&2
	done
	echo "提示：rag 基准需要已就绪索引，首次可加 --prepare-index 准备（embedding 较慢）；抓包基准需要抓包权限；需要建立缺失的基线时加 --refresh-baseline。" >&2
	if [ "$STRICT" = "1" ]; then
		exit 1
	fi
fi

if [ "$OPEN" = "1" ]; then
	case "$(uname -s)" in
	Darwin) open "$OUT" ;;
	Linux) xdg-open "$OUT" >/dev/null 2>&1 || true ;;
	*) echo "请手动打开 $OUT" ;;
	esac
fi

exit 0
