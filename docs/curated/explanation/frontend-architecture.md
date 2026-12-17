# 前端应用架构

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`web/src/main.ts`、`web/src/router/index.ts`、`web/src/apis/base.ts`、`web/src/stores`、`web/src/layouts`、`web/package.json`

面向：需要在 zhongkui 管理端新增页面、扩展接口或排查前端行为问题的研发。
> 目标：读完之后能回答——一个页面从打开到出数据经过哪些层、路由与守卫的职责边界在哪、接口与类型契约怎么组织、跨页状态放在哪、流式响应怎么接、构建与门禁怎么跑。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；视觉基座见 `frontend-design-system.md`，功能开关见 `frontend-feature-flags.md`，本文不重复。

---

## 1. 结论摘要

`web/` 是 Vue 3.5 + Vuetify 4.2 + Pinia + vue-i18n 的单页应用，面向运维与安全运营人员操作网络流量审计平台。当前实现的骨架特征如下：

1. **入口极薄**：`web/src/main.ts` 只做四件事——注入 `Buffer` 全局、引入 `styles/main.scss`、`registerPlugins(app)`、`app.mount("#app")`；没有任何业务装配。
2. **路由由文件系统生成**：`unplugin-vue-router` 按 `web/src/pages/**` 生成路由（当前 45 个 `.vue`），页面用 `<route lang="yaml">` 声明 `name` 与 `meta`，仓库里没有手写路由表。
3. **布局由页面显式包裹**：`setupLayouts(routes)` 仍然生效，但仓库没有 `layouts/default.vue`，因此布局不是自动套壳——每个页面在自己的模板里写 `<main-layout current-nav="...">` 或 `<central-layout>`，首页则自建 `v-layout` + `app-header`（无侧边栏）。
4. **单一 HTTP 出口**：全部请求走 `web/src/apis/base.ts` 的 `axios` 实例，领域模块只返回 `AxiosPromise`，由 `getResponse` 统一按 **HTTP 状态码**分流到 `success / failed / noResponse / noRequest` 回调。
5. **认证凭据在 Cookie**：前端不注入任何鉴权请求头；401 由响应拦截器广播 `AUTH_FAILED_EVENT`，路由模块订阅后复位会话并跳转 401 页。
6. **守卫串起启动链**：用户态初始化 → 语言段校验 → 登录态（可刷新恢复）→ 前端配置同步 → 租户校正 → 功能开关预取 → 功能门禁 → 语言切换 → 枚举预取 → 标题。
7. **跨页远端状态收敛在少数 store**：枚举注册表、功能开关、用户授权、前端配置同步各占一个 Pinia store；其余 store 只承载本地偏好或单次运行态。
8. **流式能力不复用 axios**：SSE 由 `web/src/apis/ai.ts` 的两个 `fetch + ReadableStream` 实现承担，返回中止函数；助手事件流带 `id:` 续播游标，并由 `stores/agentRun.ts` 持有订阅所有权。
9. **类型分两层**：跨模块基础类型在 `web/src/types/index.ts`，接口出入参在 `web/src/apis/@types/*.ts`（16 个文件，命名 `{Entity}{Action}In|Out`）。
10. **前端门禁与构建同源**：`npm run build` 先跑 `vue-tsc` 再跑 `vite build`；ESLint 禁止显式 `any`，Stylelint 拦截字面量颜色，样式层文件另行豁免。

一句话概括：**文件系统即路由、页面自选布局、单一 axios 出口加单一 SSE 通道、跨页状态收敛到少数 store、视觉与文案分别由四层令牌与两份语言包单向供给。**

---

## 2. 范围与边界

| 负责 | 不负责（见对应文档） |
| --- | --- |
| 应用装配、插件注册、路由生成与守卫 | 设计令牌、色板、组件视觉基线（`frontend-design-system.md`） |
| 布局骨架与页面组织 | 功能开关的数据来源与不可用态（`frontend-feature-flags.md`） |
| API 层契约、请求封套、错误分流 | 后端视图层与鉴权中间件实现（`request-access-control.md`） |
| Pinia store 职责与持久化键 | AI 回合状态机与 SSE 协议语义（`ai-assistant-sse-schema.md`） |
| i18n 组织与语言切换 | 前端规范全文（`agent-docs/frontend-core.md`） |
| SSE 客户端实现与生命周期 | 表单校验规则细节（`agent-docs/frontend-core.md` 的 Form Validation） |
| 构建、类型检查、代码门禁 | 发布与镜像（`ops-docs-release.md`） |

不覆盖的内容还有：单元测试设施（当前 `web/` 没有测试脚本，门禁只有 `type-check` / `lint` / `lint:style`），以及 PWA、SSR 等未启用的能力。

---

## 3. 目录分层

| 目录 / 文件 | 职责 | 关键约束 |
| --- | --- | --- |
| `web/src/main.ts` | 应用入口 | 只做装配，不写业务 |
| `web/src/App.vue` | 根组件：`v-app` + `router-view` + 全局浮层 | 助手抽屉只在登录态挂载 |
| `web/src/plugins/` | i18n / pinia / vuetify / router 注册与 `v-request` 指令 | 新增全局插件只在此登记 |
| `web/src/router/index.ts` | 路由实例、全局守卫、鉴权失败跳转 | 重定向一律 `next(location)` 或 `push` |
| `web/src/layouts/` | `MainLayout.vue`（侧边栏布局）、`CentralLayout.vue`（全屏居中） | 页面显式包裹，无自动套壳 |
| `web/src/pages/` | 45 个页面，按业务域分子目录 | 文件名即路径，`[language]` 为语言段 |
| `web/src/components/` | 98 个组件，10 个子目录按用途划分 | 自动注册，禁止手动 import |
| `web/src/apis/` | 17 个领域 API 模块 + `base.ts` 客户端 | 只返回 `AxiosPromise`，不处理 UI 反馈 |
| `web/src/apis/@types/` | 16 个接口类型文件 | 命名 `{Entity}{Action}In|Out` |
| `web/src/stores/` | 10 个 Pinia store + `local.ts` 持久化封装 | Options 风格，禁止跨 store 直接改状态 |
| `web/src/schemas/` | 12 个 yup 校验 schema | 单行文本统一 `.transform(trim)` |
| `web/src/locales/` | `en.yaml` / `zhHans.yaml` | 两份文件键集合必须一致 |
| `web/src/styles/` | `tokens.scss` / `main.scss` / `settings.scss` | 四层体系的实现载体 |
| `web/src/utils/` | 28 个纯函数工具模块 | 不持有响应式状态 |
| `web/src/directives/` | `v-request`（防重复点击 + 加载态） | 只管理 DOM，不吞 handler 错误 |
| `web/src/types/` | 跨模块基础类型与枚举 | 只放与接口无关的公共类型 |

