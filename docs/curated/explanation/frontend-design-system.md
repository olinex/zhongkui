# 前端设计体系分层

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`web/src/styles/tokens.scss`、`web/src/styles/main.scss`、`web/src/plugins/vuetify.ts`、`web/src/styles/settings.scss`、`agent-docs/frontend-design.md`、`agent-docs/frontend-components.md`

面向：需要改动 zhongkui 管理端视觉、新增组件变体或评审前端样式改动的研发。
> 目标：读完之后能回答——一个视觉取值该写在哪一层、颜色与数值的唯一来源是什么、对话框与展开面板必须遵守哪些骨架约束、图表为什么不能硬编码色值、什么算「就地样式」以及评审按什么清单检查。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；页面结构与路由见 `frontend-architecture.md`，功能开关与不可用态见 `frontend-feature-flags.md`。

---

## 1. 结论摘要

`web/` 是 Vue 3 + Vuetify 4 管理端。它的视觉不是各页面各写一套样式堆出来的，而是自上而下四层、**只能单向依赖**的结构：

1. **令牌层是唯一数值来源**。`web/src/styles/tokens.scss`（344 行）定义 69 个 SASS 变量 `$zk-*`，并在 `:root` 上原样导出为 69 个 CSS 自定义属性 `--zk-*`；字号、字重、控件高度、4px 间距栅格、圆角四档、hairline、对话框宽度四档、容器宽度、内容约束、z-index、动效时长、阴影只在这里声明一次。
2. **令牌层刻意不定义任何颜色**。颜色唯一来源是 `web/src/plugins/vuetify.ts` 的两套主题（`light` / `dark`，各 20 个色键），运行时发布为 `--v-theme-*`，消费端一律写 `rgb(var(--v-theme-xxx), α)`；亮暗双主题因此不可能不同步。
3. **主题层同时是组件默认值唯一声明处**。`defaults` 登记 24 个组件的 `variant` / `density` / `rounded` / `elevation` / `maxWidth` / `size` / `inset`，用法处禁止重复声明——重复声明不是风格问题，而是直接破坏「同族组件同一基线」。
4. **外壳层承载跨组件复用外观**。`web/src/styles/main.scss`（1681 行）注册 92 个不同 `.zk-*` 类名，覆盖面板、排版、编辑器外壳、请求态、行交互态、AI 对话区、网络堆栈对比等族，另含 Vuetify / CodeMirror 内部类覆盖与全局重置。
5. **组件层只剩布局**。`.vue` 的 `<style scoped>` 只允许 flex / grid / 尺寸约束 / 溢出 / 定位；`border` / `background-color` / `color` / `font-size` / `border-radius` / `box-shadow` 一律不许出现，`web/stylelint.config.js` 以拦截 hex 与 `rgb(数字…)` 字面量兜底。
6. **扁平是默认视觉语言**。卡片、AppBar、工具栏全部 `elevation=0` + 1px hairline；阴影只有两个令牌，仅菜单、气泡、拖拽浮层使用，且禁止叠加多层。
7. **层级只由 Vuetify overlay 栈按打开顺序分配**。`tokens.scss` 只保留 `--zk-z-tooltip`（5000）一档；组件里写死 `z-index` 会重新引入「子弹窗被父弹窗遮挡」的缺陷。
8. **覆盖 Vuetify 组件类的选择器有方向性**：应用内必须带 `.v-application` 前缀；对话框 / 菜单 / 下拉挂在 `body` 下的 overlay 容器里、不在该祖先链内，禁止带前缀，改用更高选择器权重取胜。
9. **SASS 变量与断点在 `settings.scss` 覆写**：根圆角 6px、两条字体栈、断点恢复 Vuetify 3 取值（md 960 / lg 1280 / xl 1920 / xxl 2560）；该文件由 `vite-plugin-vuetify` 注入每次 SCSS 编译，只能含 `@use` 与变量覆盖。
10. **图表与 mermaid 各有唯一主题入口**：ECharts 走 `utils/chartTheme.ts` 的 `useChartTheme` / `withChartTheme`，mermaid 走 `utils/mermaidTheme.ts`，都不允许在组件里自写图表色值。

一句话概括：**数值下沉到令牌、颜色收敛到主题、复用外观收敛到 `.zk-*`、组件只留布局，越靠下的层影响半径越大。**

---

## 2. 范围与边界

| 负责 | 不负责（见对应文档） |
| --- | --- |
| 令牌 / 色板 / 排版 / 间距 / 圆角 / 阴影 / 动效的取值与层级 | 页面组织、路由、API 层（`frontend-architecture.md`） |
| 组件视觉基线、变体、默认值与骨架约束 | 功能开关与不可用态（`frontend-feature-flags.md`） |
| 就地样式禁令与 Stylelint 兜底 | i18n 文案组织（`frontend-architecture.md`） |
| 布局骨架、响应式断点、可访问性最低要求 | 后端接口契约（`request-access-control.md`） |
| 图表 / mermaid / 编辑器语法配色的唯一入口 | 性能与打包（`build-release-and-quality.md`） |

不覆盖：品牌物料与营销页；样式加载顺序的细节已在 `frontend-architecture.md` 说明，本文只引用其结论。

---

## 3. 分层架构

```mermaid
flowchart TD
  C4["4 组件层<br/>*.vue 的 style scoped<br/>只做布局定位"]
  C3["3 外壳层<br/>styles/main.scss<br/>92 个 zk 复用类 + 内部类覆盖"]
  C2["2 主题层<br/>plugins/vuetify.ts<br/>theme.colors + 24 条组件 defaults"]
  C1["1 令牌层<br/>styles/tokens.scss<br/>69 个 zk 令牌"]
  S["桥梁 settings.scss<br/>只含 use 与 SASS 变量覆盖"]
  T["运行时 :root<br/>发布 --zk-* 与 --v-theme-*"]
  C4 --> C3
  C3 --> C2
  C2 --> C1
  S --> C1
  S --> C2
  C1 --> T
  C2 --> T
```

图的上半部分是**依赖方向**：上层只能引用下层——组件层可引用 `.zk-*`、主题工具类（`text-on-surface-variant` 等）与令牌；外壳层引用令牌与主题变量；主题层的默认值也直接引用令牌（如 `VDialog` 的 `maxWidth: "var(--zk-dialog-width-md)"`）。反向依赖（在令牌层写组件外观、在组件里重写颜色）都是越层。

