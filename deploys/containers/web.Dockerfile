#
# zhongkui 前端镜像（多架构：产物为纯静态文件、与架构无关，仅 nginx 基底按目标架构拉取）。
# 构建上下文为仓库根目录，静态产物在镜像构建阶段内编译，不再依赖预编译的 web/dist。
#
# 编译链（builder → deps → build）固定在构建平台（$BUILDPLATFORM）上执行一次：Vite / VitePress
# 只产出 JS/CSS/HTML，与目标架构无关，因此不存在需要交叉编译的产物；多架构构建只让 runtime
# 阶段按目标架构拉取 nginx 基底镜像，再 COPY 同一份制品。若不加该约束，BuildKit 会为每个目标
# 平台各求值一次编译链，arm64 分支将以 QEMU 模拟重跑 Node 构建（实测多花约 22 分钟）。
#
# 五个构建步骤：
#   步骤 1  builder   前端编译环境：Node 26 + pnpm 10（corepack 启用，镜像源可覆盖）。
#   步骤 2  runtime   最终运行环境：nginx 基底 + 运行期环境变量。
#   步骤 3  deps      Node 包环境：只引入 package.json / pnpm-lock.yaml 并安装依赖，
#                     源码变更不会触发重新安装。
#   步骤 4  build     制品构建：引入源码，串行编译控制台（web/）与文档站（docs/）静态产物。
#                     类型检查不在镜像内执行，由 CI 门禁承担（scripts/web.sh type-check）。
#   步骤 5  装配      把两份静态产物与 nginx 配置注入运行环境。
#
# 本地手工构建（需 BuildKit，Docker 23+ 默认启用；构建平台由 $BUILDPLATFORM 自动填充）：
#   scripts/image.sh web v1.2.3
#   docker build -f deploys/containers/web.Dockerfile -t zhongkui-web:local .
#   docker build -f deploys/containers/web.Dockerfile --build-arg VITE_DOCS_URL=/docs/ -t zhongkui-web:local .
#
# Vite 构建时把 API 基址固定为同源 /api/v1，由 Nginx 反向代理到 ZKI_API_UPSTREAM；
# 文档站部署在 /docs/ 子路径，回跳控制台地址 /console 由 nginx 302 到 /（见 nginx.conf.template）。
#
# 运行期环境变量：
#   ZKI_API_UPSTREAM   后端 API 地址，默认 http://zki:8080
#

# 基底镜像与镜像源可通过 --build-arg 覆盖（CI 中指向国内镜像加速地址）。
ARG NODE_IMAGE=node:26-bookworm-slim
ARG NGINX_IMAGE=nginx:1.27-alpine
ARG NPM_REGISTRY=https://repo.huaweicloud.com/repository/npm
# 钉死 pnpm 版本，让依赖层稳定命中缓存。
ARG PNPM_VERSION=10.34.9
# 控制台与文档站的构建期参数（Vite / VitePress 在编译期固化）。
ARG VITE_ZHONGKUI_BASE_URL=/api/v1
ARG VITE_DOCS_URL=/docs/
ARG DOCS_BASE=/docs/
# 文档站对外地址（协议 + 域名，如 https://example.com）：设置后才会生成 sitemap.xml，
# 留空则不产出，避免把错误域名写进搜索引擎。
ARG DOCS_SITE_URL=
ARG DOCS_CONSOLE_URL=/console
# 构建标识：控制台展示在页面右下角、文档站展示在页面底栏，用于把线上页面与 tag / commit 对应；
# 两者共用同一组变量（同一次构建注入同一组值），未注入时回落到各自的默认值（dev / unknown）。
ARG VITE_BUILD_TAG=dev
ARG VITE_BUILD_COMMIT=unknown
# 备案信息（控制台与文档站页脚）：留空则整块不渲染，内网部署无需设置。
# 只给备案号时链接回落到官方查询入口，链接也可单独覆盖。
ARG VITE_ICP_NUMBER=
ARG VITE_ICP_URL=
ARG VITE_POLICE_NUMBER=
ARG VITE_POLICE_URL=
ARG DOCS_ICP_NUMBER=
ARG DOCS_ICP_URL=
ARG DOCS_POLICE_NUMBER=
ARG DOCS_POLICE_URL=

# ============================================================
# 步骤 1：前端编译环境（Node + pnpm）
# ============================================================
# 固定到构建平台：编译链只原生执行一次，deps / build 继承该平台，
# 两个目标架构的 final 阶段共用同一份静态产物。
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS builder

# 公共镜像源与超时配置：默认华为云镜像；registry.npmmirror.com 在部分 CI 节点上频繁超时。
# 备选：https://mirrors.cloud.tencent.com/npm（腾讯云）、https://registry.npmjs.org（官方）
ARG NPM_REGISTRY
ARG PNPM_VERSION
# 只保留 corepack 装 pnpm 必须的 registry；pnpm install 的重试/超时配置下移到 deps 阶段。
ENV npm_config_registry=${NPM_REGISTRY}

# corepack + pnpm 版本固定：已有满足主版本要求的 pnpm 时直接复用，
# 否则用 corepack 安装，无 corepack 的精简镜像回退到 npm。
RUN set -eux; \
    if command -v pnpm >/dev/null 2>&1 && [ "$(pnpm --version | cut -d. -f1)" -ge "${PNPM_VERSION%%.*}" ]; then \
      echo "复用已有 pnpm $(pnpm --version)"; \
    elif command -v corepack >/dev/null 2>&1; then \
      corepack enable; \
      corepack prepare "pnpm@${PNPM_VERSION}" --activate; \
    else \
      npm install -g "pnpm@${PNPM_VERSION}"; \
    fi; \
    pnpm --version