```mermaid
flowchart TD
  E["main.ts<br/>装配与挂载"] --> PL["plugins/index.ts<br/>i18n / pinia / vuetify / router / v-request"]
  PL --> RT["router/index.ts<br/>文件系统路由 + 全局守卫"]
  RT --> LY["layouts<br/>MainLayout / CentralLayout"]
  LY --> PG["pages/**<br/>45 个页面"]
  PG --> CP["components/**<br/>98 个组件"]
  PG --> AP["apis/**<br/>领域 API 模块"]
  PG --> ST["stores/**<br/>Pinia Options Store"]
  AP --> BS["apis/base.ts<br/>拦截器 + getResponse"]
  ST --> BS
  PG --> LC["locales/{en,zhHans}.yaml"]
  PG --> SX["styles<br/>tokens / main / settings"]
```

这张图表达的是单向依赖：页面是唯一的编排层，它同时向下依赖组件、API、store、语言包与样式；`stores` 与 `apis` 之间只有 `getResponse` 一条通道，**组件不直接调用 axios，store 也不直接拼 URL**。布局比页面更靠上，因为它只提供外壳与插槽，不含业务。

---

## 4. 启动与一次页面加载

| 阶段 | 时机 | 行为 | 代码位置 |
| --- | --- | --- | --- |
| 1 模块求值 | 入口 import | `window.Buffer = Buffer`（`casbin` 依赖 Node Buffer，由 `vite-plugin-node-polyfills` 兜底） | `main.ts` |
| 2 样式注入 | 入口 import | 引入 `@/styles/main.scss`，与 Vuetify 样式共同进入产物 | `main.ts` |
| 3 插件注册 | `registerPlugins` | `i18n → pinia → vuetify → router`，再注册 `v-request` 指令 | `plugins/index.ts` |
| 4 挂载 | `app.mount` | 渲染 `App.vue`：`v-app` 主题取自 `appStore.theme` | `App.vue` |
| 5 会话订阅 | `onBeforeMount` | `userStore.refreshEventOn(mitter)`：订阅令牌刷新事件并触发 `init()` | `App.vue` |
| 6 枚举预取 | `onMounted` | `useEnumsStore().prefetch(appStore.language)` | `App.vue` |
| 7 首次导航 | 守卫 | 语言段校验 → 登录态 → 配置同步 → 功能开关 → 功能门禁 | `router/index.ts` |
| 8 页面渲染 | `router-view` | 页面自选布局包裹，`onMounted` 内发起自己的首批请求 | 各页面 |

```mermaid
sequenceDiagram
  participant B as 浏览器
  participant M as main.ts
  participant PL as plugins
  participant AP as App.vue
  participant GD as 全局守卫
  participant PG as 页面组件
  B->>M: 加载入口模块
  M->>M: window.Buffer / 引入 styles/main.scss
  M->>PL: registerPlugins(app)
  PL->>PL: i18n → pinia → vuetify → router → v-request
  M->>AP: app.mount("#app")
  AP->>AP: onBeforeMount 订阅刷新并 init 用户态
  AP->>AP: onMounted 预取当前语言枚举
  GD->>GD: 语言段校验 / 登录态 / 配置同步 / 功能开关
  GD->>PG: next() 后渲染
  PG->>PG: 自选布局包裹 + 首次列表请求
```

上图说明启动期存在**两条并行时间线**：一条是 Vue 的生命周期（挂载后立即预取枚举），另一条是路由守卫（首次导航可能早于/晚于挂载完成）。`router/index.ts` 的鉴权订阅刻意写在模块顶层而非组件内，就是为了覆盖「守卫在首次导航中发起请求、此时组件尚未挂载」的 401 情况。

`router-view` 带 `:key="route.params.language"`：语言段变化会整体重建页面组件，因此切换语言等于一次「软刷新」，未提交的表单会丢失（见第 18 章）。

---

## 5. 路由与守卫

### 5.1 路由生成

- `unplugin-vue-router` 扫描 `web/src/pages/`，把目录结构映射为路由，并生成类型声明 `web/src/typed-router.d.ts`。
- `vite-plugin-vue-layouts` 的 `setupLayouts(routes)` 仍然调用，但由于仓库没有 `layouts/default.vue`，**它不会注入任何默认布局**。
- 顶部捕获全部未匹配路径：`pages/[...path].vue` 会把 `path` 原样写入 `redirect` 并跳转 404。
- 动态段：`[language]`（语言）、`[type]`（流量模型）、`[id]`（文档详情）。

### 5.2 `meta` 字段

| 字段 | 类型 | 作用 | 读取方 |
| --- | --- | --- | --- |
| `title` | i18n 键 | 写入 `document.title` | 守卫末尾 |
| `requiresAuth` | boolean | 是否要求登录态，并触发配置同步/功能开关/功能门禁 | 守卫 |
| `requiresPerm` | boolean | 声明该页需要权限点 | **当前无人读取**（权限由导航过滤与后端 403 承担） |
| `guestOnly` | boolean | 仅面向未登录用户（登录页） | 守卫 |

`requiresPerm` 在 44 个页面中被声明，但 `web/src` 内没有任何 `.ts` 读取 `to.meta.requiresPerm`。这是一个需要明确的事实：**页面级权限不做前端拦截**，用户直接输入 URL 仍会渲染页面，权限缺口由接口 403 暴露。

### 5.3 守卫执行顺序