`settings.scss` 是**跨层桥梁**而非第四种层：它把令牌值接到 Vuetify 的 SASS 变量（`$border-radius-root: 6px`、`$body-font-family`、`$heading-font-family`）与 `$grid-breakpoints` 上，因此只能含 `@use` 与变量覆盖，出现普通 CSS 规则就会污染每一次 SCSS 编译。

### 3.1 载体清单

| 载体 | 职责 |
| --- | --- |
| `web/src/plugins/vuetify.ts` | 主题色（`theme.colors`）、组件默认值（`defaults`）、JS 侧断点阈值 |
| `web/src/styles/tokens.scss` | 全部数值令牌（SASS + CSS 双导出） |
| `web/src/styles/settings.scss` | Vuetify SASS 变量覆盖（圆角根、字体栈、断点） |
| `web/src/styles/main.scss` | 全局重置、滚动条、焦点、`.zk-*` 外壳类、Vuetify / CodeMirror 覆盖 |
| `web/src/components/base/AppDialog.vue` | 对话框骨架 |
| `web/src/components/base/ExpansionPanelTitle.vue` | 展开面板标题区骨架 |
| `web/src/components/base/ResizeHandle.vue` | 可拖拽边框手柄 |
| `web/src/utils/editorHighlight.ts` | 编辑器语法高亮配色唯一来源 |
| `web/src/utils/chartTheme.ts` / `mermaidTheme.ts` | 图表主题合成 / mermaid 主题与强调节点配色 |
| `web/src/layouts/{MainLayout,CentralLayout}.vue`、`web/src/components/base/AppHeader.vue` | 布局骨架 |

### 3.2 决定该动哪一层

| 想改的东西 | 落点 |
| --- | --- |
| 数值（字号 / 间距 / 圆角 / 边框 / 阴影 / 高度 / 宽度档） | 令牌层，先登记令牌再消费 |
| 颜色（含语义色与文字色） | 主题层 `theme.colors`，消费写 `rgb(var(--v-theme-*))` |
| 组件默认 `variant` / `density` / `rounded` / `elevation` / `size` / `inset` | 主题层 `defaults` |
| 多组件复用的外观块（面板 / 区块标题 / 编辑器外壳 / 提示文本） | 外壳层 `.zk-*` |
| 单个组件内部排布（flex / grid / 溢出 / 定位） | 组件层 `<style scoped>` |
| 语法高亮 / 图表 / mermaid 配色 | `utils/editorHighlight.ts` / `chartTheme.ts` / `mermaidTheme.ts` |
| 布局骨架 | `MainLayout.vue`、`CentralLayout.vue`、`AppHeader.vue` |

判断方法：**先问「这是一个可在别处复用的取值或外观，还是只属于这个组件的位置关系」**——前者下沉，后者留在组件层。

---

## 4. 令牌层：数值的唯一来源

### 4.1 令牌分组

| 分组 | 代表令牌 | 值 |
| --- | --- | --- |
| 字体族 | `--zk-font-family` / `--zk-font-mono` | 拉丁 + 中文回退栈 / 系统等宽栈 |
| 字号 | `--zk-font-size-micro` → `--zk-font-size-heading` | 11 / 12 / 14 / 16 / 20 / 24px；编辑器另设 13px |
| 字重 | `--zk-font-weight-regular` / `-medium` / `-semibold` | 400 / 500 / 600 |
| 控件高度 | `--zk-control-height-compact` / `-dense` / `-default` | 40 / 32 / 48px |
| chrome 高度 | `--zk-toolbar-height-compact` / `--zk-table-row-height-compact` / `--zk-table-header-height-compact` / `--zk-panel-title-height-compact` | 48 / 36 / 40 / 32px |
| 间距 | `--zk-space-1` → `--zk-space-6` | 4 / 8 / 12 / 16 / 24 / 32px |
| 圆角 | `--zk-radius-sm` / `-md` / `-lg` / `-pill` | 4 / 6 / 12 / 999px |
| hairline | `--zk-hairline-width` / `-opacity` / `-opacity-strong` | 1px / 0.12 / 0.16 |
| 宽度档 | `--zk-dialog-width-sm` → `-xl` | 560 / 760 / 900 / 1100px |
| 容器与表面 | `--zk-container-max-width` / `-narrow` / `--zk-quick-link-min-width` / `--zk-centered-surface-width` | 1440 / 480 / 200 / 420px |
| 内容约束 | `--zk-dropdown-max-height` / `--zk-select-min-width` / `-max-width` / `--zk-popover-max-width` / `-max-height` / `--zk-preview-max-height` / `--zk-reasoning-max-height` / `--zk-inline-preview-max-height` / `--zk-placeholder-min-height` / `--zk-token-unit-trigger-min-width` | 300 / 240 / 360 / 420 / 320 / 480 / 160 / 240 / 48 / 44px |
| 可拖拽握把 | `--zk-resize-grip-length` / `-thickness` / `-opacity` | 24 / 4px / 0.24 |
| 编辑器外壳 | `--zk-editor-font-size` / `-min-height` / `-body-height` / `-padding` / `-header-min-height` | 13 / 160 / 240 / 8 / 24px |
| 透明度 | `--zk-surface-subtle-opacity` / `-raised-opacity` / `--zk-opacity-disabled` / `--zk-opacity-build-stamp` / `-hover` | 0.06 / 0.1 / 0.6 / 0.28 / 0.95 |
| 开关轨道 | `--zk-switch-track-opacity` / `--zk-switch-disabled-opacity` | 0.38 / 0.45 |
| z-index | `--zk-z-tooltip` | 5000（仅此一档） |
| 动效 | `--zk-transition-fast` / `--zk-transition-base` | 0.15s / 0.2s |
| 阴影 | `--zk-shadow-sm` / `--zk-shadow-md` | 两层低透明度黑 |

### 4.2 双导出与纳入门槛

SASS 变量负责编译期计算（`@use "./tokens" as *` 后可在 `main.scss` 内做 `calc()`），CSS 变量负责运行期消费（组件 `<style scoped>`、`maxWidth: "var(--zk-dialog-width-md)"` 这类字符串）。两者是同一份值的两种导出，**不维护第二份**：新增令牌必须同时写 `$zk-x` 与 `--zk-x: #{$zk-x}`。

