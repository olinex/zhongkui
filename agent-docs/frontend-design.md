# 前端设计基座规范（令牌 / 色板 / 排版 / 层级）

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- 四层样式：令牌（`tokens.scss`）→ 主题（`vuetify.ts`）→ 外壳（`main.scss` 的 `.zk-*`）→ 组件（scoped 只布局），上层不得越层造值。
- 颜色只取 `rgb(var(--v-theme-*))` 或 `--zk-*`；令牌层不定义颜色；亮暗双主题同步。
- 数值（字号 / 间距 / 圆角 / 边框 / 高度 / 宽度 / 阴影）只取令牌；圆角四档 4/6/12/pill；间距 4px 栅格。
- 扁平优先：卡片 / AppBar `elevation=0` + hairline；仅浮层用 `$zk-shadow-sm`，禁止叠加阴影。
- 默认值集中在 `plugins/vuetify.ts`，用法处禁止重复声明；输入族 outlined + compact；开关 small + inset；展开面板单开。
- 组件骨架：`AppDialog`、`ExpansionPanelTitle`、`ResizeHandle`、`.zk-editor`、`MarkdownEditor`、`SearchTable`、`CentralLayout`。
- 文本层级：主文本 `text-on-surface`，次级 `text-on-surface-variant`，说明用 caption；技术值 `.font-mono`。
- 禁止内联 style / 硬编码颜色 / 令牌外数值 / 组件内声明视觉属性；`<style scoped>` 只留布局。
- Vuetify 覆盖：应用内带 `.v-application` 前缀；浮层内部禁止该前缀，改用更高权重选择器。
- 布局：MainLayout rail + expand-on-hover、`.zk-page-container` 1440、AppBar hairline、列表页骨架固定。
- 功能开关：入口不隐藏、以不可用态展示；说明页走路由守卫；标识徽章 lock 优先 tenant。
- 图表统一 `useChartTheme` + `withChartTheme`，系列色取 `ChartTheme.palette`，禁止硬编码。
- 本分册与 `agent-docs/frontend-components.md` 共同构成前端设计系统唯一信任源；与实现不一致时同时修正两侧，禁止新增第二份设计文档。
- 组件骨架 / 布局 / 功能开关 / 图表见 `agent-docs/frontend-components.md`。
- 细则见下文各节。

## 细则

### 样式体系分层（Style Layering）

本节的源文件是设计规范的**实现载体**（唯一信任源见 `agent-docs/frontend-components.md`「单一信任源」）：

| 载体                                                                                      | 职责                                                                   |
| ----------------------------------------------------------------------------------------- | ---------------------------------------------------------------------- |
| `web/src/plugins/vuetify.ts`                                                              | 主题色（`theme.colors`）与组件默认值（`defaults`）                     |
| `web/src/styles/tokens.scss`                                                              | 设计令牌：字体 / 字号 / 字重 / 间距 / 圆角 / 边框 / 高度 / 宽度 / 阴影 |
| `web/src/styles/main.scss`                                                                | 全局样式与 `.zk-*` 复用外壳类                                          |
| `web/src/styles/settings.scss`                                                            | Vuetify SASS 覆写（`$border-radius-root` / `$body-font-family` 等）    |
| `web/src/components/base/AppDialog.vue`                                                   | 对话框骨架                                                             |
| `web/src/components/base/ExpansionPanelTitle.vue`                                         | 展开面板标题区骨架                                                     |
| `web/src/components/base/ResizeHandle.vue`                                                | 可拖拽边框手柄（握把视觉 + 指针拖拽逻辑）                              |
| `web/src/utils/editorHighlight.ts`                                                        | 编辑器语法高亮配色                                                     |
| `web/src/utils/chartTheme.ts`                                                             | 图表主题合成                                                           |
| `web/src/utils/mermaidTheme.ts`                                                           | 助手 Markdown 内 mermaid 图表主题、强调节点配色与判断节点连线吸附      |
| `web/src/layouts/{MainLayout,CentralLayout}.vue`、`web/src/components/base/AppHeader.vue` | 布局骨架                                                               |

样式按**四层**组织，上层只能引用下层，禁止越层就地造值：