| # | 判断 | 不满足时 | 备注 |
| --- | --- | --- | --- |
| 1 | `requiresAuth` 或 `guestOnly` 且用户态未初始化 | 先 `await userStore.init()` | 避免把「尚未加载完」误判为未登录 |
| 2 | `to.path === "/"` | 重定向到 `Home`（带当前语言） | 原子 `next(location)` |
| 3 | 语言段合法 | 重定向 404 并带 `redirect` | `isEnumValue(SupportLanguage, lang)` |
| 4 | `guestOnly` 且已登录且 `force !== "1"` | 重定向「已登录」中转页 | 中转页选「仍要登录」带 `force=1` 回来 |
| 5 | `requiresAuth` 且会话有效 | 重定向 401 并带 `redirect` | `ensureValid` 先尝试刷新恢复 |
| 6 | `requiresAuth && exists` | 依次 `configSync.init()` → `ensureTenantVisible()` → `features.load()` | 三个副作用都在守卫内完成 |
| 7 | 路由对应功能已开启 | 先 `load(true)` 强刷一次，仍关闭则 `push` 到说明页 | 详见 `frontend-feature-flags.md` |
| 8 | 语言一致 / 枚举预取 / 标题 | 切换语言、`enums.prefetch(lang)`、写 `document.title` | 预取按语言去重 |

```mermaid
flowchart TD
  A["进入 beforeEach"] --> B{"requiresAuth 或 guestOnly<br/>且用户态未初始化?"}
  B -- 是 --> C["await userStore.init()"]
  B -- 否 --> D
  C --> D{"path 为 / ?"}
  D -- 是 --> E["重定向 Home"]
  D -- 否 --> F{"语言段合法?"}
  F -- 否 --> G["重定向 404 并带 redirect"]
  F -- 是 --> H{"guestOnly 且已登录<br/>且 force != 1?"}
  H -- 是 --> I["重定向 Already Signed In"]
  H -- 否 --> J{"requiresAuth 且会话无效?"}
  J -- 是 --> K["重定向 401 并带 redirect"]
  J -- 否 --> L["configSync.init<br/>ensureTenantVisible<br/>features.load"]
  L --> M{"路由功能键已开启?"}
  M -- 否 --> N["load(true) 强刷后仍关闭 → push 说明页"]
  M -- 是 --> O["语言切换 / 枚举预取 / 标题"]
  N --> O
  O --> P["next()"]
```

这张图的关键点是：**所有重定向都用 `next(location)` 结束本次导航**。代码注释明确记录过代价——沿用 `router.replace` 后继续执行再 `next()` 会让同一次导航派生两条导航，二者可能互相取消，表现为「失效会话进入 401 页后停在原地」。

### 5.4 守卫之外的两条兜底

- **鉴权失效广播**：`apis/base.ts` 的响应拦截器在 401 时 `mitter.emit(AUTH_FAILED_EVENT)`；`router/index.ts` 模块顶层订阅，仅当「已登录且不在 401 / 登录页」时 `signOut()` 并 `replace` 到 401（带 `redirect`）。订阅必须早于挂载求值，否则会漏掉首次导航阶段的 401。
- **动态 import 失败自愈**：`router.onError` 捕获 `Failed to fetch dynamically imported module`，用 `localStorage["vuetify:dynamic-reload"]` 做一次性标记后 `location.assign` 重载；`router.isReady()` 后清除标记，避免死循环。

---

## 6. 布局与外壳

| 布局 | 使用者 | 结构 | 关键约束 |
| --- | --- | --- | --- |
| `MainLayout.vue` | 业务页面（导航内 7 个分组下的页面） | `v-app-bar` + `v-navigation-drawer` + `v-main` | 必填 prop `current-nav`；抽屉 `width="220"`、`rail` + `expand-on-hover` |
| `CentralLayout.vue` | 认证页（4）、错误页（2）、功能不可用页 | `v-main` + `.zk-centered-layout` | 页面只提供内容，宽度/高度/滚动由骨架承担 |
| 页面自建 | 首页 `pages/[language]/index.vue` | `v-layout` + `app-header` + `v-main` | 首页无侧边栏，用于未登录可访问 |

`MainLayout` 的槽位契约：

| 槽位 | 用途 |
| --- | --- |
| `prepend` | 内容区之上的附加内容（选填） |
| `body` | 页面主体，落在 `v-sheet rounded="lg"` 内 |
| `append` | 主体之后的附加内容（选填） |
| 抽屉 `#append` | 「固定展开」按钮，偏好持久化到 `localStorage["nav-pinned"]` |

内容区固定为 `v-container class="px-4 px-md-6 pt-0 pb-4 pb-md-6 zk-page-container"`，顶部内边距刻意清零，让面包屑的 `padding-block` 独占顶隙；页面不得自加 `max-width` 或调整内边距。

`App.vue` 还承载三个全局浮层：`ScrollToBottomFab`（直达底部）、`AssistantDrawer`（**仅 `userStore.valid` 时挂载**，登录态失效即 `close()` 并卸载）、`v-snackbar-queue`（`appStore.messages`）。

---

## 7. API 层与请求封套

### 7.1 客户端实例

| 配置 | 值 | 说明 |
| --- | --- | --- |
| `baseURL` | `process.env.ZHONGKUI_BASE_URL`，缺省 `http://localhost:8080/api/v1` | 由 `vite.config.mts` 的 `define` 从 `VITE_ZHONGKUI_BASE_URL` 注入 |
| `timeout` | 15000 ms | 全局默认；长耗时接口在调用点显式覆盖 |
| `withCredentials` | `true` | 凭据只走 HttpOnly Cookie |
| 默认头 | `Accept` / `Content-Type: application/json` | 请求拦截器按需改写 |

请求拦截器做三件事（`apis/base.ts`）：

1. **FormData 特判**：`config.data instanceof FormData` 时删除 `Content-Type`，否则 axios 会把 FormData 序列化成 JSON，后端报「请求体格式错误」。
2. **语言头**：缺失时补 `Accept-Language` 与 `Content-Language`，取值 `appStore.language`。
3. **租户头**：缺失时补 `X-Tenant`，值为 `encodeURIComponent(appStore.tenant)`——租户名可能含中文，而请求头只允许 Latin-1，不编码会直接抛「String contains non ISO-8859-1 code point」。

