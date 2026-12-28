# 前端通用规范（结构 / API / store / i18n / 表单）

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- 技术栈：Vue 3.5 Composition API + Vuetify 3 + Pinia + vue-i18n + vue-router + Axios + ECharts + vee-validate(yup)。
- 命名：组件 PascalCase、页面 lowercase-hyphen、工具 / store / API camelCase、类型放 `@types/`。
- `<script setup lang="ts">` 必须带 `name`；Vue API 自动导入，禁止手动 import。
- import 分块（第三方 / 插件 / 组件 / 类型），类型一律 `import type`。
- API：全部 POST，`{resource}{Operation}` 命名，`getResponse` 统一处理；回调一律 `await`，仅 Axios 错误参与传输错误分类，回调内非 Axios 异常上抛；浏览器只依赖 HttpOnly Cookie。
- 401 全局广播 `AUTH_FAILED_EVENT`，仅「已登录且不在 401 / 登录页」时复位并跳转；403 不跳转。
- 流式接口二选一并登记：可续播流按 `after` 游标经 `GET .../events` 续播（禁止重发原 POST）、一次性流失败即回调。
- 页面权限由守卫经 `permOfRoute` 按导航声明判定 `meta.requiresPerm`，无权跳 403；未登记权限点由后端接口兜底。
- i18n：`src/locales/{en,zhHans}.yaml`；模板 `$t`、脚本 `i18n.global.t`；字面花括号必须用 `{'...'}` 包裹；禁止在 setup 顶层把 `t()` 结果存成普通常量（需响应式时用 `computed`）。
- `model.*` 结构固定为 `__base` + 每实体 `name/field/type`，禁止模型组层级与裸键。
- Store 用 Options 风格；表单 vee-validate + yup（`@/schemas`），对话框复位放在打开动作并用 `resetForm({values})`。
- 单行输入必须 trim（密码 / textarea / 校验型输入豁免），优先在 yup `.transform` 统一处理。
- SFC 顺序：template → route → script setup → style；style 只放布局（见设计分册）。
- 代码风格：2-space、UTF-8、EOF 换行；ESLint flat config；组件自动注册禁止手动 import；提交前门禁见根文件 Key Rules。
- 细则见下文各节。

## 细则

### Tech Stack

Vue 3.5 (Composition API) + Vuetify 3 (Material Design 3) + Pinia + vue-i18n + vue-router + Axios + ECharts + vee-validate (yup)

### File Naming

| Category              | Style            | Example                                   |
| --------------------- | ---------------- | ----------------------------------------- |
| Vue components        | PascalCase       | `AppHeader.vue`, `TempEditableDialog.vue` |
| Page components       | lowercase-hyphen | `user.vue`, `task.vue`                    |
| TypeScript utilities  | camelCase        | `base.ts`, `i18n.ts`                      |
| Stores                | camelCase        | `app.ts`, `user.ts`                       |
| API modules           | camelCase        | `admin.ts`, `base.ts`                     |
| Type definition files | `@types/` dir    | `@types/admin.ts`                         |

### Script Setup

`<script setup lang="ts">` 必须带 `name` attribute；Vue API（`ref`、`computed`、`watch`、`onMounted` 等）已自动导入，禁止手动 import。

```vue
<script setup lang="ts">
const searchTableRef = useTemplateRef("searchTableRef");
</script>
```

- **`ID` 后缀 prop 的模板绑定**：prop 声明为 `documentID` 时模板写 `:documentID=`，不得写成连字符化的 `:document-i-d=`——连续大写字母会被逐字母拆词，可读性极差。`eslint.config.js` 已为 `vue/attribute-hyphenation` 配置 `ignore: ["documentID", "recordID"]`，新增同类 prop 时同步追加忽略项。

### Imports（前端）

按带注释标签的块组织，类型导入一律用 `import type`：

```ts
// 第三方
import consola from "consola";

// 插件 / 工具
import { registerPlugins } from "@/plugins";

// 组件
import App from "./App.vue";

// 类型
import type { App } from "vue";
```

### API Layer