| 层       | 位置                         | 职责                          | 允许内容                                                                                                                                                                                                                                            |
| -------- | ---------------------------- | ----------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 1 令牌层 | `web/src/styles/tokens.scss` | **唯一数值来源**              | `$zk-*`（SASS）+ `--zk-*`（CSS 变量）双导出：字体族、字号档位、字重、控件高度、工具栏高度、表格行高、4px 间距栅格、圆角四档、hairline 边框、对话框宽度四档、容器宽度、内容尺寸约束、可拖拽握把、编辑器外壳、面板表面透明度、z-index、过渡时长、阴影 |
| 2 主题层 | `web/src/plugins/vuetify.ts` | **唯一颜色来源** + 组件默认值 | `theme.colors`（导出为 `--v-theme-*`）+ `defaults`（组件 `variant` / `density` / `rounded` / `elevation` / `maxWidth`）                                                                                                                             |
| 3 外壳层 | `web/src/styles/main.scss`   | 跨组件复用外观                | `.zk-*` 复用类 + Vuetify / CodeMirror 内部类覆盖                                                                                                                                                                                                    |
| 4 组件层 | `*.vue` 的 `<style scoped>`  | **仅**布局定位                | flex / grid、尺寸约束、溢出、定位                                                                                                                                                                                                                   |

要改视觉先改对应的唯一来源：

- **数值**（字号 / 间距 / 圆角 / 边框 / 阴影 / 高度 / 宽度档位）→ `web/src/styles/tokens.scss`，新增视觉数值必须先在此登记令牌
- **颜色**（含语义色与文字色）→ `plugins/vuetify.ts` 的 `theme.colors`，消费方式 `rgb(var(--v-theme-xxx))`
- **跨组件复用外观**（面板 / 编辑器外壳 / 区块标题 / 提示文本）→ `styles/main.scss` 的 `.zk-*` 类
- **编辑器语法高亮配色** → `utils/editorHighlight.ts`（`LIGHT_PALETTE` / `DARK_PALETTE` / `sqlHighlightFor`），禁止新增第二套配色
- **助手 Markdown 内 mermaid 图表配色** → `utils/mermaidTheme.ts`（`mermaidConfigFor` / `decorateMermaidSvg`），禁止在组件里就地写图表色值。强调节点由模型在源码里用 `classDef` 的 `zkKey` / `zkWarning` / `zkError` 标注（约定同时写在 `mermaid_check` 工具说明里），`decorateMermaidSvg` 把它们统一映射为 primary / warning / error 强调色；连线走向沿用 mermaid 原生渲染，不做端点吸附或路径改写

外壳层（`main.scss`）的 `.zk-*` 类按用途分为边框、面板、排版、编辑器、请求态、布局、交互态、AI 对话与网络栈对比等族，
完整清单以该文件为准；同文件另注册 `.font-mono` 与 CodeMirror / 示例悬停块等辅助类。新增外壳类必须注册在 `main.scss`，
禁止在组件内新建 `.zk-*` 类。

覆盖 Vuetify 组件类必须带 `.v-application` 前缀：

- `vite-plugin-vuetify` **延迟注入**组件样式，注入位置在 `styles/main.scss` 之后；因此外层用**单个** `.zk-*` 类去覆盖 Vuetify 组件类（与 `.v-container` / `.v-card` 等同为单类权重）**不可靠**——同权重下后者胜出，声明会被静默吞掉。
- 一律写成 `.v-application .zk-xxx`（现有先例：`.v-application .v-card`、`.v-application .zk-page-container`）。
- 反例：`.zk-page-container { max-width: 1440px }` 会被 `.v-container` 的媒体查询 `max-width`（1280 / 1920 / 2560px）覆盖，令牌在视口 ≥ 1920px 时静默失效。
- **例外——对话框 / 浮层内部禁止带 `.v-application` 前缀**：`VDialog` 内容经 `v-overlay-container` 挂载到 `body` 下，**不在 `.v-application` 祖先链内**，带前缀的选择器会完全不匹配（该前缀会使对话框工具栏样式与全局 hairline 描边同时静默失效）。这类规则改以**严格高于目标 Vuetify 规则的选择器权重**取胜，与注入顺序无关：如 `.zk-dialog-toolbar .v-toolbar__content`（0-2-0）覆盖 `.v-toolbar__content`（0-1-0）、`.zk-dialog-toolbar .v-toolbar__content > .v-toolbar-title`（0-3-0）覆盖 Vuetify 同构规则（0-2-0）。

量化边界（本节只保留跨节总则，各数值档位以专节表格为准）：