# 注意：本阶段只装 pnpm，不设置 pnpm install 专用的 npm_config_fetch_* 重试参数——
# 那些参数只在 deps 阶段真正执行 pnpm install 时才需要，
# 提前放在 builder 会导致 CI 改超时配置时连带让本层缓存也失效。

WORKDIR /src

# ============================================================
# 步骤 2：最终运行环境（nginx）
# ============================================================
FROM ${NGINX_IMAGE} AS runtime

ENV NGINX_ENVSUBST_FILTER=ZKI_API_UPSTREAM \
    ZKI_API_UPSTREAM=http://zki:8080

EXPOSE 80

# ============================================================
# 步骤 3：Node 包环境（依赖层独立缓存）
# ============================================================
# 控制台与文档站是两个独立的 pnpm 项目，各自只引入清单与锁文件后安装依赖。
FROM builder AS deps

# pnpm install 的重试/超时配置只在本阶段真正执行 install 时才需要，
# 放在 builder 顶部会让 CI 改超时配置时连带使 corepack 装 pnpm 的层也失效。
ENV npm_config_fetch_retries=5 \
    npm_config_fetch_timeout=600000 \
    npm_config_fetch_retry_mintimeout=10000 \
    npm_config_fetch_retry_maxtimeout=60000

COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./web/
COPY docs/package.json docs/pnpm-lock.yaml ./docs/

# 控制台与文档站是两个独立 pnpm 项目，锁文件已 COPY 进来，直接按锁文件安装
RUN set -eux; \
    cd /src/web && pnpm install --frozen-lockfile; \
    cd /src/docs && pnpm install --frozen-lockfile

# ============================================================
# 步骤 4：引入源码并编译静态产物
# ============================================================
# 控制台与文档站串行构建：内存受限环境下两个 Node 构建并发会触发 OOM。
# 构建上下文不含 .git，关闭 lastUpdated，避免 VitePress 调用 git 失败。
# 镜像内只跑生产构建：vue-tsc 与 vite build 并发会争抢 2 核 CPU，类型检查改由 CI 门禁承担。
FROM deps AS build

ARG VITE_ZHONGKUI_BASE_URL
ARG VITE_DOCS_URL
ARG DOCS_BASE
ARG DOCS_SITE_URL
ARG DOCS_CONSOLE_URL
ARG VITE_BUILD_TAG
ARG VITE_BUILD_COMMIT
ARG VITE_ICP_NUMBER
ARG VITE_ICP_URL
ARG VITE_POLICE_NUMBER
ARG VITE_POLICE_URL
ARG DOCS_ICP_NUMBER
ARG DOCS_ICP_URL
ARG DOCS_POLICE_NUMBER
ARG DOCS_POLICE_URL
# Node 编译堆上限（可选）：CI 小内存机器上压低 Vite/VitePress 堆峰值，
# 未传时默认 --max-old-space-size=3072，这里允许外部覆盖。
ARG NODE_OPTIONS

COPY . .

# 构建期 ENV 放在 COPY . . 之后、build 之前，
# 这样 VITE_* / NODE_OPTIONS 变更只失效本层及之后的 build，
# 不影响上方 COPY . . 与 deps 阶段的 pnpm install 缓存。
ENV VITE_ZHONGKUI_BASE_URL=${VITE_ZHONGKUI_BASE_URL} \
    VITE_DOCS_URL=${VITE_DOCS_URL} \
    DOCS_BASE=${DOCS_BASE} \
    DOCS_SITE_URL=${DOCS_SITE_URL} \
    DOCS_CONSOLE_URL=${DOCS_CONSOLE_URL} \
    VITE_BUILD_TAG=${VITE_BUILD_TAG} \
    VITE_BUILD_COMMIT=${VITE_BUILD_COMMIT} \
    VITE_ICP_NUMBER=${VITE_ICP_NUMBER} \
    VITE_ICP_URL=${VITE_ICP_URL} \
    VITE_POLICE_NUMBER=${VITE_POLICE_NUMBER} \
    VITE_POLICE_URL=${VITE_POLICE_URL} \
    DOCS_ICP_NUMBER=${DOCS_ICP_NUMBER} \
    DOCS_ICP_URL=${DOCS_ICP_URL} \
    DOCS_POLICE_NUMBER=${DOCS_POLICE_NUMBER} \
    DOCS_POLICE_URL=${DOCS_POLICE_URL}

# 串行构建：内存受限环境下两个 Node 构建并发会触发 OOM。
# DOCS_LAST_UPDATED=false 是静态默认值（构建上下文不含 .git）。
# NODE_OPTIONS 未传时给 Vite/VitePress 一个保守的堆上限。
RUN set -eux; \
    export DOCS_LAST_UPDATED=false; \
    export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=3072}"; \
    cd /src/web && pnpm build-only; \
    cd /src/docs && pnpm build

# ============================================================
# 步骤 5：把制品注入最终运行环境
# ============================================================
FROM runtime AS final

# nginx 基底自带 busybox wget，探测根路径即可（默认配置返回 404 但不影响进程存活）。
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -qO- http://localhost/ >/dev/null || exit 1

COPY deploys/binary/nginx.conf.template /etc/nginx/templates/default.conf.template
COPY --from=build /src/web/dist /usr/share/nginx/html
COPY --from=build /src/docs/.vitepress/dist /usr/share/nginx/html/docs