- 基础 HTTP 客户端：`axios.create()` 于 `apis/base.ts`
- 函数命名 `{resource}{Operation}`（`userListGet`）；类型命名 `{Entity}{Action}In|Out`（`SearchIn`）
- 全部使用 POST；URL 模式 `/{resource}/{identifier}/{action}`（`/admin/user/{unionID}/get`）
- 统一响应处理：`getResponse()` 回调，含 `success` / `failed` / `noResponse` / `noRequest`（+ `final`）
- `getResponse` 的错误语义（回调异常不得被吞、也不得被误分类）：
  - `success` / `failed` / `noResponse` / `noRequest` / `final` 全部 `await`，`return status` 放在 `finally` 之外——`finally` 内的 `return` 会覆盖 `try` 中抛出的异常，等于把回调异常静默掉
  - `catch` 先用 `axios.isAxiosError` 判定，**仅 Axios 错误**进入传输错误分类：响应体存在 → `failed`，请求已发出但无响应 → `noResponse`，请求未发出 → `noRequest`；`final` 只做收尾、不参与状态判定，且早于返回执行
  - 回调内部抛出的非 Axios 错误（如数据解析失败）经 `consola.error` 记录上下文后**向上抛出**，不得被归为 `NoRequest`：那通常是回调内的编程错误，混进传输分类等于静默丢失
  - 因此调用方若要接收回调异常，必须 `try/catch` 包裹 `getResponse` 调用；`failed` 回调只表达服务端返回失败码
- 认证凭据：浏览器端只依赖 HttpOnly Cookie（`jwtoken`），前端不注入任何鉴权请求头；服务端 `getPureToken` 先读 `api.auth.headerName`（默认 `X-Jwtoken`）再回退 Cookie，请求头通道仅供自动化客户端使用，因此 `api.secure.cors.allowHeaders` 保留该头
- 全局登录态捕获：后端仅在 JWT 无效 / 过期 / 用户不存在时返回 HTTP 401，而多数调用点省略 `failed` 回调（枚举预取、功能开关加载等），`getResponse` 会静默吞掉错误、用户只看到空数据。故 `apis/base.ts` 的响应拦截器在 401 时广播 `AUTH_FAILED_EVENT`，由 `router/index.ts` 订阅：**仅当已登录（`userStore.exists`）且不在 401 / 登录页时**复位会话（`signOut`）并跳转 401 页面（带 `redirect` 保留原路径）。拦截器只广播、不复位不跳转，避免 `apis` 层反向依赖 `router` / `stores/user`；订阅注册在 router 模块（先于应用挂载求值），以免漏掉首次导航阶段发起的请求。403（`CodeAuthorizeFailed`，权限不足）不参与跳转——权限不足不等同于会话失效

### 流式接口（SSE）契约

`apis/ai.ts` 把事件流传输收敛成一层（fetch、请求头、`AbortController`、非 2xx 文案提取、读流与断流重连），**消费方只声明「是否可续播」**（`EventStreamOptions.resumable`），不得各自实现重连或游标维护。新增流式接口必须在下面两类契约中二者择一并在传输层登记，禁止发明第三套事件约定。

- **可续播流**（助手对话 `chat`、审批 / 问卷动作 `action`、运行中重连 `events`）：仅「传输中断」（fetch 抛错 / 读流抛错）且声明了 `resumable` 才重连。重连按指数退避执行——初始 500ms、倍率 2、单次上限 8s、最多 5 次（累计约 15.5s）；重连请求固定为 `GET /ai/agent/<sessionID>/events?after=<已消费游标>`，**绝不重发原 POST**（生成类请求重放会重复触发模型生成、重复扣额）。只有重试耗尽才回调 `onError`；游标始终取「已交付事件的最大序号」，重连时按最新游标重拼 `after`，不得退回本次的初始游标。
- **一次性流**（检索试运行 `dry-run`、历史快照 `render`、上下文压缩 `compact`）：重放会重复消耗额度、或快照本就由组件重载兜底，故**失败立即回调**，不重试、不续播。

### 路由权限（meta.requiresPerm）

- 页面在 `<route>` 块声明 `meta.requiresPerm: true`；守卫经 `navigation.ts` 的 `permOfRoute(routeName)` 按导航声明解析该页所需权限点，并带上 `systemOnly` 的租户条件一起判定，无权时跳 403 页面。
- 权限点只维护一份声明：`navigation.ts` 是路由 → 权限 / 功能 / 租户的唯一映射处（与 `featureOfRoute`、`navChildAllowed` 同源），守卫不得自行比较租户名或硬写权限字面量。
- `requiresPerm: true` 但导航未登记权限点的页面：开发环境告警一次（模块级 `Set` 去重，避免每次导航刷屏），生产环境静默，**交由后端接口鉴权兜底**——前端判定只是体验层兜底（让用户看到 403 而不是空表），不是授权边界。

### i18n