纳入门槛：一个数值若被两个以上组件用到，或出现在任何规范表格里，就必须成为令牌；只有一次性的渐变 / 发光允许局部字面量。令牌只描述取值、不描述用途（`--zk-radius-md` 而非 `--zk-radius-input`），用途对应关系写在外壳类与规范表里。

---

## 5. 主题层：色板与语义色

### 5.1 色板

| Token | Light | Dark | 用途 |
| --- | --- | --- | --- |
| `background` | `#E6EAF0` | `#0E1116` | 页面底色 |
| `surface` | `#FFFFFF` | `#151A21` | 卡片 / sheet / AppBar / tooltip 背景 |
| `surface-variant` | `#E2E7EF` | `#1D242E` | tooltip 描边、次级表面 |
| `primary` | `#2563EB` | `#3B82F6` | 主操作、选中、导航激活态 |
| `secondary` | `#64748B` | `#94A3B8` | 次操作、中性强调 |
| `success` | `#16A34A` | `#22C55E` | 成功状态 |
| `warning` | `#D97706` | `#FBBF24` | 警告状态 |
| `error` | `#DC2626` | `#EF4444` | 错误 / 破坏性状态 |
| `info` | `#0891B2` | `#22D3EE` | 信息状态 |
| `border` | `#D5DCE7` | `#262E3A` | 供 `color="border"` 填充 |
| `outline` | `#B4C0D2` | `#37404F` | 供 `color="outline"` |
| `on-background` | `#1F2937` | `#E5E7EB` | 页面底色上的主文本 |
| `on-surface` | `#1F2937` | `#E6E8EC` | 表面主文本 |
| `on-surface-variant` | `#4B5563` | `#9CA3AF` | 次级文本（说明、表头） |

另有 6 组 `on-*` 成对色（primary / secondary / success / warning / error / info）供 Vuetify 组件自动取用，两套主题各 20 个色键。

### 5.2 语义色使用规则

| 色 | 只表达 | 允许场景 | 禁止场景 |
| --- | --- | --- | --- |
| `primary` | 动作与选中 | 主按钮、导航激活项、链接、focus、行 hover | 装饰性强调、表达状态 |
| `success` / `warning` / `error` / `info` | 状态 | 通知、状态标记、校验、健康度、锁定标识 | 主操作按钮、非状态的视觉点缀 |
| `on-surface-variant` | 次级文本 | 说明、表头、时间戳、置灰的不可用入口 | 与字段名混用同字号（必须同时降到 caption） |

`text-medium-emphasis` / `text-low-emphasis` **禁止**表达「次要」：固定透明度弱化会与背景叠算，对比度不可控。

### 5.3 描边与对比度

分隔线与容器描边统一用 `on-surface` 半透明 tint 而非主题的 `border` 色——描边强度随文字色自动适配，无需为每个主题维护一组边框色：

```scss
border: var(--zk-hairline-width) solid
  rgb(var(--v-theme-on-surface), var(--zk-hairline-opacity));
```

亮色主题在 `.v-application.v-theme--light .v-card` 上改用 `--zk-hairline-opacity-strong`（0.16），让白卡片与浅灰页底分离。外壳层已注册 `.zk-hairline` / `-top` / `-right` / `-bottom` 与全局 `.v-card` 规则，可复用场景不必重述边框。

对比度按 WCAG 相对亮度换算（`on-surface` / `on-surface-variant` 对各自 `surface`）：亮色约 14.7:1 / 7.0:1，暗色约 14.2:1 / 6.9:1，正文与次级文本均超过 4.5:1。

---

## 6. 排版层级

| 令牌 | 值 | 承载类 / 位置 | 典型场景 |
| --- | --- | --- | --- |
| `--zk-font-size-micro` | 11px | `.zk-text-micro` | 树行右侧 API 路径等非交互技术标识 |
| `--zk-font-size-caption` | 12px | `.zk-hint` / `.zk-label-caps` / `.zk-error-text` / `.v-data-table th` | 提示、表头、时间戳、字段错误 |
| `--zk-font-size-body` | 14px | `body` 基线 / `.zk-editor-title` | 正文、单元格、字段标签 |
| `--zk-font-size-subtitle` | 16px | `.zk-section-title` / `.zk-section-subtitle` | 区块标题、对话框标题 |
| `--zk-font-size-title` | 20px | 当前无消费点 | 块标题 |
| `--zk-font-size-heading` | 24px | 当前无消费点 | 页面标题 |
| `--zk-editor-font-size` | 13px | `.zk-editor` | CodeMirror 正文 |

`title` / `heading` 两档已登记并导出但没有引用点：页面与块标题目前由 Vuetify 标题排版类承担（字体栈经 `$heading-font-family` 继承），详见「已知不足」。

已由 `main.scss` 集中承载、页面不得重复声明的规则：正文基线（body 字号 + `tabular-nums`）、数据表表头（caption + 600 + uppercase + `letter-spacing: 0.05em` + `on-surface-variant`）、`.zk-section-title`、`.zk-section-subtitle`、`.zk-hint`、`.zk-label-caps`（`letter-spacing: 0.03em`）、`.font-mono`（等宽 + tabular numerals）。

约定：技术性取值（ID、哈希、hex、字节数、包计数）一律 `.font-mono` 或 `.zk-mono-emphasis`（等宽 + 600 + primary）；无效值统一用 `INVALID_PLACEHOLDER`（`utils/base.ts`）的 em dash 配 `.zk-hint`，禁止就地写 `0` / 空串；行高沿用 Vuetify 默认值，令牌层没有 `line-height` 组。

---

## 7. 间距、圆角、阴影

### 7.1 间距（4px 栅格）

| 令牌 | 值 | 用途 |
| --- | --- | --- |
| `--zk-space-1` | 4px | 图标与文字最小间隙、握把厚度 |
| `--zk-space-2` | 8px | 组内间距上限、列表图标间隔 |
| `--zk-space-3` | 12px | 顶栏按钮簇 gap、面包屑上下内边距 |
| `--zk-space-4` | 16px | 组间间距下限、单元格横向内边距 |
| `--zk-space-5` | 24px | 对话框工具栏横向内边距、面板内容内边距 |
| `--zk-space-6` | 32px | 页面级留白 |