- 颜色只取 `rgb(var(--v-theme-*))` 或 `--zk-*`，不得出现 hex / `rgb(数字…)` / `grey-*`
- 间距只走 4px 栅格（`--zk-space-1..6` = 4/8/12/16/24/32px）；Vuetify 密度工具类（如 `pa-4` / `pa-md-6`）映射同一节奏（`pa-4` = 16px、`pa-md-6` = 24px），自定义 margin / padding 一律取令牌，禁止自由像素值
- 字号与字重、控件 / 工具栏 / 表格行高、圆角、对话框宽度与 hairline 一律取令牌，档位分别见「字号与排版」「圆角、阴影与扁平化」「组件与变体约定」与「色板与主题」
- 全屏居中页（认证页 / 错误页）的表面宽度固定 `--zk-centered-surface-width`(420px)，不随视口放大；高度上限由 `100dvh` 减去 Vuetify 布局偏移（`--v-layout-top` / `--v-layout-bottom`）推导，超出时表面内部滚动。禁止用 `vw` / 百分比表达宽度；高度也必须与内容无关（`height: 100%` 会与 `v-main` 的 `flex: 1 0 auto` 形成循环，永不收缩）

正例：

```vue
<template>
  <!-- 视觉来自外壳类与主题令牌，组件只负责布局 -->
  <div class="zk-panel pa-4 d-flex flex-column ga-2">
    <span class="zk-section-title">{{ $t("...") }}</span>
    <span class="zk-hint">{{ $t("...") }}</span>
  </div>
</template>

<style scoped>
/* 仅布局定位 */
.panel-body {
  display: grid;
  grid-template-columns: 1fr auto;
  gap: var(--zk-space-2);
  overflow: auto;
}
</style>
```

反例：

```vue
<style scoped>
.panel {
  /* 反例：颜色字面量，主题切换后失效 */
  border: 1px solid rgb(0 0 0 / 24%);
  /* 反例：令牌外字号 */
  font-size: 13px;
  /* 反例：令牌外圆角（只允许 4 / 6 / 12 / pill） */
  border-radius: 8px;
}
</style>
```

### 设计原则（Design Principles）

本产品是运维人员在压力下使用的网络流量审计平台，界面遵循三条原则：

1. **简洁（Simplicity）**——一屏只做一件事。布局紧凑但可预期；扁平表面 + 细边框替代重阴影；禁止装饰性渐变与花饰。
2. **易用（Ease of use）**——紧凑的输入控件与表格，导航尽量让位（rail 抽屉悬停展开）。高频操作一步可达，任何状态变化都同时用**文字 / 图标**表达，而不只靠颜色。
3. **信息清晰（Clear information delivery）**——技术性取值（ID、哈希、hex、字节数）一律用等宽字体 + 表格数字（tabular numerals），保证列与哈希对齐。语义色只表达**状态**，不用于装饰。

### 色板与主题（Color Palette）

**颜色的唯一来源是 `web/src/plugins/vuetify.ts` 的 Vuetify 主题**，一律经 `rgb(var(--v-theme-*))` 消费；令牌层（`tokens.scss`）刻意**不定义任何颜色**，以保证亮 / 暗两套主题始终同步。

| Token                | Light     | Dark      | 用途                                                             |
| -------------------- | --------- | --------- | ---------------------------------------------------------------- |
| `background`         | `#E6EAF0` | `#0E1116` | 页面底色（亮色刻意压暗，让白色表面浮起）                         |
| `surface`            | `#FFFFFF` | `#151A21` | 卡片 / sheet / AppBar / tooltip 背景                             |
| `surface-variant`    | `#E2E7EF` | `#1D242E` | tooltip 描边、次级表面                                           |
| `primary`            | `#2563EB` | `#3B82F6` | 主操作、选中、导航激活态                                         |
| `secondary`          | `#64748B` | `#94A3B8` | 次操作、中性强调                                                 |
| `success`            | `#16A34A` | `#22C55E` | 成功状态                                                         |
| `warning`            | `#D97706` | `#FBBF24` | 警告状态                                                         |
| `error`              | `#DC2626` | `#EF4444` | 错误 / 破坏性状态                                                |
| `info`               | `#0891B2` | `#22D3EE` | 信息状态                                                         |
| `border`             | `#D5DCE7` | `#262E3A` | 自定义色，供 `color="border"` 使用（输入框 / chip / badge 填充） |
| `outline`            | `#B4C0D2` | `#37404F` | 自定义色，供 `color="outline"` 使用                              |
| `on-background`      | `#1F2937` | `#E5E7EB` | `background` 上的主文本                                          |
| `on-surface`         | `#1F2937` | `#E6E8EC` | `surface` 上的主文本                                             |
| `on-surface-variant` | `#4B5563` | `#9CA3AF` | 次级文本（说明、表头）                                           |
| `on-primary`         | `#FFFFFF` | `#FFFFFF` | `primary` 上的文本 / 图标                                        |
| `on-secondary`       | `#FFFFFF` | `#0F172A` | `secondary` 上的文本 / 图标                                      |
| `on-success`         | `#FFFFFF` | `#052E16` | `success` 上的文本 / 图标                                        |
| `on-warning`         | `#FFFFFF` | `#422006` | `warning` 上的文本 / 图标                                        |
| `on-error`           | `#FFFFFF` | `#FFFFFF` | `error` 上的文本 / 图标                                          |
| `on-info`            | `#FFFFFF` | `#083344` | `info` 上的文本 / 图标                                           |