### 7.2 一次请求的时序

```mermaid
sequenceDiagram
  participant P as 页面 / 组件
  participant A as apis/xxx.ts
  participant B as apis/base.ts
  participant S as 后端 /api/v1
  participant G as getResponse
  P->>A: 调用 xxxListGet(params)
  A->>B: request.post(path, body)
  B->>B: 请求拦截器：FormData / 语言头 / X-Tenant
  B->>S: HTTP POST（携带 HttpOnly Cookie）
  S-->>B: {code, summary, data | details}
  B-->>G: AxiosPromise
  G->>G: 按 HTTP 状态与异常类型归类 Status
  G-->>P: success / failed / noResponse / noRequest
```

这张图说明「业务模块保持裸 `AxiosPromise`」的意义：`getResponse` 可以在任意调用点选择需要哪几个回调，而 API 模块不需要知道调用方要弹什么提示。

### 7.3 `getResponse` 契约

```ts
getResponse<Data>(
  request: AxiosPromise,
  success: (rsp: SuccessResponse<Data>, headers: BaseHeaders) => Promise<void>,
  failed?: (rsp: ErrorResponse, headers: BaseHeaders) => Promise<void>,
  noResponse?: (req: XMLHttpRequest) => Promise<void>,
  noRequest?: (msg: string) => Promise<void>,
  final?: () => Promise<void>,
): Promise<Status>
```

| 情形 | 命中回调 | 返回 `Status` |
| --- | --- | --- |
| HTTP 200 | `success` | `Success` |
| 非 200 但有响应 | `failed` | `Fail` |
| 异常且带 `err.response` | `failed` | `Fail` |
| 异常且带 `err.request`（无响应） | `noResponse` | `NoResponse` |
| 异常只有 `err.message`（请求未发出） | `noRequest` | `NoRequest` |
| 对应回调缺省 | 静默丢弃 | 保持初值 `Success` |

两条必须理解的约定：

- **回调按 HTTP 状态码分流，不按业务码分流**。`success` 收到的是 `SuccessResponse<Data>`（`code` / `summary` / `data`），`failed` 收到的是 `ErrorResponse`（`code` / `summary` / `details?`）。业务错误码因此天然与 HTTP 语义分离：后端 `ErrAuthorizeFailed` 是「HTTP 403 + body code 1008」，前端 `failed` 里读的是 `rsp.code === 1008`。
- **`CustomCode` 分区间维护**：基础错误码 1000-1099，1100-1199 通用与账户，1200-1299 标签，1300-1399 AI 助手，1400-1499 平台与运维（`apis/@types/base.ts`）。

另有 `apiRequestURL(path)`：把后端下发的完整 `/api/v1/...` 能力路径重建为绝对地址，避免 axios 二次拼接 baseURL 得到 `/api/v1/api/v1/...`。

### 7.4 领域 API 模块

| 模块 | 领域 |
| --- | --- |
| `admin.ts` | 用户 / 角色 / 用户组 / 租户 / 采集器 / 系统状态 |
| `user.ts` | 登录、令牌刷新、授权信息、头像、前端配置同步 |
| `ai.ts` | 会话 / 消息 / 审批 / 知识库 / 检索试运行（含 SSE） |
| `llm.ts`、`etl.ts`、`datasource.ts` | 模型与档位、ETL 队列任务定时、数据源 |
| `traffic.ts`、`tagEvent.ts`、`metrics.ts` | 流量查询、标签规则与事件、指标 |
| `notification.ts`、`periodicReport.ts`、`feedbackLoop.ts`、`configSync.ts` | 通知、周期报告、识别闭环、配置同步 |
| `features.ts`、`enums.ts`、`service.ts`、`base.ts` | 功能开关、枚举注册表、服务信息、HTTP 基础 |

---

## 8. 类型定义与枚举注册表

### 8.1 类型分层

| 位置 | 内容 | 约定 |
| --- | --- | --- |
| `web/src/types/index.ts` | `SupportLanguage`、`HttpHeader`、`BackendDataType`、`SearchAction`、分页基础结构 | 与接口无关的跨模块类型 |
| `web/src/apis/@types/*.ts` | 16 个文件，按领域一一对应 | `{Entity}{Action}In` / `Out`，如 `SearchIn` / `SearchOut` |
| `web/src/components/@types/*.ts` | 组件 props 契约（`base` / `charts` / `detail` / `forms` / `meta` / `table`） | 组件族共享 |
| `web/src/typed-router.d.ts`、`auto-imports.d.ts`、`components.d.ts` | 构建期生成 | 不手改 |

`BackendDataType` 是表头渲染的单一依据：`SearchTable` 用它决定单元格展示形态；`SearchAction` 是筛选动作枚举（含 `fts` 全文检索）。

### 8.2 枚举注册表

后端把枚举值空间与翻译统一注册，前端只做缓存与查询：

| 能力 | 入口 | 语义 |
| --- | --- | --- |
| 单类获取 | `POST /admin/enum/get`（`enumGet({type, lang})`） | 返回 `{type, entries:[{key,value,label}]}` |
| 全量获取 | `POST /admin/enum/list`（`enumList({lang})`） | 返回 `{types:[...]}`，守卫每次导航前预取当前语言 |
| 缓存键 | `${type}:${lang}` | 失败不写缓存，允许重试 |
| 在途去重 | `inflight` / `listInflight` | 同一键复用同一 Promise |
| 取值解析 | `labelOf(type, value, lang)` | 先按 `value` 再按 `key` 匹配，未命中回退原值 |
| 类名常量 | `web/src/utils/enums.ts` 的 `EnumClass` | 40+ 个类名，消费点禁止手写字面量 |

缓存策略的前提是「枚举值空间只在后端进程重启后才变化」，因此按语言**永久缓存**；`clear()` 仅用于登出等显式重置场景。

---

## 9. Pinia store 职责边界