- YAML 文件在 `src/locales/`：`en.yaml` / `zhHans.yaml`；点号层级 key（`model.user.field.username`）
- 模板：`{{ $t("key.path") }}`；脚本：`i18n.global.t("key.path")`
- 文案内嵌**字面花括号**（如 JSON 示例 `{"Authorization":"Bearer xxx"}`）必须用 vue-i18n 字面量语法包裹：写成 `{'{"Authorization":"Bearer xxx"}'}`。裸 `{` 会被消息编译器当作插值占位符，构建期报 `Invalid token in placeholder`（code 2）；双写 `{{...}}` 同样非法（code 9 `Not allowed nest placeholder`）。YAML 标量须加引号（单引号风格下把内层 `'` 双写为 `''`，以 prettier 输出为准）
- 语言切换通过 `[language]` 动态路由段
- 语言切换**不重建页面**：`App.vue` 的 `router-view` 不再以 `language` 为 key，语言是响应式状态而非组件身份，填写一半的表单、滚动位置与已展开分组在切换后保留
- **禁止在 setup 顶层把 `t()` 的结果存成普通常量**：`setup` 只执行一次，`const title = i18n.global.t("...")` 会在语言切换后永远停在旧文案。模板一律用 `$t`；脚本内需要响应式时用 `computed(() => i18n.global.t("..."))`，仅在「确实只需一次求值」的场景（如派发一次性事件、拼装非渲染用字符串）才允许直接取值并注明原因
- **服务端元信息派生的展示文案同样要放在 `computed` 内**：OPTIONS 自省（`SearchTable` 的表头与高级筛选字段）只在挂载时拉取一次，若在拉取回调里把 `t()` 翻译结果写死进 `ref`，语言切换后表头会停留在旧语言。正确做法是只保存原始元信息（`optionsOut`），由 `computed` 派生表头 / 筛选字段，使 `t()` 与枚举 store 成为响应式依赖

### i18n 模型翻译组织规范（model.*）

语言文件以 `model` 顶层键组织模型翻译，结构如下：

- `model.__base`：跨模型通用键，按用途分子结构：
  - `field`：通用字段（如 `date`、`action`、`field`、`startTime`、`value`、`encrypted`、`timestampRange`、`createdAtRange`）
  - `content`：通用文案（如 `condition`、`doubleCheck`）
  - `value`：通用值（如 `blank`、`null`、`undefined`）
- `model.<entity>`：每个模型实体一个块（`user`、`task`、`ipv4Tcp` 等），块内固定子结构：
  - `name`：模型名称（必填）
  - `field`：模型字段，键与 API JSON 字段一致（必填）
  - `type`：模型枚举/子类型，键为枚举值（仅当模型具有类型属性时）
- 不设模型组层级：同属一个业务域的数据类型（如流量审计的 ipv4-tcp / ipv6-tcp / http-transport）是三个独立模型实体 `model.ipv4Tcp` / `model.ipv6Tcp` / `model.httpTransport`，与 `user`、`tagEventCondition` 等同级，各自含完整 `name` + `field` 子结构；组名（如 `traffic`）不得作为 model 下的中间层，页面级通用标签（如时间范围筛选）归入 `model.__base.field`
- 字段键命名：一律与 API JSON 字段名对齐，采用开头小写驼峰命名法（`createdAt`、`sessionId`、`ipv4Src`、`reqHdrUserAgent`）；网络模型（`internal/models/network` 下 PacketIPv4TCP / PacketIPv6TCP / HttpTransport 等）的 Go json tag、前端语言包字段键、权限点模板（`plaintext:{crypto|s3}:{model}:{field}`）与明文查看接口的 field 参数必须使用同一套 camelCase 键，仅数据库列名（gorm `column` tag、ClickHouse SQL、`search.toml` 的 `column`）保留 snake_case
- 块内可用 `# 注释` 对字段分组（如 `# ---- 列设置全量字段（默认隐藏）----`）
- 禁止裸键：`model.<entity>` 下不得出现脱离 name/field/type 子结构的孤立键（如 `model.network.httpTransport` 应写作 `model.httpTransport`）
- 中英文语言文件结构必须一一对应，新增/删除/重命名键需同步维护

### Pinia Stores

Options Store 风格（`state` + `actions`）：

```ts
export const useAppStore = defineStore("app", {
  state: () => ({
    theme: localManager.getTheme(),
    language: localManager.getLanguage(),
  }),
  actions: {
    asLanguage(language?: SupportLanguage) { ... },
  },
});
```

### features store 的加载态（loadFailed）

`stores/features.ts` 除「某项功能是否开启」外，还必须能表达**「开关状态未知」**——两者语义不同，混为一谈会让服务抖动显示成「功能未开通」。