**边框与描边**：主题额外注册了 `border` / `outline` 两个自定义色，仅用于 `color="border"` / `color="outline"` 场景；**分隔线与卡片描边禁止硬编码 hex**，一律用 `on-surface` 半透明 tint（与 Vuetify 自身的 border-opacity 语义一致）：

```scss
border: var(--zk-hairline-width) solid
  rgb(var(--v-theme-on-surface), var(--zk-hairline-opacity));
```

| Hairline 令牌                  | 值   | 用途                                   |
| ------------------------------ | ---- | -------------------------------------- |
| `--zk-hairline-width`          | 1px  | 分隔线、卡片 / 抽屉 / AppBar 描边      |
| `--zk-hairline-opacity`        | 0.12 | 主值，暗色主题使用                     |
| `--zk-hairline-opacity-strong` | 0.16 | 亮色主题强化值，让白卡片与浅灰页底分离 |

外壳层已注册 `.zk-hairline` / `.zk-hairline-top` / `.zk-hairline-right` / `.zk-hairline-bottom` 与全局 `.v-card` 规则，可复用场景不必重述边框。

**对比度**：文本颜色只取 `on-surface`（主文本）与 `on-surface-variant`（次级 / 说明文本），两者在各自主题的 `surface` 上均满足 WCAG AAA（≥ 4.5:1）：

| 颜色                                    | 亮色（`surface` `#FFFFFF`） | 暗色（`surface` `#151A21`） |
| --------------------------------------- | --------------------------- | --------------------------- |
| `on-surface`（主文本）                  | ≈ 14:1                      | ≈ 14:1                      |
| `on-surface-variant`（次级 / 说明文本） | ≈ 7.5:1                     | ≈ 7.0:1                     |

### 字号与排版（Typography）

字体栈定义在 `tokens.scss`（`$zk-font-family` / `$zk-font-mono`，导出为 `--zk-font-family` / `--zk-font-mono`）：

```scss
$zk-font-family:
  "Roboto",
  "PingFang SC",
  "Hiragino Sans GB",
  "Microsoft YaHei",
  "Noto Sans SC",
  system-ui,
  -apple-system,
  "Segoe UI",
  sans-serif;

$zk-font-mono:
  ui-monospace, "SF Mono", sfmono-regular, menlo, consolas, "Liberation Mono",
  monospace;
```

`styles/settings.scss` 把同一字体族接到 Vuetify 的 `$body-font-family` / `$heading-font-family`，全部组件自动继承。

**字号档位**（禁止在组件里写裸 `font-size`）：

| 令牌                      | 值               | 角色                            |
| ------------------------- | ---------------- | ------------------------------- |
| `--zk-font-size-micro`    | 0.6875rem (11px) | 极次要技术标识（`.zk-text-micro`） |
| `--zk-font-size-caption`  | 0.75rem (12px)   | 提示、表头、时间戳与次级元信息  |
| `--zk-font-size-body`     | 0.875rem (14px)  | 正文、表格单元格、字段标签      |
| `--zk-font-size-subtitle` | 1rem (16px)      | 区块标题（`.zk-section-title`） |
| `--zk-font-size-title`    | 1.25rem (20px)   | 块标题                          |
| `--zk-font-size-heading`  | 1.5rem (24px)    | 页面标题                        |
| `--zk-editor-font-size`   | 0.8125rem (13px) | CodeMirror 编辑器正文           |

**字重**：`--zk-font-weight-regular`(400) / `--zk-font-weight-medium`(500) / `--zk-font-weight-semibold`(600)。

**控件与 chrome 高度**：

| 令牌                               | 值   | 用途                                      |
| ---------------------------------- | ---- | ----------------------------------------- |
| `--zk-control-height-compact`      | 40px | 输入控件，`density="compact"`（全站默认） |
| `--zk-control-height-default`      | 48px | 输入控件，`density="default"`             |
| `--zk-toolbar-height-compact`      | 48px | 紧凑工具栏（对话框标题栏）                |
| `--zk-table-row-height-compact`    | 36px | 紧凑数据表行高                            |
| `--zk-table-header-height-compact` | 40px | 紧凑数据表表头高                          |