**分组节奏**：组间 ≥ `--zk-space-4`，组内 ≤ `--zk-space-2`；不用空行或说明文字解释分组。Vuetify 密度工具类映射同一节奏（`pa-4` = 16px、`pa-md-6` = 24px），自定义 margin / padding 一律取令牌。

### 7.2 圆角（仅四档）

| 令牌 | 值 | 用途 |
| --- | --- | --- |
| `--zk-radius-sm` | 4px | 小元素、代码块、编辑器外壳、滚动条滑块 |
| `--zk-radius-md` | 6px | 输入控件、按钮、`.zk-panel`（同时是 `$border-radius-root`） |
| `--zk-radius-lg` | 12px | 卡片、对话框、聊天气泡 |
| `--zk-radius-pill` | 999px | badge、计数标记、步骤徽标、提问圆点 |

`8px` 之类令牌外圆角一律违规。`v-sheet` 用 `rounded="lg"` 与全局 `.v-card` 对齐，避免圆角卡片嵌在直角容器里留下月牙形空底。

### 7.3 阴影与扁平化

| 令牌 | 值 | 允许场景 |
| --- | --- | --- |
| `$zk-shadow-sm` | `0 1px 2px rgb(0 0 0 / 20%), 0 1px 3px rgb(0 0 0 / 30%)` | 菜单、气泡、拖拽浮层（优先） |
| `$zk-shadow-md` | `0 2px 4px rgb(0 0 0 / 24%), 0 4px 12px rgb(0 0 0 / 32%)` | 同上，需要更强抬升时 |

`VCard` / `VToolbar` / `VAppBar` 的 `elevation: 0` 由 `defaults` 统一下发，卡片外观由全局 `.v-card` 规则提供 1px hairline + 12px 圆角；禁止叠加多层阴影，也禁止再给卡片加第二条边框。

---

## 8. 动效

| 令牌 | 值 | 用途 |
| --- | --- | --- |
| `--zk-transition-fast` | 0.15s | 悬停变色的默认档（行 hover、控件 hover、构建标识） |
| `--zk-transition-base` | 0.2s | 需要更缓的状态迁移（如输入区聚焦描边） |

1. **明确列出过渡属性，禁止 `transition: all`**——它会连布局属性一起过渡，造成重排与抖动，也掩盖「到底想动什么」的设计意图。当前 `web/src` 全量检索无 `transition: all`，属于必须保持的既有状态。
2. 只使用两个时长令牌，不写裸 `0.3s`；需要加速 Vuetify 自身过渡时在外壳层覆写为 `--zk-transition-fast`（`MainLayout.vue` 的 `:deep(.v-list-group__items)` 是唯一先例，带 `!important` 与理由注释）。
3. 运行中 / 加载态的旋转复用 `@mdi/font` 的 `.mdi-spin`，不自建 keyframes（`.zk-request-spinner`、`ActionButton.spin`、`ExpansionPanelTitle.spin` 三处同源）。

---

## 9. 布局与栅格

### 9.1 骨架

| 骨架 | 关键取值 | 来源 |
| --- | --- | --- |
| 常驻抽屉 | `width="220"`，收起为 56px rail，`expand-on-hover`，pin 持久化到 localStorage | `MainLayout.vue` |
| 内容区 | `v-main` → `v-container.px-4.px-md-6.pt-0.pb-4.pb-md-6.zk-page-container` | `MainLayout.vue` |
| 页面宽度上限 | `--zk-container-max-width`（1440px），由 `.v-application .zk-page-container` 承担 | `main.scss` |
| 内容表面 | `v-sheet rounded="lg"`（12px，与 `.v-card` 对齐） | `MainLayout.vue` |
| 全屏居中页 | `.zk-centered-layout` / `-body` / `-surface`（宽 420px，高 `calc(100dvh - var(--v-layout-top) - var(--v-layout-bottom))`） | `CentralLayout.vue` |
| 顶栏 | `elevation="0"` + `.zk-hairline-bottom`；两侧按钮簇由容器统一 `gap: 12px` | `AppHeader.vue` |

容器显式 `pt-0` 是刻意的：Vuetify `.v-container` 默认 16px 全向内边距，清零后顶隙完全由面包屑 `.zk-breadcrumbs` 的对称 `padding-block: 12px` 承担，使其垂直居中于 AppBar 与内容表面之间；页面不得再给面包屑追加 `mb-*`。居中骨架的高度必须从视口推导——`height: 100%` 会与 `v-main` 的 `flex: 1 0 auto` 形成循环，永不收缩，导致整页滚动。

### 9.2 响应式断点

| 断点 | 值 | 同步处 |
| --- | --- | --- |
| `md` | 960px | `styles/settings.scss` 的 `$grid-breakpoints` + `plugins/vuetify.ts` 的 `display.thresholds` |
| `lg` | 1280px | 同上 |
| `xl` | 1920px | 同上 |
| `xxl` | 2560px | 同上 |

两处必须同频，否则 `useDisplay()` 的 JS 判定与样式侧媒体查询会分叉。值刻意「恢复 Vuetify 3 取值」：Vuetify 4 下调了默认断点与容器宽度，沿用会让既有响应式布局跳变。

### 9.3 列表页骨架顺序

搜索驱动列表页必须用 `web/src/components/table/SearchTable.vue`：`v-card flat` 内「筛选行（`.zk-filter-form`）→ 操作按钮行（`ActionButtonGroup` + 列设置）→ `v-container fluid` 包裹的表格」。非搜索驱动列表页不得硬套 `SearchTable`，但必须逐项复用同一骨架类与间距；页首标签栏用 `TabView`，外层 `.zk-tabs-embedded` 让内层卡片去框平铺。

---

## 10. 组件变体

### 10.1 变体总表