- `loadFailed`：`load()` 拉取失败时置位，表示「当前无可信状态」；「功能确实关闭」只能由成功拉取后的 `enabled` 表达。`isEnable` 仍按「未知即不可用」保守返回，调用方要区分差异必须读 `loadFailed`。
- 三处消费点（缺一即语义断裂）：
  - 路由守卫：`loadFailed` 时**放行**，不重定向到「功能不可用」说明页，把失败交给后端接口报错——状态未知时拦人等于把服务故障说成产品未开通。
  - 侧边栏（`MainLayout.vue`）：`loadFailed` 时既不置灰、也不挂锁定标识，保持常规外观。
  - 说明页（`pages/[language]/feature-unavailable.vue`）：展示「暂时无法获取功能状态」类失败文案与重试按钮，而不是通用开通引导。
- 恢复路径：`load()` 成功后必须清除 `loadFailed`；成功值按语言缓存，窗口重新可见（`visibilitychange`）且已登录时由 `App.vue` 重新 `load(true)`，避免长驻页面停在旧开关状态。

### Form Validation

- `vee-validate` + `yup`，校验 schema 放 `@/schemas/`
- `useForm` + `defineField` 模式，配 `vuetifyCfg` 适配器；提交逻辑用 `handleSubmit` 包裹
- 对话框表单的复位统一放在**打开动作**里（与填充默认值 / 回填详情同一处），不在关闭时复位：复位本就是「准备本次打开的数据」的一部分，挂在打开路径上就天然覆盖关闭按钮 / ESC / 点击遮罩 / 程序化关闭等所有关闭方式，且不会在关闭淡出动画中把表单清空。创建类表单更必须如此——首次打开之前不存在任何关闭事件，默认值只能由打开动作写入。
- 复位须用原子 API `resetForm({ values })`（或 `resetForm()`），一次性重置值 + `errors` / `touched` / `dirty` / `validated` / `submitCount`；不要逐字段 `resetField`，它不重置表单级校验状态，且要求枚举全部字段，容易漏项。
- 注意字段状态归**调用方组件**所有：`defineField` 在页面/面板的 setup 中调用，故对话框关闭不会卸载字段，残留的值与校验状态必须由调用方显式复位。
- 对话框组件（`TempEditableDialog`）只负责开关与自身可编辑态（任何关闭途径都要退出可编辑态），不承担表单复位职责。

### String Input Trimming 字符串输入去空白

- 所有单行文本输入框（用户名、邮箱、昵称、名称、标题、Cron 表达式、搜索关键字等）在提交或作为查询条件前**必须去除首尾空白字符**（trim），避免用户误输入不可见的空白字符导致登录失败、查询无结果或创建出看似相同实则不同的记录。
- 强制豁免（禁止 trim）：
  - **密码字段**：密码可合法包含首尾空格，trim 会改变凭据本身
  - **多行文本域（`v-textarea`）**：内容中的空白具有语义（模板正文、表达式/代码、长描述）
  - **校验性输入**（如 `ConfirmDialog` 的双重确认随机串）：仅用于精确比对，不属于数据输入
- 推荐实现方式：优先在 `@/schemas/` 的 yup schema 上对单行字符串字段统一使用 `.transform((v) => v?.trim())` 做规范化，避免散落在各页面提交逻辑中；未走 schema 的搜索/筛选字符串输入（`AdaptiveField`、`ScrollSearchField` 等）同样应在使用前 trim。

### Code Style

- 2-space 缩进（`.editorconfig` 强制）；UTF-8；EOF 须有换行；去除行尾空白
- ESLint v9 flat config；允许 `&&` 短路与三元表达式
- 组件经 `unplugin-vue-components` 自动注册，禁止手动 import `src/components/` 下的组件
- 提交前门禁（ESLint / Stylelint / vue-tsc / Vitest / `pnpm conventions`）统一见「Key Rules」第 13 条

### SFC Structure

```vue
<template>
  <!-- HTML 结构 -->
</template>

<route lang="yaml">
name: Page Name
meta:
  title: i18n.key
  requiresAuth: true
</route>

<script setup lang="ts">
// 逻辑
</script>

<style scoped>
/* 仅布局定位 */
</style>
```

样式块：`<style scoped>` 位于 `<script setup>` 之后，只含布局定位声明（flex / grid / 尺寸约束 / 溢出 / 定位），视觉样式一律走 `.zk-*` 或主题类（见「就地样式禁令」）；无布局需求时不写该块。

### Event Communication

跨组件通信用 `mitt` 事件总线（如用户状态刷新事件）。

---
