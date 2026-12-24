#!/usr/bin/env bash
# benchmark.sh - 基准测试统一入口
#
# 子命令：
#   prepare  准备 capture 与 RAG 基准依赖：下载 pcap 采样流量、生成 fallback、
#            下载 BEIR 数据集；已存在的文件跳过。
#   run      执行全部基准命令：capture → chunking offline → chunking online。
#
# 环境变量：
#   RAG_DATASET         RAG 数据集名称（默认 scifact）
#   RAG_SCALE           RAG 规模档位 small|medium|large（默认 small）
#   RAG_TENANT          在线基准租户（默认由命令派生 bench-<dataset>）
#   RAG_ONLINE_CLEANUP  设为 1 时在线基准结束后清理基准租户文档
#
# 前置条件：
#   run 中的 chunking online 需要可用的 config.toml、core 数据库与已启用的 AI 运行时；
#   只跑离线基准时可执行 prepare 后单独调用 zki benchmark capture /
#   zki benchmark chunking offline。
#
# 回归门禁：
#   scripts/check.sh bench 按可运行性执行全部黄金基线（ci.sh 串联）：
#   - 质量回归 testdata/golden/baseline.json（go test TestGoldenRegression）
#   - 离线确定性 testdata/golden/zh-keyword-offline.json（仓库内数据集）
#   - 全量离线 testdata/golden/scifact-large.json（需本地缓存 scifact）
#   - 抓包吞吐 testdata/golden/capture-<goos>-<goarch>.json（需回环网卡与抓包权限）
#   - 在线三路 testdata/golden/zh-keyword/{keyword,vector,hybrid}.json（需 core 库与 AI 运行时）
#
# 抓包基线在目标机器首次生成（吞吐与机型绑定，按平台与架构隔离，重复 3 次取最高吞吐）：
#   go run cmd/zki/main.go benchmark capture --level smoke --mode copy --wire all --repeat 3 --baseline
#
# 确属预期的指标变化，用下面的命令刷新离线基线并随改动一起提交：
#   go run cmd/zki/main.go benchmark chunking offline \
#     --dir internal/tooling/benchmark/chunking/testdata/zh-keyword --scale small --baseline \
#     --baseline-file internal/tooling/benchmark/chunking/testdata/golden/zh-keyword-offline.json
#
# 用法：
#   scripts/benchmark.sh prepare
#   scripts/benchmark.sh run
#
# 退出码：0 成功；非 0 失败。
set -euo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT_DIR" || exit 1

RAG_DATASET=${RAG_DATASET:-scifact}
RAG_SCALE=${RAG_SCALE:-small}
RAG_TENANT=${RAG_TENANT:-}
RAG_ONLINE_CLEANUP=${RAG_ONLINE_CLEANUP:-0}

ZKI=(go run cmd/zki/main.go)

usage() {
	cat <<'EOF'
用法：
  scripts/benchmark.sh prepare   # 准备 capture 与 RAG 基准依赖
  scripts/benchmark.sh run       # 执行 capture / chunking offline / chunking online

环境变量：
  RAG_DATASET         RAG 数据集名称（默认 scifact）
  RAG_SCALE           RAG 规模档位 small|medium|large（默认 small）
  RAG_TENANT          在线基准租户（默认 bench-<dataset>）
  RAG_ONLINE_CLEANUP  设为 1 时在线基准结束后清理基准租户文档
EOF
}

prepare() {
	echo "=== 准备抓包基准数据 ==="
	"${ZKI[@]}" benchmark capture --prepare-only \
		--data-dir internal/tooling/benchmark/capture/testdata

	echo "=== 准备 RAG 基准数据：${RAG_DATASET} ==="
	"${ZKI[@]}" benchmark chunking offline --dataset "$RAG_DATASET" --scale "$RAG_SCALE" --prepare-only
}

run() {
	echo "=== 抓包基准 ==="
	"${ZKI[@]}" benchmark capture

	echo "=== RAG 离线确定性基准：${RAG_DATASET} / ${RAG_SCALE} ==="
	"${ZKI[@]}" benchmark chunking offline --dataset "$RAG_DATASET" --scale "$RAG_SCALE"

	echo "=== RAG 在线端到端基准：${RAG_DATASET} / ${RAG_SCALE} ==="
	local args=(benchmark chunking online --dataset "$RAG_DATASET" --scale "$RAG_SCALE")
	if [[ -n "$RAG_TENANT" ]]; then
		args+=(--tenant "$RAG_TENANT")
	fi
	if [[ "$RAG_ONLINE_CLEANUP" == "1" ]]; then
		args+=(--cleanup)
	fi
	"${ZKI[@]}" "${args[@]}"
}

case "${1:-}" in
prepare)
	prepare
	;;
run)
	run
	;;
*)
	usage
	exit 1
	;;
esac