| Store | 拥有什么 | 权威来源 | 持久化 |
| --- | --- | --- | --- |
| `app` | 主题、语言、当前租户、全局提示队列 | 本地偏好 | `localStorage`（经 `local.ts`） |
| `user` | 登录态、用户信息、可见租户、casbin `Enforcer` | 服务端授权信息 | 否（令牌在 Cookie） |
| `features` | 功能键 → 是否开启 / 不可用原因 | 后端功能注册表 | 否（按语言内存缓存） |
| `enums` | 枚举类 → 条目（按语言） | 后端枚举注册表 | 否（永久内存缓存） |
| `configSync` | 同步开关、乐观锁哈希/版本、最近快照 | 服务端前端配置 | 否（配置本体在 `localStorage`） |
| `quickStart` | 首页快速开始分组与链接 | 本地配置 | `localStorage["quick-start"]` |
| `assistant` | 助手抽屉开关 | 内存 | 否 |
| `agentRun` | 运行态（`lastSeq`、状态、块、待审批）与 SSE 订阅句柄 | 后端事件流 | `lastSeq` 按会话持久化 |
| `notificationChannel` | 通知渠道类型注册表 | 后端 | 否（首次加载成功后缓存） |
| `local.ts`（非 store） | 全部 `localStorage` 读写 | 浏览器 | — |

```mermaid
flowchart LR
  APP["app<br/>主题/语言/租户"] --> LOCAL["local.ts<br/>localStorage"]
  APP --> SYNC["configSync<br/>乐观锁推送"]
  USER["user<br/>授权与租户可见集"] --> APP
  QUICK["quickStart<br/>快速开始清单"] --> SYNC
  NAV["navigation.ts<br/>权限点 + 功能键"] --> USER
  NAV --> FEAT["features<br/>可用性"]
  RUN["agentRun<br/>SSE 订阅所有权"] --> LOCAL
```

图里两条约束值得强调：

- **`local.ts` 是唯一写 `localStorage` 的地方**（`utils/column.ts` 的表格列配置是既定例外，`configSync` 采集它时用 `table-columns:` 前缀识别）。store 想持久化一律经 `localManager`。
- **`app` 的 setter 会通知配置同步**：`asTenant` / `asLanguage` / `toggleTheme` 结束前都调用 `configSync.notifyLocalChange()`，这是「页面配置跟随用户跨设备一致」的起点。

持久化键一览（`stores/local.ts`）：

| 键 | 含义 |
| --- | --- |
| `theme` | `dark`（默认）/ `light` |
| `tenant` | 当前租户，缺省 `default` |
| `locale` | 语言，缺省由 `navigator.language` 与 `DEFAULT_LOCALE`（`en`）匹配 |
| `nav-pinned` | 侧边栏是否固定展开 |
| `quick-start` | 快速开始分组 JSON |
| `scroll-fab-pos` | 直达底部按钮拖动位置 |
| `agent-run-seq-<id>` | 某会话最后已消费的 SSE 事件序号 |
| `agent-thinking` | 助手「思考」开关偏好 |
| `agent-active-session` | 上次选中的助手会话 |
| `agent-queue-<id>` | 某会话的待发提问队列 |

---

## 10. i18n 组织

| 维度 | 实现 |
| --- | --- |
| 语言集合 | `SupportLanguage`：`en`、`zh-Hans`（`web/src/types/index.ts`） |
| 语言包 | `web/src/locales/en.yaml`（2812 行）、`zhHans.yaml`（2806 行） |
| 编译 | `@intlify/unplugin-vue-i18n`（`defaultSFCLang: yaml`，`include: src/locales/**`），产物经虚拟模块 `messages` 引入 |
| 实例 | `createI18n({ legacy: false, locale: localManager.getLanguage(), fallbackLocale: "en" })` |
| Vuetify 文案 | 以 `$vuetify` 合并进同一实例，组件内置文案随语言切换 |
| 语言选择器 | `utils/options.ts` 的 `SUPPORT_LANGUAGES`（唯一来源，顶栏与通知目标共用） |
| 切换路径 | `[language]` 路由段；`asLanguagePath(route, language)` 保留其余参数 |
| 页面标题 | `meta.title` 经守卫写入 `document.title` |
| 校验文案 | `utils/i18n.ts` 对 yup `setLocale` 与 vee-validate `setLocale` 逐条绑定到 `validation.*` 键 |
| 日期 / 时长 | `localeDateFormat` / `localeTimeFormat` / `localeDatetimeFormat` / `localDurationFormat`（与后端 `time.Duration` 文本对齐） |

语言包的顶层命名空间（按 `zhHans.yaml` 顺序）为：`navbar`、`model`、`chart`、`enum`、`action`、`guide`、`apiAggregation`、`fingerprint`、`title`、`home`、`page`、`profile`、`summary`、`notice`、`inputType`、`unit`、`option`、`cron`、`markdown`、`validation`、`footer`、`notify`、`bpf`。

`model.*` 的结构固定为 `__base` + 每实体 `name` / `field` / `type`，且字段键必须与接口 JSON 字段（camelCase）一致——`SearchTable` 的表头与筛选标题就是 `t("model.{modelName}.field.{name}")`，键不一致会直接显示成键路径。

---

## 11. 权限与功能开关

| 机制 | 数据来源 | 作用点 | 失败表现 |
| --- | --- | --- | --- |
| 权限点 | 后端授权快照 → `newEnforcer(model, policies)` | 侧边栏过滤（`filterNavigationByPerm`）、表格写操作裁剪（`SearchTable` 的 `perms`）、按钮显隐 | 判定恒 `false`，入口不显示 |
| 功能开关 | `POST /api/v1/features/list` | 侧边栏不可用态、路由守卫、顶栏助手入口 | 拉取失败按「全部关闭」处理 |

权限判定是同步的：

```ts
// userStore.can(obj, act) → enforcer.enforceSync(unionID, obj, act, tenant)
```

参数顺序与后端鉴权中间件一致，租户取自 `localManager.getTenant()`，与 `X-Tenant` 请求头同源。`perm` 支持数组，语义是「任一命中」。

功能开关的完整链路（数据流、不可用态、说明页、常见误用）见 `frontend-feature-flags.md`，本文不复述。

---

## 12. SSE 客户端

### 12.1 两套实现