| 组件 | 变体维度 | 取值 | 约束 |
| --- | --- | --- | --- |
| `AppDialog` | `size` | `sm` / `md` / `lg` / `xl` → 560 / 760 / 900 / 1100px | 页面永不写 `max-width` |
| `AppDialog` | `persistent` / `scrollable` | bool；`scrollable` 默认 true | 长耗时任务运行中必须 `persistent` |
| `ExpansionPanelTitle` | `size` / `color` | `md`（默认）/ `sm`；`primary`（默认）/ 语义色 | `sm` 只用于「默认收起、仅作收纳」的折叠块 |
| `NavBadge` | `kind` | `lock` / `tenant` | 两者同命中时 `lock` 优先（`navBadgeOf`） |
| `ResizeHandle` | `side` / `placement` | `left` / `right`（调宽）、`top` / `bottom`（调高）；`inside`（默认）/ `outside` | `outside` 要求祖先不裁剪溢出 |
| `TabView` | 插槽 | `header` / `actions` / 同名 tab 槽 | 内层卡片去框由 `.zk-tabs-embedded` 承担 |
| `ActionButtonGroup` | `collapsible` | bool | 收起时查询 / 刷新 / 创建仍常驻 |
| `MarkdownEditor` | 视图 | 明文 / 预览 / 分屏（两个开关，非三选一） | 预览复用 `AssistantMarkdown` |
| 状态类 chip 族 | 语义 | 语义色 + 图标配对 | 禁止只靠颜色表达状态 |

### 10.2 组件默认值清单

`plugins/vuetify.ts` 的 `defaults` 共 24 条，用法处禁止重复声明：

| 组件 | 默认值 | 约定 |
| --- | --- | --- |
| `VField` 与 7 个输入族（`VTextField` / `VSelect` / `VAutocomplete` / `VCombobox` / `VTextarea` / `VNumberInput` / `VFileInput`） | `variant: "outlined"` + `density: "compact"` | Vuetify 原生默认是 filled，漏登记会静默退化 |
| `VSwitch` | `size: "small"` + `inset: true` | 开关统一内嵌轨道形态 |
| `VDataTable` / `VDataTableServer` | `density: "compact"` | 表格恒为紧凑 |
| `VDialog` | `rounded: "lg"` + `maxWidth: var(--zk-dialog-width-md)` | 12px 圆角，默认 `md` 宽 |
| `VCard` / `VToolbar` / `VAppBar` | `elevation: 0`；`VToolbar` 另加 `density: "compact"` | 扁平，分隔线来自 `.zk-hairline-bottom` |
| `VBtn` | `density: "compact"` | 图标按钮在用法处声明 `variant="text"` |
| `VChip` | `size: "small"` + `variant: "tonal"` | chip 共享 small tonal 基线 |
| `VList` / `VListItem` | `density: "compact"` | 导航列表紧凑 |
| `VExpansionPanels` | `variant: "accordion"` + `density: "compact"` | 恒为手风琴且紧凑 |
| `VTabs` / `VAlert` | `density: "compact"`；`VAlert` 另加 `variant: "tonal"` | 标签栏紧凑、提示为紧凑 tonal |
| `VSnackbar` / `VMenu` | `location: "top"` / `rounded: "md"` | 提示条置顶、菜单 6px 圆角 |

### 10.3 对话框规范

`AppDialog` = `VDialog` + `VCard` + 紧凑工具栏（图标 + 标题 + 关闭图标按钮）+ `VDivider` + 可滚动 `VCardText` + 可选右对齐页脚；组件本身无 `<style>` 块，除标题外的视觉全部来自 `.zk-dialog-toolbar`。

- **宽度只取 `size` 四档**，映射到 `--zk-dialog-width-*`；自建骨架或用自由 `max-width` 会让标题栏、圆角、宽度三处同时分裂。
- **标题行**：前置图标 `color="primary"`；主标题 `.zk-section-title`；可选 `subtitle` 用 `.zk-section-subtitle`（同字号、降字重、次级色）；关闭按钮固定最右，`icon="mdi-close"` + `:title` + `:aria-label`。
- **工具栏内边距**由 `.zk-dialog-toolbar .v-toolbar__content` 给到 `--zk-space-5`，与 Vuetify 主体文本的 24px 左内边距对齐；该组规则**不带** `.v-application` 前缀（浮层不在应用祖先链内），改用 0-2-0 / 0-3-0 权重取胜。
- **长耗时任务**：运行中 `:persistent="running"`，任务状态挂页面级，关闭对话框不中止流、不清空状态；入口用 `ActionButton.spin` 表示运行中，**禁止**用 `VBtn` 的 `loading`（`.v-btn--loading{pointer-events:none}` 会吞掉点击，导致后台运行期间无法重开）。
- **层级**：不写任何 `z-index`，`AppDialog` 与 `utils/fullscreenLayer.ts` 都接入 Vuetify overlay 栈，打开更晚的更高。

### 10.4 展开面板规范

```mermaid
flowchart LR
  H["外层容器提供唯一描边盒<br/>zk-panel / TabView 卡片 / zk-editor"] --> P["v-expansion-panels<br/>裸放，自身不带描边类"]
  P --> T["ExpansionPanelTitle<br/>头像 + 标题 + 说明 + actions + chevron"]
  T --> B["面板内容<br/>Vuetify 默认内边距"]
```

这张图说两条硬约束。第一，**描边盒恰好一层且只能由外层容器提供**：`v-expansion-panels` 自身禁止再挂 `.zk-panel` / `.zk-editor` / `.zk-hairline`，否则面板组与外层参考栏各带一层描边，形成双层框。第二，**标题区必须走 `ExpansionPanelTitle`**：它统一渲染图标头像（tonal + 40px）、`.zk-section-title` 主标题、`.zk-hint` 说明，并补回被 `actions` 槽顶替的 chevron；用法处自写标题结构会让图标、字号、箭头三处分叉。

其余不可覆写的部分由 `main.scss` 全局承担：`.v-expansion-panel__shadow` 全站 `display: none`；`.v-expansion-panel-title__icon` 补 `align-items: center`（否则 `x-small` 元信息图标与展开箭头错位）；`size="sm"` 把收起态压到 `--zk-panel-title-height-compact`（32px），只收纵向与最小高度、横向保持 24px，以维持「标题头像左缘 ↔ 展开后正文左缘」对齐。两处覆盖都用「两个类」（0-2-0），保证浮层内同样命中。

手风琴语义是**同一时刻只展开一项**：禁止声明 `multiple`（`variant` 只落样式类，是否多开只由 `multiple` 决定），同一手风琴内的 `v-model` 必须是单值。

### 10.5 表格规范