**已由 `main.scss` 集中承载的排版规则**（页面不得重复声明）：

| 场景         | 取值                                                                         | 位置                           |
| ------------ | ---------------------------------------------------------------------------- | ------------------------------ |
| 正文基线     | body 字号 + `font-variant-numeric: tabular-nums`                             | `main.scss` `body`             |
| 数据表表头   | caption 字号、600、uppercase、`letter-spacing: 0.05em`、`on-surface-variant` | `main.scss` `.v-data-table th` |
| 区块标题     | `.zk-section-title`（subtitle + 600 + `on-surface`）                         | `main.scss`                    |
| 提示文本     | `.zk-hint`（caption + `on-surface-variant`）                                 | `main.scss`                    |
| 字段错误文本 | `.zk-error-text`（caption + `error`）                                        | `main.scss`                    |
| 分组标签     | `.zk-label-caps`（caption + 600 + uppercase + `on-surface-variant`）         | `main.scss`                    |
| 技术性取值   | `.font-mono`（等宽栈 + tabular numerals）                                    | `main.scss`                    |

行高跟随 Vuetify 组件默认值，不另立一套 line-height scale。

**无效值占位符**：字段在当前上下文无意义 / 不适用时（如非向量档位的「向量维度」、未填写的可选值），统一以 em dash「—」占位（配 `class="zk-hint"`），与正常取值区分。该字符经 `utils/base.ts` 的 `INVALID_PLACEHOLDER` 引用，禁止就地写 `0` / 空串 / 其它符号充当无效值。

**`.font-mono` 用途**：ID（union ID / rule ID / task ID）、哈希、十六进制值、字节 / 包计数：

```vue
<span class="font-mono">{{ packet.hex }}</span>
```

正文自身已设 `font-variant-numeric: tabular-nums`，数字默认即对齐。

### 圆角、阴影与扁平化（Radius / Shadow / Elevation）

圆角**只有四档**（`tokens.scss`），`8px` 之类一律违规，须就近取令牌：

| 令牌                                   | 值    | 典型用途                                                     |
| -------------------------------------- | ----- | ------------------------------------------------------------ |
| `$zk-radius-sm` / `--zk-radius-sm`     | 4px   | 小元素、代码块、滚动条滑块、编辑器外壳                       |
| `$zk-radius-md` / `--zk-radius-md`     | 6px   | 输入控件、按钮、面板（同时是 Vuetify `$border-radius-root`） |
| `$zk-radius-lg` / `--zk-radius-lg`     | 12px  | 卡片、对话框                                                 |
| `$zk-radius-pill` / `--zk-radius-pill` | 999px | 胶囊（badge、计数标记、步骤徽标）                            |

- Vuetify 根圆角在 `styles/settings.scss` 覆写为 **6px**（`$border-radius-root: 6px`），所有输入框与按钮自动继承。
- 卡片经 `main.scss` 的全局 `.v-card` 规则渲染为 **12px**。
- 对话框经 `vuetify.ts` 默认值取 `rounded="lg"`（12px）；菜单取 `rounded="md"`（6px）。

**扁平是默认。** 卡片与 AppBar 用 `elevation="0"` + 1px hairline 描边替代重阴影：

```scss
.v-application .v-card {
  border: var(--zk-hairline-width) solid
    rgb(var(--v-theme-on-surface), var(--zk-hairline-opacity));
  border-radius: var(--zk-radius-lg);
}
```

`VCard: { elevation: 0 }`、`VToolbar: { density: "compact", elevation: 0 }`、`VAppBar: { elevation: 0 }` 均为 `vuetify.ts` 默认值，用法处无需再写 `elevation`。AppBar 的分隔线来自 `.zk-hairline-bottom`（`AppHeader.vue`）。

仅菜单 / 气泡 / 拖拽浮层这类罕见的抬升层使用阴影令牌（按暗色主题调校）：

| 令牌            | 值                                                        |
| --------------- | --------------------------------------------------------- |
| `$zk-shadow-sm` | `0 1px 2px rgb(0 0 0 / 20%), 0 1px 3px rgb(0 0 0 / 30%)`  |
| `$zk-shadow-md` | `0 2px 4px rgb(0 0 0 / 24%), 0 4px 12px rgb(0 0 0 / 32%)` |

优先 `$zk-shadow-sm`；禁止在同一元素叠加多层阴影。
