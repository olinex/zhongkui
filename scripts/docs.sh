#!/usr/bin/env bash
# docs.sh - 文档站点操作（docs/，VitePress）
#
# 封装 docs/ 下的依赖安装、本地预览与静态站点构建，
# 部署到子路径时通过 DOCS_BASE 指定 base。
#
# 用法：
#   scripts/docs.sh install   # 安装站点依赖（pnpm install）
#   scripts/docs.sh dev       # 本地预览（默认注入示例备案号），额外参数原样传给 vitepress
#   scripts/docs.sh build     # 构建静态站点到 docs/.vitepress/dist
#   scripts/docs.sh preview   # 预览已构建的站点
#
# 示例：
#   DOCS_BASE=/zhongkui/ scripts/docs.sh build
#   DOCS_BASE=/docs/ DOCS_SITE_URL=https://example.com scripts/docs.sh build   # 同时生成 sitemap.xml
#   DOCS_ICP_NUMBER=京ICP备2026000000号-1 scripts/docs.sh build   # 页脚展示备案信息（不设置则不展示）
#   DOCS_ICP_NUMBER=京ICP备2026000000号-2 scripts/docs.sh dev     # 本地预览改用指定备案号
#
# 退出码：0 成功；1 失败。
set -uo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
DOCS_DIR="$ROOT_DIR/docs"

usage() {
	sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'
}

case "${1:-}" in
-h | --help | "")
	usage
	exit 0
	;;
esac

if ! command -v pnpm >/dev/null 2>&1; then
	echo "ERROR: 未找到 pnpm，请先运行 scripts/install-tools.sh ts" >&2
	exit 1
fi

case "${1:-}" in
install | dev | build | preview)
	cd "$DOCS_DIR" || exit 1
	pnpm "$@"
	;;
*)
	echo "未知子命令: $1" >&2
	usage >&2
	exit 1
	;;
esac