| 关注点 | 取值 / 做法 | 来源 |
| --- | --- | --- |
| 密度 / 行高 / 表头高 | `compact`；36px；40px | `vuetify.ts`、`--zk-table-*` |
| 表头排版 | caption + 600 + uppercase + `on-surface-variant` | `main.scss` |
| 行 hover | `rgb(var(--v-theme-primary), 0.06)` | `.v-data-table tbody tr:hover` |
| 页脚每页数目下拉 | 32px（`--zk-control-height-dense`） | `.v-data-table-footer__items-per-page .v-select` |
| 行级启停 | `EnabledSwitchCell`（乐观更新 + 按行 pending + 失败回退），不进操作列菜单 | `components/table/EnabledSwitchCell.vue` |
| 操作列 | `__actions` 由 `useColumnVisibility` 统一居中并固定置尾 | `utils/column.ts` |
| 单元格 / 列配置 | 一律 `adaptive-cell` / `useColumnVisibility` | `components/table` |

`.zk-row-hover`（瞬时态，6%）与 `.zk-row-selected`（持久态，12%）刻意与表格行 hover 同强度，分开命名以便独立调整。

### 10.6 表单与提示

- 输入族统一 outlined + compact；`hint` 只保留**不可推断**的约束（格式、范围、副作用），用 `.zk-hint`，禁止用段落解释界面如何操作。
- 密码类字段的 `append-inner-icon` 表达**当前状态**而非点击后的动作（明文 `mdi-eye`、掩码 `mdi-eye-off`），`type` 与图标由同一开关驱动。先例：`components/forms/PasswordField.vue`。
- 提交类按钮统一 `v-request="handler"`（`web/src/directives/request.ts`），由指令接管 pending 禁用与 `.zk-request-loading` spinner；纯导航 / 纯前端按钮不得加。
- 提示条用 `VAlert`（tonal + compact），全局轻提示用 `VSnackbar`（顶部）；禁止高饱和色块，语义色只表达状态。

### 10.7 图表规范

```mermaid
flowchart LR
  P["页面 option<br/>series / xAxis / yAxis"] --> M["withChartTheme(option, theme)"]
  H["useChartTheme()<br/>ComputedRef ChartTheme"] --> M
  V["Vuetify theme.colors<br/>--v-theme-*"] --> H
  M --> E["ECharts 渲染<br/>随主题切换重算"]
```

所有 ECharts 实例都由 `utils/chartTheme.ts` 驱动：页面只提供业务 option，主题默认值由 `withChartTheme` 深合并注入（数组替换、页面显式值优先，`grid` 刻意留给页面），`useChartTheme()` 返回响应式 `ComputedRef`，亮暗切换自动重算。

| 元素 | 颜色来源 |
| --- | --- |
| 系列色 | `ChartTheme.palette`：`primary → secondary → success → warning → error → info` 去重后，用主色明暗变体（向白 70% / 45%、向黑 20% / 35%）补足到 8 色 |
| 文本（标题、轴标签、tooltip） | `textColor` = `on-surface`（缺省回退 `on-background`） |
| 图例 / 弱化标签 | `subTextColor` = `on-surface-variant` |
| 网格 / 轴线 / 分割线 | `gridColor` = 文本色 12% 透明度 |
| tooltip | 背景 `surface`、描边 `surface-variant`、文字 `textColor` |
| 坐标轴默认值 | 仅当 option 含 `xAxis` / `yAxis` 时注入；饼图等不注入，避免凭空引入 grid 组件触发未注册报错 |

尺寸经公开 props（`height` / `width`，默认 `400px` / `100%`）绑定，属「运行期计算值」例外；系列色禁止硬编码。助手 Markdown 内的 mermaid 图表走 `utils/mermaidTheme.ts`：模型用 `classDef` 的 `zkKey` / `zkWarning` / `zkError` 标注强调节点，由 `decorateMermaidSvg` 统一映射为 primary / warning / error。

---

## 11. 就地样式禁令

### 11.1 五条禁令

| # | 禁令 | 反例 | 正例 |
| --- | --- | --- | --- |
| 1 | 禁止内联 `style` / `:style` | `<div style="max-width: 1440px">` | `<v-container class="zk-page-container">` |
| 2 | 禁止硬编码颜色 | `color: #4B5563;` | `class="text-on-surface-variant"` |
| 3 | 禁止令牌外数值 | `font-size: 13px; border-radius: 8px;` | `font-size: var(--zk-font-size-body); border-radius: var(--zk-radius-md);` |
| 4 | 禁止在 `.vue` 声明 `border` / `background-color` / `color` / `font-size` / `border-radius` / `box-shadow` | `<style scoped>.box { border: 1px solid …; }</style>` | 容器挂 `.zk-panel`，scoped 只留布局 |
| 5 | 禁止重复声明 `defaults` 已覆盖的属性 | `<v-select variant="outlined" density="compact" />` | `<v-select />` |

### 11.2 反例（自建骨架与就地样式）

```vue
<!-- 反例一：自建对话框骨架，标题栏高度、宽度档、圆角三处同时分裂 -->
<v-dialog v-model="visible" max-width="760" persistent>
  <v-card>
    <v-card-title class="text-h6 font-weight-600">编辑</v-card-title>
    <v-card-text>...</v-card-text>
  </v-card>
</v-dialog>

<!-- 反例二：div 自带边框、令牌外字号与圆角、transition all -->
<style scoped>
.panel {
  border: 1px solid rgb(0 0 0 / 24%);
  font-size: 13px;
  border-radius: 8px;
  transition: all 0.3s; /* 连布局属性一起过渡，且时长不在令牌里 */
}
</style>
```

两个反例分别踩中「骨架自治」与「就地样式」两条线：反例一让标题栏、宽度档、圆角脱离 `AppDialog`，全站同类对话框随之分裂；反例二的描边用字面量颜色，切到暗色主题后失效，`13px` 绕过字号令牌、`8px` 不在圆角四档内，`transition: all` 则把布局属性一并纳入过渡。对应正解见 11.1 表格的「正例」列：容器挂 `.zk-panel`，`<style scoped>` 只保留 flex / grid / 溢出等布局声明。

### 11.3 兜底与已注册例外

`web/stylelint.config.js` 用 `declaration-property-value-disallowed-list`（键 `/.+/` 匹配所有属性）拦截两类值：hex 颜色，以及与数字直接相邻的 `rgb(` / `rgba(` / `hsl(` / `hsla(` 字面量；`rgb(var(--v-theme-*))` 与 `rgb(var(--v-theme-*), 0.12)` 这类带变量的写法不在拦截范围。`src/styles/**/*.{css,scss}` 豁免（令牌层正是定义字面量的地方），该目录下的 `.vue` 不豁免。

