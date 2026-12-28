#!/usr/bin/env bash
# ci.sh - 提交与 CI 的统一检查入口。
#
# 默认串联格式、构建、vet、测试、黄金基准回归、注释、许可证、文档、前端与部署配置漂移检查；
# 前端门禁经 scripts/check.sh web 串联 lint / lint:style / type-check / test / conventions，缺 pnpm 时跳过。
# 黄金基准回归按可运行性执行固定 medium 参数矩阵，缺环境时打印跳过原因，在线项默认跳过。
# --with-services 会先启动开发容器、执行迁移、下载 scifact medium 数据集并准备 RAG 基准索引，
# 再以严格模式要求全部基线实际执行（在线基线仍要求该环境已配置 AI 运行时）。
# config 子命令依赖 helm（可用 HELM_BIN 指定）。
#
# 用法：
#   scripts/ci.sh                  # 基础门禁（无外部依赖）
#   scripts/ci.sh --with-services  # 准备依赖后执行全量基准基线
#
# 退出码：0 全部通过；非零表示存在失败项。
set -euo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT_DIR" || exit 2

case "${1:-}" in
-h | --help)
	sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
	exit 0
	;;
"") ;;
--with-services) ;;
*)
	echo "未知参数: $1" >&2
	exit 2
	;;
esac

if [ "${1:-}" = "--with-services" ]; then
	echo "=== 准备基准依赖：开发容器 / 迁移 / scifact 数据集 / RAG 索引 ==="
	scripts/dev-containers.sh start
	scripts/dev-containers.sh create-dbs
	go run cmd/zki/main.go migrate up
	go run cmd/zki/main.go benchmark chunking offline --dataset scifact --scale medium --prepare-only
	go run cmd/zki/main.go benchmark rag e2e --dataset scifact --scale medium \
		--tenant bench-scifact-medium --prepare-index
	export ZKI_BENCH_STRICT=1
	export ZKI_BENCH_ONLINE=1
	export ZKI_BENCH_CAPTURE=1
fi

scripts/check.sh fmt
scripts/check.sh build
scripts/check.sh vet
scripts/check.sh test
scripts/check.sh bench
scripts/check.sh lint
scripts/check.sh arch
scripts/check.sh license
scripts/check.sh docs
scripts/check.sh web
scripts/check.sh config

echo "CI 检查全部通过"