| 实现 | 位置 | 解析粒度 | 事件形态 | 使用者 |
| --- | --- | --- | --- | --- |
| `streamSSE` | `apis/ai.ts` | 以空行（`\n\n`）分块 | `id:` / `event:` / `data:`，缺 `event` 或 `data` 丢弃 | 检索试运行 |
| `streamAssistantSSE` | `apis/ai.ts` | 逐行解析 | `id:` 作为续播游标，`data:` 即领域事件 | 对话 / 快照 / 审批 / 续播 / 压缩 |

共同点：都用原生 `fetch`（axios 不支持流式响应），`Accept: text/event-stream`，`credentials: "include"`，手工补齐语言与租户头，返回 `AbortController.abort` 作为中止函数。

`streamAssistantSSE` 的解析规则：

| 行 | 处理 |
| --- | --- |
| 空行 / `:` 开头 / `event:` / `retry:` | 忽略 |
| `id:` | 解析为数字，暂存为 `pendingSeq` |
| `data:` 为空或 `[DONE]` | 清空 `pendingSeq` |
| `data:` JSON 解析失败 | 丢弃该条，清空 `pendingSeq` |
| `data:` 有效 | 先回调 `onSeq(seq)`，再回调 `onEvent(event)` |
| HTTP 204 | 视为「无在途运行」，按正常 EOF 处理 |

### 12.2 生命周期

```mermaid
sequenceDiagram
  participant U as 用户
  participant C as 组件
  participant R as stores/agentRun
  participant API as apis/ai.ts
  participant S as 后端事件流
  U->>C: 提交提问
  C->>R: 开始运行并登记订阅
  R->>API: assistantChatStream(sessionID, ...)
  API->>S: POST /ai/agent/:id/chat
  S-->>API: id: 12 / data: {...}
  API-->>R: onSeq(12) + onEvent(...)
  R->>R: lastSeq = 12（单调不回退，写入 localManager）
  R-->>C: 反应式更新消息块
  C->>R: 关闭抽屉（仅退订，不取消运行）
  R->>S: abort()（客户端退订）
  C->>R: 重新打开抽屉
  R->>API: assistantEventsStream(sessionID, lastSeq)
  API->>S: GET /ai/agent/:id/events?after=12
```

三个关键设计：

1. **订阅所有权在 store，不在组件**：`agentRun` 持有 `unsubscribe` 句柄，组件卸载只退订，不影响服务端运行；服务端有退订宽限计时，宽限内重连即继续。
2. **游标持久化**：`lastSeq` 按会话写入 `localStorage`，刷新页面后 `emptyRun()` 以它为初值，续播参数天然正确。
3. **拒绝重放缺口**：续播走 `?after=`，服务端只补发之后的序号，避免重复渲染。

### 12.3 消费方

| 函数 | 方法与路径 |
| --- | --- |
| `assistantChatStream` | `POST /ai/agent/:sessionID/chat` |
| `assistantRenderStream` | `GET /ai/agent/:sessionID/render`（历史快照 + 在途事件） |
| `assistantActionStream` | `POST /ai/agent/:sessionID/action`（审批 / 问卷后续跑） |
| `assistantEventsStream` | `GET /ai/agent/:sessionID/events?after=<seq>` |
| `assistantCompactStream` | `POST /ai/session/:id/compact` |
| `knowledgeRetrievalDryRunStream` | `POST /ai/retrieval/dry-run` |

---

## 13. 组件分层

`web/src/components/` 的 10 个子目录表达「用途」而非「技术类型」：

| 目录 | 职责 | 代表组件 |
| --- | --- | --- |
| `base/` | 跨页骨架与原子控件 | `AppDialog`、`ExpansionPanelTitle`、`ResizeHandle`、`NavBadge`、`TabView`、`RefreshControl`、`PageFooter` |
| `table/` | 列表骨架与单元格 | `SearchTable`、`AdaptiveCell`、`InnerEditTable`、`ColumnVisibilityMenu`、`EnabledSwitchCell` |
| `forms/` | 表单字段与编辑器 | `MarkdownEditor`、`RegoEditor`、`JsonEditor`、`CodeMirrorField`、`AdaptiveField`、`DateRangeField` |
| `detail/` | 详情弹层 | `KnowledgeChunksDialog`、`NetworkStackDialog`、`PlaintextDialog`、`ModelDetailDialog` |
| `traffic/` | 流量域可视化 | `ApiTreePanel`、`ApiTreeNode`、`FingerprintSummaryCards` |
| `charts/` | ECharts 封装 | `LineChart`、`BarsChart`、`PieChart`、`HeatmapChart`、`WordCloudChart` |
| `ai/` | 助手交互 | `AssistantDrawer`、`AssistantMarkdown`、`AskUserQuestionnaire`、`AssistantApprovalSteps` |
| `admin/` | 管理域面板 | `LlmModelPanel`、`LlmBindingPanel`、`AgentParamPanel`、`RegoDryRunPanel` |
| `feedbackLoop/` | 识别闭环 | `DomainDashboard`、`IdentificationFeedbackDialog` |
| `@types/` | 组件契约类型 | `base` / `charts` / `detail` / `forms` / `meta` / `table` |

组件经 `unplugin-vue-components` 自动注册（`dirs: ["src/components/", "src/layouts/"]`），**禁止手动 import**；`layouts/` 也因此可以直接在页面模板里写 `<main-layout>`。

页面与组件的分工：页面负责「编排」（取数、组装 props、声明 `perms`、决定布局与槽位），组件负责「呈现与交互」。`SearchTable` 是唯一允许「自带取数」的组件——它的契约是 `listRequest` / `optionsRequest` 两个函数 prop，由页面注入 API 模块。

---

## 14. 样式加载顺序

| 顺序 | 来源 | 进入方式 | 内容 |
| --- | --- | --- | --- |
| 1 | `vuetify/styles` | `plugins/vuetify.ts` 顶部 import | Vuetify 组件样式（含 `@layer vuetify-components`） |
| 2 | `@mdi/font` | 同上 | 图标字体 |
| 3 | `styles/settings.scss` | `vite-plugin-vuetify` 注入每次 SCSS 编译 | 只含 `@use "vuetify/settings" with (...)` 变量覆盖 |
| 4 | `styles/main.scss` | `main.ts` import | 全局重置、滚动条、焦点、`.zk-*` 外壳类、Vuetify 内部类覆盖 |
| 5 | 组件 `<style scoped>` | SFC 编译 | 仅布局定位 |