当前 `web/src` 内联 `:style` 共 11 处，全部为运行期计算值：`RegoEditor` / `MarkdownEditor` / `AssistantMarkdown` 的全屏层级、`CodeMirrorField` 的 `minHeight`、五个图表组件（`LineChart` / `BarsChart` / `PieChart` / `HeatmapChart` / `WordCloudChart`）的 `height` / `width`、`ScrollToBottomFab` 的动态定位、`ApiTreeNode` 的树行缩进。其余场景一律走类。

---

## 12. 明暗主题

- 切换只改 Vuetify 主题名（初始值来自 `localManager.getTheme()`，太阳 / 月亮按钮翻转 `appStore.theme`），颜色随 `--v-theme-*` 同步；组件里没有任何主题分支判断。
- 亮色侧只有两处显式覆写，都在 `main.scss`：`.v-theme--light .v-card` 的描边升到 `--zk-hairline-opacity-strong`（0.16），以及 `html` 的 overscroll 底色取 `background`；开关轨道不做覆写（浅灰轨道在白表面上本就清晰）。
- 暗色额外覆写两处：开关关闭态轨道改 `on-surface` 半透明（`--zk-switch-track-opacity` 0.38），因为 `surface-variant`（`#1D242E`）与 `surface`（`#151A21`）几乎同色、轨道会融进底色；禁用态整体不透明度抬到 0.45，避免轨道形态丢失。
- 编辑器 caret 随主题：`.cm-editor.cm-focused .cm-content { caret-color: rgb(var(--v-theme-on-surface)) }`（0-3-0 压过 CodeMirror baseTheme 的 0-2-0，不加 `!important`——`drawSelection()` 会用 `!important` 隐藏原生 caret）。

---

## 13. 可访问性

| 项 | 现状 |
| --- | --- |
| 键盘焦点 | 全局 `:focus-visible:not(input, textarea, select)` → 2px primary 描边 + 2px offset；输入控件沿用 Vuetify 自身聚焦指示（排除项避免叠加第二圈蓝框） |
| 对比度 | 正文 ≥ 4.5:1；次级文本亮色约 7:1、暗色约 6.9:1；开关轨道暗色下对底色约 3:1（非文本 UI 要求） |
| 状态表达 | 必须「文字 / 图标 + 语义色」，禁止只靠颜色；语义色不用于装饰 |
| 图标按钮 | 一律 `variant="text"` + `:title` + `:aria-label` |
| 拖拽手柄 | `role="separator"` + `:aria-orientation` + `:title` / `:aria-label`（`ResizeHandle.vue`） |
| 弹窗语义 | `VDialog` 提供焦点陷阱与 ESC；`persistent` 只拦截遮罩点击与 ESC |
| 字号下限 | 11px 仅用于非交互技术信息，可交互文本不小于 12px |

---

## 14. 评审清单

改前端视觉时逐项自查，任一为「否」即需返工：

1. 新增数值是否登记在 `tokens.scss`（`$zk-x` + `--zk-x` 双写）？是否复用已有令牌而非新增近似值？
2. 颜色是否只来自 `rgb(var(--v-theme-*))` 或主题工具类？有没有 hex / `grey-*` / `text-medium-emphasis`？
3. 组件 `<style scoped>` 内是否只剩布局属性？
4. 是否重复声明了 `defaults` 已覆盖的属性？
5. 覆盖 Vuetify 组件类时前缀是否正确（应用内带 `.v-application`，浮层内不带且权重更高）？
6. 多组件复用的外观是否收敛到 `.zk-*`？有没有在组件里新建 `.zk-*` 类？
7. 过渡是否显式列出属性、只用两个时长令牌？有没有 `transition: all`？
8. 对话框是否走 `AppDialog` 且宽度取自 `size`？长耗时任务是否 `persistent` 且状态挂页面级？
9. 展开面板是否走 `ExpansionPanelTitle`、面板组自身不带描边类、没有声明 `multiple`？
10. 是否用说明文本解释界面操作（应由 title / icon / hint 承载不可推断约束）？
11. 图表是否经 `useChartTheme` + `withChartTheme`，系列色取自 `palette`？
12. 自定义 padding / margin 是否为 4 的倍数？
13. `npm run lint:style` 与 `npm run type-check` 是否通过？

---

## 15. 关键不变量

1. **数值唯一来源是令牌层**：字号、间距、圆角、高度、宽度档、动效时长都不得在令牌层之外首次出现。
2. **颜色唯一来源是主题层**：令牌层不定义颜色；亮暗两套主题各自完整，不存在只在单主题生效的色值。
3. **依赖单向**：组件层 → 外壳层 → 主题层 → 令牌层；反向依赖即越层。
4. **默认值只声明一次**：`defaults` 覆盖的属性在用法处不得重复声明。
5. **组件层只留布局**：`<style scoped>` 出现视觉属性即违规，由评审与 Stylelint 双重把关。
6. **扁平优先**：卡片 / AppBar / 工具栏恒为 `elevation=0` + 1px hairline；阴影只用于浮层且不叠加。
7. **层级只由 overlay 栈分配**：除 `--zk-z-tooltip` 外不存在静态 z-index 档位。
8. **描边盒恰好一层**：展开面板族的盒由外层容器提供，面板组自身裸放。
9. **变体成对定义**：同一功能族共享骨架与基线，变体在组件内集中实现，不在用法处自造。
10. **配色各有唯一入口**：`chartTheme.ts` / `mermaidTheme.ts` / `editorHighlight.ts`，禁止第二套。

---

## 16. 失败模式与降级

| 失败点 | 现象 | 影响 | 当前兜底 |
| --- | --- | --- | --- |
| 令牌外数值 | 同类组件尺寸不一致 | 视觉漂移，难以整体调整 | Stylelint 只拦颜色，尺寸靠评审清单 |
| 硬编码颜色 | 切到暗色后描边 / 文字消失或过亮 | 主题不可用 | Stylelint `declaration-property-value-disallowed-list` |
| 浮层规则带 `.v-application` 前缀 | 对话框 / 菜单内样式完全不生效（静默） | 观感与主应用分裂 | 规范约定 + 更高权重的选择器写法 |
| 覆盖规则权重不足 | 声明被延迟注入的组件样式反压 | 改动「看起来没生效」 | 应用内加前缀、浮层内提权重，并写理由注释 |
| 重复声明 `defaults` 属性 | 同页出现两种形态（如细轨道与胶囊开关） | 一致性破坏 | 评审清单第 4 项 |
| `VBtn` 用 `loading` 表达后台运行 | 按钮 `pointer-events: none`，无法重开对话框 | 后台运行期间入口失效 | 改用 `ActionButton.spin`（图标旋转且可点击） |
| 组件内写 `z-index` | 后打开的子弹窗被父弹窗遮挡 | 多层级对话框不可用 | 一律接入 overlay 栈与 `useFullscreenLayer` |
| 手写边框替代 hairline | 深色主题下黑边贴黑底，边框失效 | 层级边界丢失 | 统一 `.zk-hairline*` 与全局 `.v-card` 规则 |