顺序带来的两个硬性结论：

- **覆盖 Vuetify 组件类必须带 `.v-application` 前缀**：`vite-plugin-vuetify` 延迟注入组件样式，注入位置晚于 `main.scss`，同权重下会反压。
- **浮层内部禁止带该前缀**：`VDialog` / `VMenu` 经 overlay 容器挂到 `body` 下，不在 `.v-application` 祖先链内，带前缀会完全不匹配；这类规则改以更高选择器权重取胜。

`styles/settings.scss` 只能有 `@use` 与变量覆盖，不能出现普通 CSS 规则——它被注入到每一次 SCSS 编译中。设计体系细节见 `frontend-design-system.md`。

---

## 15. 构建、类型检查与门禁

| 脚本 | 命令 | 作用 |
| --- | --- | --- |
| `dev` | `vite` | 开发服务器（端口 8000，`/api` 代理到 `VITE_DEV_API_TARGET` 或 `127.0.0.1:8080`） |
| `build` | `run-p type-check "build-only"` | 类型检查与产物构建并行 |
| `build-only` | `vite build` | 只构建 |
| `type-check` | `vue-tsc --build --force` | 走 `tsconfig.json` 的 project references |
| `lint` | `eslint . --fix` | TypeScript / Vue 规则 |
| `lint:style` | `stylelint "src/**/*.{css,scss,vue}"` | 样式规则（含颜色字面量拦截） |
| `format` / `format:check` | `prettier` | 格式化 |

| Vite 插件 | 作用 |
| --- | --- |
| `canonicalDevHost` | 把 `127.0.0.1` 的文档导航 307 到 `localhost`，统一开发站点的 Cookie 归属 |
| `vueI18n` | 语言包编译 |
| `nodePolyfills({globals:{Buffer}})` | 提供 `casbin` 需要的 `Buffer` |
| `VueRouter` | 生成 `typed-router.d.ts` |
| `Layouts` | 生成布局虚拟模块 |
| `AutoImport` | Vue / vue-router 组合式 API 自动导入（生成 `auto-imports.d.ts`） |
| `Components` | 组件自动注册（生成 `components.d.ts`） |
| `Vue` | SFC 编译 |
| `Vuetify` | 组件按需导入 + `settings.scss` 注入 |
| `Fonts` | Roboto 字体 |

编译期常量：`__BUILD_INFO__`（tag / commit，来自 `VITE_BUILD_TAG` / `VITE_BUILD_COMMIT`，兜底 `dev` / `unknown`）、`process.env.ZHONGKUI_BASE_URL`、`import.meta.env.VITE_DOCS_URL`。

类型与代码风格约束：

- `tsconfig.app.json` 继承 `@vue/tsconfig/tsconfig.dom.json`（`strict: true`、`verbatimModuleSyntax: true`），并设 `composite: true` 供 `vue-tsc --build` 使用。
- ESLint 把 `@typescript-eslint/no-explicit-any` 设为 `error`，确有必要时写精确的 `eslint-disable` 注释；`vue/attribute-hyphenation` 对 `documentID`、`recordID` 豁免。
- Stylelint 用 `declaration-property-value-disallowed-list` 拦截 hex 与 `rgb(数字…)`，`src/styles/**/*.{css,scss}` 豁免。

---

## 16. 关键不变量

1. **入口不写业务**：`main.ts` 只做装配；任何初始化逻辑要么进 `plugins/`，要么进 store 的 `init()`。
2. **组件不直接调用 axios**：请求必须经 `apis/*` 导出的函数，且只返回 `AxiosPromise`。
3. **鉴权凭据不出现在脚本可读位置**：只依赖 HttpOnly Cookie，前端不注入 `Authorization`。
4. **401 只广播不复位**：`apis` 层不反向依赖 `router` / `stores/user`，复位与跳转全部在 `router/index.ts` 的订阅里完成。
5. **守卫的重定向必须原子**：一律 `next(location)`，功能门禁那条用 `push`（`replace` 会吞掉用户当前页的历史）。
6. **页面必须显式包裹布局**：没有自动套壳，新增页面忘记包裹就等于丢掉 AppBar 与侧边栏。
7. **SSE 订阅所有权在 store**：组件卸载只退订，不取消服务端运行；续播游标单调不回退。
8. **枚举与功能开关都按语言缓存**：语言切换后必须重新拉取，失败不写缓存以便重试。
9. **租户只来自本地偏好**：所有请求头 `X-Tenant` 与权限判定的租户取值必须同源（`localManager.getTenant()`）。
10. **样式只从上往下引用**：页面与组件只能引用令牌、主题、外壳类，不得反向在令牌层写组件外观。

---

## 17. 失败模式与降级

| 失败点 | 行为 | 用户可见结果 |
| --- | --- | --- |
| 会话失效（401） | 拦截器广播 → 订阅方 `signOut()` → `replace` 401 页（带 `redirect`） | 跳到 401，重新登录后回原路径 |
| 令牌过期但本地仍有会话 | 守卫 `ensureValid()` 先 `refresh(false)` 尝试恢复 | 无感续期；失败才跳 401 |
| 403 权限不足 | 不跳转，仅由调用点提示 | 页面可进，操作被拒 |
| 请求超时 / 无响应 | `noResponse` 回调（多数页面提示网络错误） | 列表空态 + 提示条 |
| 请求未发出（构建阶段异常） | `noRequest` 回调 | 提示条 |
| 功能开关拉取失败 | 视为「全部关闭」，不标记已加载 | 入口置灰；下次导航自动重试 |
| 枚举预取失败 | 不写缓存，`listLoaded` 保持 `false` | 下拉显示原始值；下次导航重试 |
| 前端配置同步冲突（code 1400 / 1401） | `reload()` 拉取服务端配置覆盖本地并提示 | 配置回到服务端版本 |
| 前端配置同步其它失败 | `rollback()` 回到最近快照并提示 | 本地改动被丢弃 |
| 动态 import 失败 | 写入 `vuetify:dynamic-reload` 后整页重载；二次失败只打日志 | 首次失败自愈 |
| SSE 开流失败（非 2xx） | `responseErrorText` 取 `summary` / `details` / 状态码 | 对话区提示错误文本 |
| SSE 中途断流 | 调用方决定是否用 `lastSeq` 续播 | 表现为「运行中」但内容停止增长 |
| 头像拉取失败 | 告警并清空 ObjectURL | 回退 Identicon |