---

## 17. 已知不足与改进建议

### 17.1 内联 style 例外清单已落后于实现

现象：`agent-docs/frontend-components.md` 登记「7 处」，实际 `web/src` 有 11 处（含 `CodeMirrorField`、`MarkdownEditor`、`AssistantMarkdown`、`ApiTreeNode`、`HeatmapChart`、`WordCloudChart`；三个 CodeMirror 编辑器的 `minHeight` 已下沉到共用的 `CodeMirrorField`）。原因：新增运行时计算值绑定时未回写规范。影响：清单失去白名单意义，评审无法据此判断某处内联是否为已批准例外。建议：把例外判定落到代码内统一注解（如 `// 内联 style：运行期计算值`），用一条 grep 校验比对清单；或直接把当前 11 处写进规范并注明判定标准。

### 17.2 Stylelint 只拦颜色，不拦尺寸与属性

现象：`declaration-property-value-disallowed-list` 仅覆盖颜色字面量；`border-radius: 8px`、`font-size: 13px`、`transition: all` 在 `*.vue` 的 `<style>` 里不会被拦截。原因：`transition` / `border` 的合法用法过多，纯正则难以区分。影响：规范里最常被违反的「就地样式」实际只有人工评审把关。建议：对 `src/{components,pages}/**/*.vue` 增加一条更窄的覆盖，禁止 `<style>` 中出现 `border` / `background-color` / `box-shadow` / `transition: all`，排除已知的 11 处内联绑定即可上线。

### 17.3 `summary-metric` 未纳入 `.zk-*` 命名体系

现象：`main.scss` 的 `.summary-metric` 内联 `padding: 12px 16px` 与 `border-radius: 8px`，既非 `.zk-*` 前缀，`8px` 也落在圆角四档之外。原因：由某个汇总看板先行落地后未收敛。影响：同族「指标块」再造一个就会与它不一致。建议：重命名为 `.zk-summary-metric`，圆角改 `var(--zk-radius-md)`，内边距改 `var(--zk-space-3) var(--zk-space-4)`。

### 17.4 Vuetify 覆盖的权重策略靠逐条注释维持

现象：浮层内覆盖必须用精确权重（如 `.zk-dialog-toolbar .v-toolbar__content > .v-toolbar-title`）且不能带前缀，应用内又必须带前缀。原因：`vite-plugin-vuetify` 延迟注入，同权重下后注入者胜。影响：新人极易踩坑，且失败是静默的。建议：在 `main.scss` 顶部加一段「覆盖速查」（应用内 / 浮层内两种模板），现状已有逐条理由注释，缺一处总览。

### 17.5 两档字号令牌无消费点

现象：`--zk-font-size-title`（20px）与 `--zk-font-size-heading`（24px）已登记导出，但全库无引用点；页面标题由 Vuetify 标题排版类承担。原因：标题需求被 Vuetify 覆盖后，两档令牌未随之接入或删除。影响：令牌表与实际消费不一致，读者会误以为存在统一标题入口。建议：要么把页面 / 块标题统一切到这两档并补 `.zk-page-title` / `.zk-block-title` 外壳类，要么删除令牌以维持「所有令牌都有消费点」。

### 17.6 无自动化视觉回归

现象：`web/package.json` 只有 `type-check` / `lint` / `lint:style` / `format`，没有测试或截图基线。原因：前端测试基建未建立。影响：主题、令牌与外壳类调整只能人工目测，跨页面回归成本高。建议：先用最小页面清单（登录 / 列表 / 对话框 / 展开面板 / 图表）建立亮暗两套截图基线，再接入 CI 对比。

---

## 18. 源码索引

| 主题 | 文件 |
| --- | --- |
| 令牌定义与双导出 | `web/src/styles/tokens.scss` |
| 外壳类与全局覆盖 | `web/src/styles/main.scss` |
| Vuetify SASS 覆写与断点 | `web/src/styles/settings.scss` |
| 主题色与组件默认值 | `web/src/plugins/vuetify.ts` |
| 样式门禁 | `web/stylelint.config.js` |
| 对话框骨架 | `web/src/components/base/AppDialog.vue` |
| 展开面板标题骨架 | `web/src/components/base/ExpansionPanelTitle.vue` |
| 可拖拽手柄 | `web/src/components/base/ResizeHandle.vue` |
| 导航标识徽章 | `web/src/components/base/NavBadge.vue` |
| 标签页容器 / 操作按钮组 | `web/src/components/base/TabView.vue`、`web/src/components/base/ActionButtonGroup.vue` |
| 列表骨架 / 行级启停 | `web/src/components/table/SearchTable.vue`、`web/src/components/table/EnabledSwitchCell.vue` |
| 列显示配置 | `web/src/utils/column.ts` |
| Markdown 字段 | `web/src/components/forms/MarkdownEditor.vue` |
| 编辑器外壳与语法色 | `web/src/styles/main.scss`、`web/src/utils/editorHighlight.ts` |
| 图表 / mermaid 主题 | `web/src/utils/chartTheme.ts`、`web/src/utils/mermaidTheme.ts` |
| 全屏层级 | `web/src/utils/fullscreenLayer.ts` |
| 主布局 / 居中布局 | `web/src/layouts/MainLayout.vue`、`web/src/layouts/CentralLayout.vue` |
| 顶栏 | `web/src/components/base/AppHeader.vue` |
| 请求按钮指令 | `web/src/directives/request.ts` |
| 无效值占位符 | `web/src/utils/base.ts` |
| 设计规范分册 | `agent-docs/frontend-design.md`、`agent-docs/frontend-components.md` |