---

## 18. 已知不足与改进建议

### 18.1 `getResponse` 会吞掉回调异常

`getResponse` 的 `success` / `failed` 回调没有被 `await`，且 `finally` 块内 `return status` 会覆盖 `try` 中抛出的异常。现象：`success` 里的数据解析失败不会进入任何错误分支，调用方拿到 `Status.Success` 但状态未更新。影响：错误被静默，排查只能看控制台。

建议：把 `return status` 移出 `finally`，并 `await success(...)` / `await failed(...)`，让回调异常能被 `catch` 归类。

### 18.2 `requiresPerm` 只声明不生效

44 个页面声明了 `meta.requiresPerm`，但没有代码读取它。现象：直接输入无权页面的 URL 会完整渲染，随后列表接口 403，界面表现为空表 + 提示。影响：用户无法区分「无数据」与「无权限」。

建议：沿用 `featureOfRoute` 的模式补一个 `permOfRoute(routeName)`，守卫命中无权限时跳 403 页（或复用说明页语义）。

### 18.3 布局靠页面自觉包裹

`setupLayouts(routes)` 没有 `default.vue` 可套，布局是页面模板的一部分。现象：新增页面若忘记写 `<main-layout>`，页面将失去 AppBar 与侧边栏，但仍能正常访问。影响：难以在构建期发现。

建议：引入 `layouts/default.vue` 作为兜底（例如仅渲染 `<main-layout>` 并给出开发期告警），把「忘记包裹」变成可见问题。

### 18.4 语言切换会重建整棵页面

`router-view` 以 `params.language` 为 key，语言切换等价于卸载重建页面。现象：填写一半的表单、滚动位置、已展开的分组全部丢失。影响：多语言用户的编辑体验受损。

建议：确需保留状态时，把语言改为响应式而非 key 重建；或在页面卸载前持久化草稿（当前 `agent-queue-*` 已是这种思路的单点先例）。

### 18.5 SSE 没有统一重连策略

`streamSSE` 与 `streamAssistantSSE` 只把错误交给 `onError`，是否重连由调用方自行决定；助手侧依赖 `lastSeq` 手工续播，检索试运行则直接结束。现象：弱网下不同流式功能的恢复行为不一致。影响：用户对「运行中但没输出」缺乏一致预期。

建议：在 `apis/ai.ts` 之上抽一层带指数退避 + `after` 游标的统一重连封装，各消费方只声明「是否可续播」。

### 18.6 首页开关判定缺少一致性测试

`pages/[language]/index.vue` 的报告看板已统一用 `featuresStore.isEnable(FEATURE_AI)`，与其余调用点一致。剩余问题：没有测试拦截回退到 `enabled[key]` 的写法，而两者在「未加载」语义上并不等价。

建议：补一条组件或静态检查，断言首页看板与快速开始只经 `isEnable` 判定。

### 18.7 前端没有测试门禁

`web/package.json` 没有 `test` 脚本，`check` 只有 `type-check` / `lint` / `lint:style`。现象：路由守卫分支、`getResponse` 分流、SSE 解析等纯逻辑只能靠人工回归。影响：这类高频改动缺少保护。

建议：先为 `apis/base.ts` 的 `getResponse`、`apis/ai.ts` 的 `parseEventBlock` / `consumeLine`、`navigation.ts` 的四个解析函数补单元测试（都是纯函数，改造成本低）。

---

## 19. 源码索引

| 主题 | 文件 |
| --- | --- |
| 应用入口 | `web/src/main.ts` |
| 根组件 | `web/src/App.vue` |
| 插件注册 | `web/src/plugins/index.ts` |
| Vuetify 主题与默认值 | `web/src/plugins/vuetify.ts` |
| 路由与守卫 | `web/src/router/index.ts` |
| 导航声明与解析 | `web/src/navigation.ts` |
| 权限点清单 | `web/src/perms.ts` |
| HTTP 客户端与封套 | `web/src/apis/base.ts`、`web/src/apis/@types/base.ts` |
| SSE 实现 | `web/src/apis/ai.ts` |
| 用户与会话 | `web/src/stores/user.ts` |
| 应用偏好 | `web/src/stores/app.ts` |
| 本地存储封装 | `web/src/stores/local.ts` |
| 枚举注册表缓存 | `web/src/stores/enums.ts`、`web/src/utils/enums.ts` |
| 功能开关 store | `web/src/stores/features.ts` |
| 配置同步 | `web/src/stores/configSync.ts` |
| 助手运行态 | `web/src/stores/agentRun.ts` |
| 快速开始清单 | `web/src/stores/quickStart.ts` |
| i18n 实例与格式化 | `web/src/utils/i18n.ts` |
| 语言包 | `web/src/locales/en.yaml`、`web/src/locales/zhHans.yaml` |
| 主布局 | `web/src/layouts/MainLayout.vue` |
| 居中布局 | `web/src/layouts/CentralLayout.vue` |
| 顶栏 | `web/src/components/base/AppHeader.vue` |
| 列表骨架 | `web/src/components/table/SearchTable.vue` |
| 请求按钮指令 | `web/src/directives/request.ts` |
| 对话渲染入口 | `web/src/components/ai/AssistantMarkdown.vue` |
| 构建配置 | `web/vite.config.mts`、`web/build.config.ts` |
| 依赖与脚本 | `web/package.json` |
| 类型检查配置 | `web/tsconfig.json`、`web/tsconfig.app.json` |
| 代码门禁配置 | `web/eslint.config.js`、`web/stylelint.config.js` |
