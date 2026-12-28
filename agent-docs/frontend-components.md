# 前端组件、布局与状态规范

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- 组件默认值集中在 `plugins/vuetify.ts`，用法处禁止重复声明；输入族 outlined + compact；开关 small + inset；展开面板单开。
- 组件骨架固定：`AppDialog`（对话框）、`ExpansionPanelTitle`（展开标题）、`ResizeHandle`（可拖拽边框）、`.zk-editor`（编辑器外壳）、`MarkdownEditor`（Markdown 字段）、`SearchTable`（搜索列表）、`CentralLayout`（全屏居中页）。
- 列表页骨架：筛选行 → 操作按钮组 → 表格；非搜索驱动列表页也必须逐项复用同一骨架类。
- 页面布局根：每个页面模板必须含 `<main-layout>` / `<central-layout>` / `<v-layout>` 之一，重定向中转页在检查脚本中显式豁免；由 `pnpm conventions` 校验。
- 样式借用令牌与外壳类，组件内只写布局；Vuetify 覆盖规则见 `agent-docs/frontend-design.md`，覆盖速查在 `web/src/styles/main.scss` 顶部。
- 功能开关：入口不隐藏，以不可用态展示（抽屉 / 浮层类能力入口例外，可隐藏但须在打开路径给原因与开通引导）；说明页统一走路由守卫；导航徽章 lock 优先于 tenant；平台级入口（`systemOnly`）按当前租户隐藏；`loadFailed` 表示「状态未知」（放行且不置灰）。
- 图表统一 `useChartTheme` + `withChartTheme`，系列色取 `ChartTheme.palette`，禁止硬编码颜色。
- 所有视觉取值（颜色 / 字号 / 圆角 / 间距）以 `agent-docs/frontend-design.md` 的令牌与专节为准。
- 细则见下文各节。

## 细则

### 组件与变体约定（Component & Variant）

- **默认值集中声明**：凡 `plugins/vuetify.ts` 的 `defaults` 已覆盖的属性（`variant` / `density` / `rounded` / `elevation` / `maxWidth` / `size` / `inset`），用法处**禁止**重复声明。默认值全清单见本节末「组件默认值清单」，与 `plugins/vuetify.ts` 的 `defaults` 对象逐项对应。
- **开关统一内嵌轨道**：`v-switch` 的 `size` / `inset` 由 `defaults` 统一（见「组件默认值清单」），用法处**禁止**重声明，否则同一页面会出现细轨道与胶囊轨道两种形态；`density` 不在此列，紧凑容器内仍就地声明 `density="compact"`。
- **一个功能族一个变体基线**：同一功能族的组件（全部对话框、全部 CodeMirror 编辑器、全部信息面板、全部 chip、全部日期时间字段）共享同一骨架与同一视觉基线；需要变体时必须**成对定义**（如 `size: "sm" | "md" | "lg" | "xl"`）并在样式层集中实现，禁止各组件内自写一套。
- **输入族变体基线**：输入类组件一律登记 `variant: "outlined"` + `density: "compact"`（清单见本节末「组件默认值清单」）。Vuetify 这些组件自带默认 variant 为 `filled`，漏登记不报错、只会静默退化为灰色填充；新增或升级输入组件必须同步补登记，并保持清单与 `defaults` 逐项一致。
- **扩展面板单展开**：手风琴语义是**同一时刻只展开一项**（`variant: "accordion"` 见「组件默认值清单」），用法处**禁止**声明 `multiple`。`multiple` 与 `variant` 在 Vuetify 内正交（`variant` 只落样式类，是否多开只由 `multiple` 决定），声明后就只保留手风琴外观却突破单开语义；同一手风琴内的 `v-model` 也必须是**单值**（无展开项时为空串），不得声明为数组。先例：`components/admin/AgentParamPanel.vue`、`pages/[language]/ai/knowledge.vue`。
- **展开面板标题区**：全部 `v-expansion-panels` 的标题一律走 `web/src/components/base/ExpansionPanelTitle.vue`（图标头像 + `.zk-section-title` 标题 + `.zk-hint` 说明；右侧 `actions` 槽插在组件统一渲染的 chevron 之前），**禁止**在用法处自写 `v-expansion-panel-title` 结构或手写 chevron。状态类图标需要旋转动效（运行中 / 加载态）时走组件的 `spin` prop（复用 `@mdi/font` 的 `.mdi-spin` 动画），用法处不得另挂图标。先例：`pages/[language]/profile.vue`、`components/admin/AgentParamPanel.vue`、`components/admin/RegoDryRunPanel.vue`、`components/admin/TagEventRuleDryRunPanel.vue`、`pages/[language]/ai/knowledge.vue`、`components/forms/DatasourceGuidePanel.vue`。
- **标题行元信息收敛为 icon + tooltip**：阶段 / 条目级的运行元信息（模型名、耗时、Token 用量、失败原因等）**禁止**常驻标题行——长文本会挤占并压缩标题可读性。一律收敛为标题行 `actions` 槽内的 info 图标（`mdi-information-outline`，`size="x-small"`，`color="primary"`），hover 经 `v-tooltip` 按需展示、逐行左对齐；无内容时不渲染图标。tooltip 宽度用 `max-width` 属性限制（浮层内容为行内样式，CSS 类覆盖无效）。阶段级元信息（尤其模型名）必须由流式阶段事件（`ai.StageEvent`）随每次阶段状态实时携带，**禁止**只依赖收尾汇总（`DryRunMeta.Calls`）——否则运行中 hover 取不到值。明细每一项统一写作「**标签: 值**」（含模型、耗时、输入 / 输出 / 合计 Token、失败原因），不得混用「标签 值」的空格分隔——同一组文案（如 `metaTotalTokens`）在 tooltip 与汇总脚注等多处复用时，写法必须一致，否则读者无从判断字段边界。先例：`pages/[language]/ai/knowledge.vue`（检索试运行阶段元信息 + 汇总脚注）+ `internal/domain/ai/knowledge/eval.go` 的 `evaluate` 经 `emit` 统一注入 `StageEvent.Model`。
- **展开面板族 = 描边盒 + 盒内平铺条目**：全站 `v-expansion-panels` 一律呈现「一个 hairline 描边盒，盒内以面板间 1px 分隔线分条」，条目自身无边框、无悬浮阴影。描边盒**只能由外层容器提供，且恰好一层**（`.zk-panel` 包裹 div、`TabView` 卡片、`.zk-editor` 外壳三种皆可，按所在页面结构择一）；`v-expansion-panels` 自身**禁止**再带 `.zk-panel` / `.zk-editor` / `.zk-hairline` 等描边类（否则会出现面板组与外层参考栏各带一层描边的双层框）。`.v-expansion-panel__shadow` 抬升阴影已由 `styles/main.scss` 全局 `display: none`；`.v-expansion-panel-title__icon` 亦由 `styles/main.scss` 全局补 `align-items: center`（Vuetify 未声明该属性，图标为固定尺寸无法被 stretch，会退化为顶部对齐，致 `x-small` 元信息图标与展开箭头垂直错位）。两处覆盖均用「两个类」选择器（0-2-0）以在浮层内同样命中，用法处不得覆写或重新引入。其余外观（标题 `16px 24px` / 48px、展开态 64px；内容 `8px 24px 16px` 内边距；手风琴 variant 下展开项 `margin-top: 0`）保持 Vuetify 默认，禁止在用法处覆写内边距 / 底色 / hover 遮罩。标题区存在唯一变体：`ExpansionPanelTitle` 的 `size="sm"`——收起态压到单行（最小高度取令牌 `--zk-panel-title-height-compact`，纵向内边距 4px，标题与说明并排、头像缩至 24px），只收纵向与最小高度、横向仍为 24px，以维持「标题头像左边缘 ↔ 展开后正文左边缘」的对齐；样式实现在 `styles/main.scss` 同一区块的 `.zk-expansion-title--sm`（展开态需连带 `.v-expansion-panel--active` 祖先才压得过其 `min-height: 64px`），仅供**默认收起、仅作收纳入口**的折叠块使用（`components/ai/AssistantDrawer.vue` 的思考过程——它绝大多数时候不被展开），其余面板一律保留 `md` 默认值。该思考过程的展开区（思考正文）自带限高滚动，上限取专用令牌 `--zk-reasoning-max-height`（全站长文本预览上限的 1/3，**禁止**改回 `--zk-preview-max-height`——思考是流式增量长文本，独占一屏高度会把正文挤出视口）；流式增长期间每段增量到达后由 `scrollReasoningToBottom` 把该滚动区贴到底部，使最新思考始终可见（消息区的 `scrollToBottom` 到不了它内部）。先例：`pages/[language]/profile.vue`（包裹 div 提供盒）、`components/admin/AgentParamPanel.vue`（TabView 卡片提供盒）、`components/admin/{Rego,TagEventRule}DryRunPanel.vue`（`.zk-editor` 外壳提供盒）、`components/forms/DatasourceGuidePanel.vue`（外层参考栏提供盒，根节点已去掉自身描边）。
- **对话框**：一律走 `web/src/components/base/AppDialog.vue` 骨架（紧凑工具栏「图标 + 标题 + 关闭图标按钮」+ `VDivider` + 可滚动主体 + 可选右对齐页脚）；宽度只取 `size` 四档（映射 `--zk-dialog-width-sm|md|lg|xl`），禁止自由 px。例外：全屏 + 底部过渡形态的 `NetworkStackDialog.vue` 保留原生 `VDialog`。
- **浮层 z-index**：层级只由 Vuetify overlay 栈按**打开顺序**分配（对话框、菜单、全屏层共用同一栈，后打开的更高），**禁止**在组件或样式里写死 `z-index`、也禁止用 `!important` 抬层级。对话框天然入栈；非 overlay 的全屏浮层（`RegoEditor` / `MarkdownEditor` / `AssistantMarkdown` 的全屏态）必须经 `web/src/utils/fullscreenLayer.ts` 的 `useFullscreenLayer(fullscreen)` 取层级并绑定到浮层根元素的行内样式。`tokens.scss` 只保留 `--zk-z-tooltip` 一档（CodeMirror 提示、全局提示条、构建标记）。理由：手工层级会重现「规则修改弹窗 → 样例详情 → 明文查看」这类多层嵌套中子弹窗被父弹窗遮挡的缺陷（打开更晚却层级更低）。
- **可拖拽边框**：可拖拽边框一律走 `web/src/components/base/ResizeHandle.vue`（`v-model` 尺寸 + `side` 四边 + `placement` 内 / 外 + `min` / `max`），禁止在用法处自写指针拖拽逻辑。组件贴合父容器指定边，父容器须 `position: relative`；`side` 为 `left` / `right` 调宽、`top` / `bottom` 调高；`placement` 取 `inside`（默认，命中条贴容器边框内侧，占容器内容区 8px）或 `outside`（命中条越过边框贴到容器外侧，不占内容区）——`outside` 要求该方向上的祖先**不得裁剪溢出**（如 `VNavigationDrawer` 的内容区为 `overflow-x: hidden`，在其上写 `outside` 会被整个裁掉、既看不见也点不到），故仅用于本身不裁剪、且外侧有可视空间的容器。常驻握把短条的**朝向随轴向切换**，让用户静态即可分辨能力边界——**左右边框为竖条（可拖宽，光标 `col-resize`）**、**上下边框为横条（可拖高，光标 `row-resize`）**，悬停 / 拖拽时转 `primary`；握把的尺寸与常态不透明度取令牌 `--zk-resize-grip-length` / `--zk-resize-grip-thickness` / `--zk-resize-grip-opacity`，禁止在组件外自定义握把外观。先例：`components/ai/AssistantDrawer.vue`（左缘调宽，`min` 320 / `max` 取视口与设计上限收敛值）。
- **长耗时任务对话框的关闭语义**：承载长耗时任务（检索试运行等）的对话框，运行中必须 `:persistent="running"`——点背景 / ESC 不关闭，避免等待期间误触丢失进度；X / 关闭按钮仍可主动关闭（`persistent` 只拦截点击外部与 ESC，不拦截 `v-model` 变更）。任务状态须挂页面级，关闭时**不得**中止流或清空状态：运行在后台继续，重开续看实时进度 / 结果，仅「重新运行」时清空；工具栏入口以 `ActionButton.spin`（运行中图标转 `mdi-loading` 并旋转，复用 `@mdi/font` 的 `.mdi-spin`）展示运行中指示，且必须保持可点击——**禁止**用 `VBtn` 的 `loading` 表达运行中：它会落 `.v-btn--loading{pointer-events:none}` 吞掉点击，后台运行期间将无法重开对话框。先例：`pages/[language]/ai/knowledge.vue`（检索试运行）。
- **代码编辑器**：全部 CodeMirror 编辑器共享 `.zk-editor` 外壳（主题感知 hairline 描边、`--zk-radius-sm`、统一内边距 / 最小高度 / 字号），校验失败态加 `.is-error` 修饰类；语法配色继续复用 `utils/editorHighlight.ts`。编辑器级操作按钮（全屏 / 速查等）统一置于编辑区块顶部操作区右侧，全屏按钮固定最右：进入用 `mdi-fullscreen`、退出用 `mdi-fullscreen-exit`，全屏态 `tonal`、常态 `text`，点击同一按钮切换并在切换后重测分行；全屏属查看类动作，只读 / 禁用态仍可进入，仅写入类操作（如数据源速查）随 `disabled` 禁用。先例：`components/forms/RegoEditor.vue`、`components/forms/MarkdownEditor.vue`。
- **Markdown 内容字段**：正文为 Markdown 的输入字段（知识文档正文、技能正文等）一律走 `web/src/components/forms/MarkdownEditor.vue`，禁止再用裸 `v-textarea`。组件同一外壳内提供「明文 / 预览」两个独立开关（底部工具行右侧，非三选一）：仅开明文 = 只显示 Markdown 原文（默认），仅开预览 = 只显示渲染结果，两者同时开启 = 左右分屏同时展示，`mandatory` 保证至少保留一个；原文为 CodeMirror + Markdown 语法高亮，预览复用 `AssistantMarkdown`（全站唯一 Markdown 渲染入口，含 mermaid / 代码高亮 / 外链安全规则），因此不得另建第二套渲染器；分屏时两半之间以 hairline 竖直分隔，两侧正文区同高，固定取 `--zk-editor-body-height`(240px)，超出时在各自区内纵向滚动，勿按场景自写高度；仅明文视图不挂载预览（避免对不可见内容做整篇渲染），开启预览时按需挂载；标题行操作区最右另有全屏编辑按钮（与 `RegoEditor.vue` 同约定），全屏时经 `Teleport` 到 `body` 铺满视口（避开对话框 `transform` 祖先），退出后重新测量分行。只读正文（导入原件解析结果）用 `readonly`，整字段不可改时用 `disabled`，两者都保留预览能力。编辑态内置轻量语法校验（代码围栏未闭合、链接缺少右括号 / 空地址、标题与列表标记缺空格），诊断范围由 `.zk-markdown-editor` 下的 `cm-lintRange-{error,warning}` 叠加语义底色、CodeMirror 自带波浪下划线保留；首处问题以「行号 + 原因」展示在外壳底部工具行左侧，完整文案走 `title` 悬浮提示，禁止在正文内自绘装饰层。
- **输入光标随主题联动**：凡可输入的光标（原生 caret）颜色必须与全局主题联动——**深色近白、浅色近黑**，即与正文同色（`rgb(var(--v-theme-on-surface))`），不得固定为黑白字面量。原生 Vuetify 输入族（`VTextField` / `VTextarea` / `VSelect` 等）由 `VField.css` 的 `color: rgb(var(--v-theme-on-surface))` 自动带动，无需处理，**禁止**覆盖其 `caret-color`（Vuetify 自身为 `VSelect` / `VCombobox` / `VAutocomplete` / `VOtpInput` 置 `caret-color: transparent` 以隐藏 caret、改由选中项呈现，覆盖会破坏该行为）。自定义输入组件（以 CodeMirror 编辑器为代表）必须显式遵守：CodeMirror 的 baseTheme 只在 `&light` / `&dark` 两个分支里给 caret 定色，而分支由 `EditorView.darkTheme` facet 决定——本项目只切换语法高亮、**从不设置该 facet**，于是深色主题下仍走 `&light` 分支、caret 落为黑色，在深色编辑区中不可见（即先例缺陷）。统一修正在 `styles/main.scss` 的 CodeMirror 段：用 `.cm-editor.cm-focused .cm-content { caret-color: rgb(var(--v-theme-on-surface)) }`（0-3-0，压过 baseTheme 的 0-2-0，因其样式在挂载时才注入、晚于本文件、同权重会反压）覆盖，**不加 `!important`**（`drawSelection()` 启用后 baseTheme 会以 `caret-color: transparent !important` 隐藏原生 caret，不可与之争夺）；用法处与各编辑器 `<style scoped>` **禁止**再自写 `caret-color` / `caretColor`。若将来某编辑器启用 `drawSelection()`（改为绘制光标），必须同时把绘制光标纳入同一变量——`.cm-editor.cm-focused .cm-cursor, .cm-editor.cm-focused .cm-dropCursor { border-left-color: rgb(var(--v-theme-on-surface)); }`（0-3-0，压过 baseTheme 的 `&dark .cm-cursor` 0-2-0），否则该编辑器会退回黑白 caret。先例：`components/forms/JsonEditor.vue`（用户选中的 `.json-editor-host > .cm-content`）。
- **图标按钮**：统一 `variant="text"`（`density="compact"` 由 `VBtn` 默认值提供）+ `:title`（tooltip）+ `:aria-label`。
- **图标语义**：操作类用 `mdi-*` 动词图标（`mdi-close` / `mdi-refresh` / `mdi-delete`）；状态类用「语义色 + 图标」组合（`color="success|warning|error|info"`）；禁止装饰性图标，禁止只靠颜色表达状态。
- **密码类字段的明文 / 掩码切换图标**：`append-inner-icon` 表达字段**当前状态**，而非点击后将执行的动作——已明文展示时为 `mdi-eye`，处于掩码态时为 `mdi-eye-off`。`type` 与图标必须由同一开关驱动、方向一致：`:type="revealed ? 'text' : 'password'"` 配 `:append-inner-icon="revealed ? 'mdi-eye' : 'mdi-eye-off'"`，`@click:append-inner` 翻转该开关。禁止反向映射（掩码态显示睁眼图标）。先例：`components/forms/PasswordField.vue`、`components/admin/LlmModelPanel.vue`、`pages/[language]/datasource.vue`、`pages/[language]/notification/channel.vue`。
- **组件自有内边距不外覆**：自带内边距的组件（`v-btn` / `v-chip` / `v-list-item` / `v-text-field` 等）其内部间距由组件自身拥有，用法处**禁止**用间距工具类覆盖其**纵向**内边距（`pa-*` / `py-*` / `pt-*` / `pb-*`）。理由：Vuetify 间距工具类带 `!important`、会覆盖组件内边距，而组件高度是固定值（`VBtn` 的 `--v-btn-height` 在 `density="compact"` 下仅 24px）——上下各吃 8px 后内容区只剩 8px，装不下 20px 的行盒，文字会**溢出到背景之外**。仅**横向**覆盖（`px-*`）不触发该问题，可用于有意收紧横向留白。按钮行的间距一律由容器提供：`v-card-actions` 自带 `padding: 8px` + `gap: 8px`，其余场景用容器的 `ga-*`。
- **无背景 / 无边框的独立控件必须自带对称内边距**：一个控件若视觉上既无底色也无描边、且**作为独立可点击单元与相邻控件并排**（工具条里的下拉、裸输入框等），其左右内边距必须由**控件自身**声明为对称值——不得为 0，也不得把内侧留白推给外层容器的 `padding` 或兄弟元素的 `margin` 拼凑。理由：`plain` / `underlined` 是 Vuetify 为「与周围文字齐平的内联输入」设计的变体，**有意把取值区内边距归零**（`.v-field--variant-plain.v-field { --v-field-padding-start/end: 0 }`）；而全站输入族默认登记为 `outlined`（见「输入族变体基线」）自带 16px 对称内边距，所以某一处显式改用 plain 就会成为全站唯一「内容贴死边界」的例外，无从判断留白是设计还是遗漏。再叠加 `v-select` 恒带 `append-inner` 插槽而命中的 `.v-field--appended` 6px **单侧**右内边距，还会进一步退化成左右不对称。正确做法是在该控件的 `.v-field` 上补回对称内边距（直接写 `padding-inline`，或用 `--v-field-padding-start/end` 自定义属性并抹平 append 的单侧偏移），使「外边界 → 内容 → 内部图标 → 外边界」各段间距相等。判断标准是**该控件是否作为独立单元与相邻控件并排**：是则必须自带对称内边距；反之，控件本身是**内联输入**（嵌在表格单元格 / 表单正文里、须与相邻文字左边缘齐平，如 `components/table/AdaptiveCell.vue`）时保留 0 内边距才是正确目标，不受此约束。同一容器内若有多个控件需要文字左边缘对齐（如对话框底部的正文输入框与工具条控件），对齐点 = **容器内边距 + 控件自身内边距**之和，两处必须一并核算，不能只算其中一层。先例：`components/ai/AssistantDrawer.vue` 的档位 / 审核阀门两个下拉（补 4px 对称内边距）与正文输入框（补 12px 对称内边距，与「容器 8px + 控件 4px」的控件文字左边缘对齐）。
- **列表 / 下拉选项的内聚与字号**：`v-list-item` 用作下拉选项或列表项时，图标与其相邻文本之间的间距**两侧**都由全局样式统一收紧到 8px（`--zk-space-2`）——Vuetify 在两者之间插入一个 32px 的 `.v-list-item__spacer`（前置侧为「图标 → 文本」，尾部侧为「文本 → 图标」），会把图标与文本拉散成两个互不相干的块；说明性副文本（`v-list-item-subtitle`）统一降一档为 caption（`--zk-font-size-caption`，12px）——Vuetify 默认 0.875rem（14px）与正文本同号、只靠颜色降级，在密集的选项里偏重。两处覆盖均登记在 `styles/main.scss`，用法处**禁止**就地覆写：下拉菜单挂在 `document.body` 下的 `.v-overlay-container` 里、**不在** `.v-application` 内，故不能带 `.v-application` 前缀，改用「四个类」（0-4-0）压过 Vuetify 自身的 `.v-list-item__{prepend,append} > .v-icon ~ .v-list-item__spacer`（0-3-0），才能同时命中应用内与浮层内并与注入顺序无关。先例：`components/ai/AssistantDrawer.vue` 的审核阀门下拉选项（图标 → 标题 32px → 8px）。
- **列表页骨架**：**搜索驱动列表页**（后端提供 `SearchIn` / `SearchOut` / `SearchOptionsOut` 搜索契约）必须使用 `web/src/components/table/SearchTable.vue`，禁止手写骨架；**非搜索驱动列表页**（客户端数据 / 看板类，后端无搜索契约，如 `pages/[language]/etl/{task,queue,scheduler}.vue`）**不得**强行套用 `SearchTable`，但必须逐项复用其视觉骨架：扁平卡片（`<v-card flat>`）内的「筛选行（`px-4 pt-3 pb-2` + `.zk-filter-form`）→ 操作按钮行（`px-4 pb-2 d-flex justify-end align-center ga-2` + `action-button-group` + `column-visibility-menu`）→ `<v-container fluid class="px-4 pt-0 pb-4">` 包裹的表格」；单元格一律用 `adaptive-cell`，列显示配置一律用 `useColumnVisibility`。理由：骨架一致是硬要求、组件复用是手段——当组件契约不匹配时，以「逐项复用骨架类」达成同一视觉结果，禁止各自发明间距与结构。
- **全屏居中页骨架**：认证页（登录 / 忘记密码 / 重置密码 / 重置成功）、错误页（401 / 404）与功能不可用说明页（`pages/[language]/feature-unavailable.vue`）必须走 `web/src/layouts/CentralLayout.vue`，不得自建居中容器；尺寸与滚动由骨架的 `.zk-centered-layout` / `.zk-centered-surface` 外壳类统一承载——宽度固定 `--zk-centered-surface-width`(420px)、不随视口放大，高度上限取 `v-main` 的可视高度、超出由表面内部滚动（页面整体不滚动）。页面只提供内容，**禁止**在页面内声明居中、宽度或高度。
- **步骤条**：需要分步呈现的流程（如 AI 助手问卷面板的多题作答、工具调用审批的逐项确认）一律走 `VStepper`（`v-stepper` + `v-stepper-header` / `v-stepper-item` + `v-stepper-window` / `v-stepper-window-item`），不另手写步骤指示器；嵌在紧凑面板内时挂 `.zk-compact-stepper`，其尺度收敛登记在 `styles/main.scss` 的同一区块——**头部并入面板标题行**（与标题同处一个 flex 行内，占满标题右侧剩余宽度、徽标右对齐、徽标间隔 8px，步骤项内边距归零，高度由标题行的内边距提供；步骤条因此不独占一条横向带），另含头部阴影清零、步骤间连线收成 8px 定宽短段（Vuetify 默认 `flex: 1 1 100%` + 负外边距，会吃掉徽标的自适应左边距并压到徽标上）、徽标右外边距归零且 hover / focus 叠色层随徽标成圆（无 `title` 时该 8px 间隔会变成按钮盒内的死区，叠色层铺满按钮盒就会向右多出一截、看着不对称）、窗口承载滚动与高度上限（审批面板例外：挂 `.zk-compact-stepper--inner-scroll`，滚动落在参数 / 结果 JSON 块自身，窗口不再整体滚动）、步骤徽标不着底色（当前项改用主色文字、完成项显对勾，点击切换不出现整块跳色），用法处**禁止**再就地覆写。步骤条**必须可点击**（`v-stepper` 上传 `editable`，否则步骤按钮渲染为 `disabled`、点击不会选中）——「上一题 / 下一题」按钮只是同一动作的另一入口；徽标内容由 `#icon` 插槽自绘并只呈序号（`editable` 会把当前题徽标换成编辑铅笔，序号比「可编辑」更该被看到）。步骤条仅在步骤多于一项时呈现，单项隐藏（无进度可言）。先例：`components/ai/AskUserQuestionnaire.vue`、`components/ai/AssistantApprovalSteps.vue`。

正例：

```vue
<app-dialog
  v-model="visible"
  size="md"
  :title="$t('...')"
  icon="mdi-pencil"
  persistent
>
  <v-text-field v-model="name" :label="$t('...')" />
  <template #footer>
    <v-btn variant="text" @click="visible = false">{{ $t("action.cancel") }}</v-btn>
    <v-btn color="primary" @click="submit">{{ $t("action.confirm") }}</v-btn>
  </template>
</app-dialog>
```

反例：

```vue
<!-- 反例：自建对话框骨架（标题栏 / 宽度 / 圆角都会与全站分裂） -->
<v-dialog v-model="visible" max-width="760" persistent>
  <v-card>
    <v-card-title class="text-h6 font-weight-600">编辑</v-card-title>
    <v-card-text>...</v-card-text>
  </v-card>
</v-dialog>

<!-- 反例：重复声明 VTextField 已由 defaults 覆盖的属性 -->
<v-text-field v-model="name" variant="outlined" density="compact" />
```

**组件默认值清单**（`plugins/vuetify.ts` 的 `defaults` 对象逐项对应；用法处禁止重复声明）：

| 组件                                                                                                              | 默认值                                                   | 约定                                                           |
| ----------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------- | -------------------------------------------------------------- |
| `VField` / `VTextField` / `VSelect` / `VAutocomplete` / `VCombobox` / `VTextarea` / `VNumberInput` / `VFileInput` | `variant: "outlined"`, `density: "compact"`              | 输入族统一 outlined + compact                                  |
| `VSwitch`                                                                                                         | `size: "small"`, `inset: true`                           | 开关统一 small 内嵌轨道形态                                    |
| `VDataTable` / `VDataTableServer`                                                                                 | `density: "compact"`                                     | 表格恒为紧凑                                                   |
| `VDialog`                                                                                                         | `rounded: "lg"`, `maxWidth: "var(--zk-dialog-width-md)"` | 12px 圆角，默认 `md` 宽度档                                    |
| `VCard`                                                                                                           | `elevation: 0`                                           | 扁平 + hairline 描边的表面                                     |
| `VToolbar`                                                                                                        | `density: "compact"`, `elevation: 0`                     | 工具栏紧凑且扁平                                               |
| `VAppBar`                                                                                                         | `elevation: 0`                                           | AppBar 扁平（分隔线来自 `.zk-hairline-bottom`）                |
| `VBtn`                                                                                                            | `density: "compact"`                                     | 按钮紧凑（`variant="text"` 由用法处声明，用于图标 / 三级操作） |
| `VChip`                                                                                                           | `size: "small"`, `variant: "tonal"`                      | chip 共享同一 small tonal 基线                                 |
| `VList` / `VListItem`                                                                                             | `density: "compact"`                                     | 导航列表紧凑                                                   |
| `VExpansionPanels`                                                                                                | `variant: "accordion"`, `density: "compact"`             | 展开面板恒为手风琴式且紧凑                                     |
| `VTabs`                                                                                                           | `density: "compact"`                                     | 标签栏紧凑                                                     |
| `VAlert`                                                                                                          | `variant: "tonal"`, `density: "compact"`                 | 提示为紧凑 tonal，禁止高饱和色块                               |
| `VSnackbar`                                                                                                       | `location: "top"`                                        | 提示条出现在顶部                                               |
| `VMenu`                                                                                                           | `rounded: "md"`                                          | 菜单与对话框同族圆角（6px）                                    |

附加规则：

- **卡片**：1px 半透明描边由 `main.scss` 全局提供，禁止再叠加第二条边框或阴影。
- **按钮**：图标 / 三级操作默认 `variant="text"`；主操作使用 outlined 或填充（默认）；导航中选中 / 激活的列表项用 `tonal`。
- **语义色**：`success` / `warning` / `error` / `info` 只表达**状态**（通知、状态标记、校验、健康度）；`primary` 表达**动作与选中**（按钮、导航激活项、链接、focus、行 hover）。禁止用语义色装饰非状态 UI，也禁止用语义色表达主操作。
- **文本色**：默认继承（`on-background` / `on-surface`），次级 / 说明用 `on-surface-variant`；禁止自选灰度。

**`AppDialog` 骨架**：`web/src/components/base/AppDialog.vue` = `VDialog` + `VCard` + 紧凑工具栏（图标 + 标题 + 关闭图标按钮）+ `VDivider` + 可滚动 `VCardText` + 可选右对齐页脚；组件自身无 `<style>` 块。

| Prop         | 类型                           | 默认        | 含义                                                                                                                                                                              |
| ------------ | ------------------------------ | ----------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `modelValue` | `boolean`                      | —（必填）   | 打开状态（`v-model`）                                                                                                                                                             |
| `title`      | `string`                       | —（必填）   | 工具栏标题                                                                                                                                                                        |
| `subtitle`   | `string`                       | `undefined` | 可选次级标题，紧随主标题（`.zk-section-subtitle`：同字号、降字重、`on-surface-variant`）。承载「视图名 + 实体名」这类双标题场景，实体名过长时随标题行整体截断，主标题始终完整可读 |
| `icon`       | `string`                       | `undefined` | 可选前置 `mdi-*` 图标                                                                                                                                                             |
| `size`       | `"sm" \| "md" \| "lg" \| "xl"` | `"md"`      | 宽度档                                                                                                                                                                            |
| `persistent` | `boolean`                      | `false`     | 点击遮罩 / ESC 不关闭                                                                                                                                                             |
| `scrollable` | `boolean`                      | `true`      | 主体独立滚动，标题栏与页脚固定                                                                                                                                                    |
| `loading`    | `boolean`                      | `false`     | 标题旁的进度指示                                                                                                                                                                  |

插槽：`default`（主体）、`footer`（操作行）、`header-append`（工具栏追加内容，位于 loading 指示器之前）。

宽度档——组件把 `size` 映射为同名令牌，页面永不书写 `max-width`：

| `size` | 令牌                   | 值     |
| ------ | ---------------------- | ------ |
| `sm`   | `--zk-dialog-width-sm` | 560px  |
| `md`   | `--zk-dialog-width-md` | 760px  |
| `lg`   | `--zk-dialog-width-lg` | 900px  |
| `xl`   | `--zk-dialog-width-xl` | 1100px |

**发起后端请求的按钮统一走 `v-request`**：主流程按钮（登录、各 CRUD 提交、批量动作、确认框确认）一律 `v-request="handler"`，禁止裸 `@click`；纯导航 / 纯前端按钮不得加。指令接管点击：pending 期禁用并注入 `.zk-request-loading` spinner，`finally` 复位；只管理 DOM 层、不吞 handler 错误；handler 必须返回 Promise（同步逻辑包 `async`）。全局注册于 `plugins/index.ts`，实现见 `web/src/directives/request.ts`。

**一对多编辑统一复用 `InnerEditTable`**：用户权限组、通知目标、用户组策略等一对多编辑一律用 `web/src/components/table/InnerEditTable.vue`，禁止另建同类组件。候选条目由组件统一渲染为紧凑 `v-list-item`，经 `item-title` / `item-subtitle` / `item-append` 插槽定制；已选判定用 `isBound`（按键 `itemKeyField`）；字段名定制走 `itemKeyField` / `subtitleField` prop，不得改组件骨架或回退大卡片。

### 视觉层级与文本规范（Visual Hierarchy & Text）

**优先用视觉结构表达功能划分，而不是写说明文本**：区块靠「标题 + 分隔/边界 + 间距」表达层级，提示收敛为 icon / tooltip。

文本颜色只允许取自 Vuetify 主题 tokens（`web/src/plugins/vuetify.ts` 的 `--v-theme-*` 或对应 `text-*` 工具类）。按文字角色选用「字号 + 颜色」组合，确保 light/dark 双主题下对比达标。

| 角色 Role                        | 字号 Size                          | 颜色 Color                | 字重            | 典型场景                                           |
| -------------------------------- | ---------------------------------- | ------------------------- | --------------- | -------------------------------------------------- |
| 页面/区块标题                    | `.zk-section-title`（subtitle 16px） | `text-on-surface`         | 600             | 卡片/区块标题、对话框标题                          |
| 正文 / 单元格 / 字段值           | 默认 body（0.875rem/14px）         | `text-on-surface`         | 400             | 表格单元格、长文本                                 |
| 表单字段标签（field label）      | 默认 body（0.875rem/14px）         | `text-on-surface`         | 500             | `v-text-field` / `v-select` 的 label               |
| 表头 / 列名                      | `text-caption`（0.75rem）          | `text-on-surface-variant` | 600 + uppercase | `.v-data-table th`                                 |
| 次要说明 / 表单提示（hint/描述） | `text-caption`（0.75rem）          | `text-on-surface-variant` | 400             | 表单 helper 提示、区块说明（如 SchemaEditor 提示） |
| 弱化辅助文本（时间戳、副标题）   | `text-caption`（0.75rem）          | `text-on-surface-variant` | 400             | 时间戳、元信息、面包屑                             |
| 极次要技术标识（非交互）         | `.zk-text-micro`（0.6875rem/11px） | `text-on-surface-variant` | 400             | 树行右侧 API 路径等                                |
| 禁用态                           | 继承                               | Vuetify disabled 态       | —               | disabled 控件文字                                  |

上表各角色的字号、字重与颜色档位即`agent-docs/frontend-design.md`「字号与排版」`agent-docs/frontend-design.md`「色板与主题」两节定义的令牌，不再重复列举。

硬性规则：

- 主文本一律 `text-on-surface`，次要/说明/提示一律 `text-on-surface-variant`；不要自定义灰度或任意 hex。
- 说明/提示类文本**必须**缩到 `text-caption`（12px）以与字段名（14px）形成字号区分，而不是和字段名同样字号。
- 不要用 `text-medium-emphasis` / `text-low-emphasis` 表达「次要」——统一改用 `text-on-surface-variant`（固定透明度弱化会与背景色叠算，对比不足）。
- 表头样式由 `styles/main.scss` 的 `.v-data-table th` 统一实现（见`agent-docs/frontend-design.md`「字号与排版」），页面不得重复声明。
- 表格行操作列（`__actions`）专用于摆放行级按钮，其表头与单元格一律水平居中并固定置尾；该约定由 `utils/column.ts` 的 `useColumnVisibility` 统一覆写，页面与表格不得就地声明该列的 `align` / `fixed`。
- **列表启用态一律用行内开关**：列表页 / 面板的行级「启用 / 禁用 / 启停」不使用操作列（`__actions`）菜单，一律在对应状态列内用 `EnabledSwitchCell`（`components/table/EnabledSwitchCell.vue`）就地开关——即时调用后端接口、乐观更新、按行 pending、失败回退；布尔字段用 `v-model` 绑定行字段，非布尔状态（枚举 / 布尔派生）用 `:model-value` + `@update:model-value` 映射。批量启停仍保留在批量操作中。

**icon**：可点击项一律带图标；状态一律「图标 + 语义色」，不只靠颜色。语义色（`success` / `warning` / `error` / `info`）只表达状态，`primary` 只表达动作与选中。

**边界包含关系**：用「外层容器 → 内层分组 → 条目」的描边 / 表面层级表达归属；分隔一律用 hairline（令牌见`agent-docs/frontend-design.md`「色板与主题」），不叠加双重边框或阴影。

**间距分组**：用 4px 栅格间距表达分组——组间 ≥ `--zk-space-4`（16px），组内 ≤ `--zk-space-2`（8px），不用空行文字解释。

**说明文本收敛**：字段 / 按钮用途优先靠 `label` + `icon` + `:title` tooltip 传达；`hint` 只保留**不可推断**的约束（格式、范围、副作用），且必须用 `.zk-hint`（或 `text-caption` + `text-on-surface-variant`）；**禁止**用段落解释界面如何操作（如「请先点击右侧按钮…」）。

反例（用说明文本解释界面操作）：

```vue
<!-- 反例：这段文字解释的是「怎么点」，用户看一眼界面就知道 -->
<span class="text-caption text-on-surface-variant">
  请先点击右上角「新建」按钮创建知识库，创建后即可在左侧列表选择
</span>
```

正例（靠标题 + 分隔 + 间距分层，hint 只留不可推断的约束）：

```vue
<section class="d-flex flex-column ga-4">
  <h2 class="zk-section-title">{{ $t("...") }}</h2>
  <div class="zk-hairline-top pt-4 d-flex flex-column ga-2">
    <v-text-field v-model="cron" :label="$t('...')" :hint="$t('...')" persistent-hint />
  </div>
</section>
```

### 就地样式禁令（No In-place Styling）

五条禁令：

1. **禁止**内联 `style="..."` / `:style="..."`：改用类；仅当值必须运行时计算（数据驱动的尺寸/偏移/图表尺寸）时允许，且必须附理由注释。
   - 反例：`<div style="max-width: 1440px">` → 正例：`<v-container class="zk-page-container">`
2. **禁止**硬编码颜色：hex、`rgb()/rgba()` 字面量、`grey-*`、未在主题注册的色名。
   - 反例：`color: #4B5563;` → 正例：`class="text-on-surface-variant"` 或 `color: rgb(var(--v-theme-on-surface-variant));`
3. **禁止**令牌外数值：字号、圆角、阴影、控件高度、对话框宽度一律取令牌。
   - 反例：`font-size: 13px; border-radius: 8px;` → 正例：`font-size: var(--zk-font-size-body); border-radius: var(--zk-radius-md);`
4. **禁止**在 `.vue` 中声明 `border` / `background-color` / `color` / `font-size` / `border-radius` / `box-shadow`：一律改用主题类、`.zk-*` 外壳类或全局规则。
   - 反例：`<style scoped>.box { border: 1px solid …; background-color: …; }</style>` → 正例：容器直接引用 `.zk-panel`，scoped 块只保留布局。
5. **禁止**重复声明 `plugins/vuetify.ts` 的 `defaults` 已覆盖的属性（`variant` / `density` / `rounded` / `elevation` / `maxWidth` / `size` / `inset`）；完整属性清单以「组件与变体约定 · 组件默认值清单」为准。
   - 反例：`<v-select v-model="x" variant="outlined" density="compact" />` → 正例：`<v-select v-model="x" />`

`<style scoped>` 目标：每个 `.vue` 的样式块**只保留布局定位**（flex / grid / 尺寸约束 / 溢出 / 定位），其余一律抽到外壳层（`styles/main.scss`）或改用主题类。兜底校验：`web/stylelint.config.js` 对 `src/{components,pages}/**/*.vue` 叠加窄覆盖（见下条「Stylelint 覆盖范围」），令牌层与外壳层（`src/styles/**`）豁免。

**Stylelint 覆盖范围**（`web/stylelint.config.js` 的 `COMPONENT_STYLE_RULES`，只对 `src/components/**/*.vue` 与 `src/pages/**/*.vue` 生效）：在「禁止颜色字面量」之上再禁四类最常被就地书写的视觉声明——

| 禁用项 | 说明 |
| --- | --- |
| `border` | 禁简写，仅放行零值重置 `border: 0`（重置 Vuetify / md-editor 等第三方默认描边只能写简写零值，此时不存在视觉选择） |
| `border-radius` | 圆角统一取 `--zk-radius-*`，由外壳类提供 |
| `background-color` | 底色走主题类（`bg-*`）或外壳类，便于主题切换 |
| `box-shadow` | 阴影统一取 `--zk-shadow-*`，由外壳类提供 |
| `transition` | 只禁 `transition: all`，必须显式列出属性 |

**Vuetify 覆盖速查**：写在 `web/src/styles/main.scss` 顶部（`Vuetify 覆盖速查` 注释块），判据只有一条——目标节点**是否渲染在 `v-overlay` 内**：应用内覆盖带 `.v-application` 前缀（与 `vite-plugin-vuetify` 延迟注入的组件样式同权重，靠更晚的注入顺序取胜）；浮层内覆盖**不带前缀**、改用精确权重选择器；同一规则要同时命中两处时改用「两个类」（0-2-0 及以上）的类名权重，与注入顺序无关。

**已注册例外**（仅限以下情形，其余一律违规）：

- **11 处内联 style，全部为运行期计算值**，按文件枚举（每处均带 `内联 style：运行期计算值（…）` 注解说明取值来源）：
  - 图表尺寸 props（5 处）——`charts/LineChart.vue` / `charts/PieChart.vue` / `charts/BarsChart.vue` 的 `:style="{ height, width }"`（尺寸来自公开 props，默认 400px / 100%）；`charts/HeatmapChart.vue` 由行列数与单元格边长算出尺寸以保证热力单元为正方形；`charts/WordCloudChart.vue` 高度来自 props、宽度固定占满容器
  - 编辑器最小高度（1 处）——`forms/CodeMirrorField.vue` 的 `:style="{ minHeight }"` 绑定公开 `minHeight` prop（三个 CodeMirror 编辑器的 minHeight 已下沉到该共用组件）
  - 全屏浮层层级（3 处）——`forms/RegoEditor.vue` / `forms/MarkdownEditor.vue` / `ai/AssistantMarkdown.vue`，层级经 `utils/fullscreenLayer.ts` 的 `useFullscreenLayer(fullscreen)` 在运行期取得，禁止写死 `z-index`
  - API 树行缩进（1 处）——`traffic/ApiTreeNode.vue` 的 `rowStyle`：左右留白由缩进深度决定
  - 直达底部按钮位置（1 处）——`base/ScrollToBottomFab.vue` 的 `positionStyle`：拖拽位置来自运行期状态并持久化到 `localStorage`
  - 判定方式：例外不是靠清单记忆，而是「注解 + 校验」——`:style` 绑定必须带统一前缀的注解，由 `pnpm conventions`（`web/scripts/check-conventions.mjs`）比对，新增或删除例外时注解与本节同时更新
- **编辑器语法配色** —— `utils/editorHighlight.ts` 是唯一的语法色字面量来源，全部 CodeMirror 编辑器消费它
- **样式层字面量** —— `web/src/styles/**/*.{css,scss}` 对 Stylelint 颜色规则豁免（令牌层正是定义令牌的地方）；`main.scss` 中每一处颜色声明都走主题变量（`rgb(var(--v-theme-*))`），包括 `html` 的 overscroll 底色：Vuetify 在 `:root` 上发布当前主题变量，`html` 可解析，overscroll 颜色随双主题同步

### 布局约定（Layout）

- **页面布局根**：布局是页面模板的一部分（`setupLayouts(routes)` 没有兜底 `default.vue` 可套），因此**每个页面模板必须含 `<main-layout>` / `<central-layout>` / `<v-layout>` 之一**。漏写不会报错——页面仍能访问，只是丢掉 AppBar 与侧边栏，构建期与运行期都没有信号，只能靠人眼发现。豁免只给**重定向中转页**（只做 `router.replace`、不渲染页面内容，如通配兜底页 `pages/[...path].vue` 与分组入口页 `pages/[language]/feedback-loop/index.vue`），豁免在检查脚本中逐文件登记并注明理由，**不得按目录级别放宽**。校验由 `pnpm conventions`（`web/scripts/check-conventions.mjs`）承担。
- **导航抽屉**（`MainLayout.vue`）：常驻抽屉 `width="220"`，开启 `rail` + `expand-on-hover`——收起为 56px rail，悬停展开。抽屉底部 `#append` 槽提供固定按钮（纯图标 `v-btn`、`variant="text"`、居中），让用户常驻展开（`expand-on-hover` 由「未固定」且「悬停展开已交还」共同决定，见下），偏好持久化到 `localStorage`（`localManager.getNavPinned` / `setNavPinned`）。父级项作为分组标题（`color="primary"`）并遵循**手风琴行为**（`v-list-group` + `open-strategy="single"` + `v-model:opened`）：默认只展开当前路由所在分组，点击其他分组会收起上一个，点击已展开分组则收起它；展开状态用 Vuetify chevron 指示，展开 / 收起的高度过渡加速到 `0.15s`（见 `MainLayout.vue` 的 `:deep(.v-list-group__items)` 覆写）。rail 模式下全部分组收起，以免在 56px 宽度内溢出；悬停 rail 时重新展开当前路由所在分组。子项缩进 16px（`margin-left: 16px`，`variant="tonal"`）。抽屉与内容区之间由 `.zk-hairline-right` 外壳类分隔。**功能开关只标注可用性、不参与过滤**：功能关闭的子项仍展示，以不可用态呈现（标题 `text-on-surface-variant` 置灰 + 锁定标识，见「功能开关与不可用态 · 导航标识徽章」），点击进入页面后由路由守卫统一引导到「功能不可用」说明页。一级分组标题行同样带标识：全部子项不可用时跟随展示锁定标识，全部子项受租户影响时跟随展示租户标识（两者同时命中时锁定优先）。**rail 收起态仅展示图标**：由 `main.scss` 统一覆写（同一处选集覆盖「不悬停展开」与「悬停展开但未悬停」两个分支），隐藏 `.v-list-item__content` 与整块 `.v-list-item__append`，只保留 `#prepend` 图标——Vuetify 原生 rail 只把 `.v-list-item__content` 的 `min-width` 归零，56px 内标题仍被挤成 0 宽并露出半个首字，同时 `#append` 的标识与展开箭头继续占宽溢出裁切；抽屉展开（悬停展开中 / pin 固定）时规则不命中，标题、标识与展开箭头自动恢复。页面与组件不得就此另行就地覆写。**取消固定需与 hover 展开交接**：Vuetify 在 `rail && expandOnHover` 时把布局让位量恒定为 56px，而元素渲染宽度在悬停时仍是 220px；点击 pin 取消固定的瞬间指针本就悬停在抽屉内（`isHovering` 只由 mouseenter/mouseleave 驱动、与 `expandOnHover` 无关），于是布局已收窄 56px 而抽屉仍渲染 220px，会盖住刚展开的主体。故 `MainLayout.vue` 在「取消固定且指针仍在抽屉内」时先暂停 `expand-on-hover`（`hoverExpandEnabled`），让抽屉与布局同步收窄，待指针离开抽屉后再交还；不得退化为在抽屉内改回 `rail` 之外的其他收窄方式。
- **内容区**：`<v-main class="d-flex mb-6">` 包裹 `<v-container class="px-4 px-md-6 pt-0 pb-4 pb-md-6 zk-page-container">`。`.zk-page-container` 把内容上限压在 **`--zk-container-max-width`（1440px）** 并水平居中；页面内容放在 `rounded="lg"` 的 `v-sheet` 中（12px，与全局 `.v-card` 圆角对齐，避免圆角卡片嵌在直角容器里留下月牙形空底）。**容器显式 `pt-0`**：Vuetify `.v-container` 默认带 16px 全向内边距，不清零顶部会让面包屑上距被顶到 24px、下距仅 8px 而显得偏低；清零后该顶隙完全由容器首个元素（面包屑 `.zk-breadcrumbs`）的上下对称 `padding-block` 承担，使面包屑垂直居中于 AppBar 与内容表面之间、带高与内容区左侧的对齐留白同值 40px（容器 `px-md-6` 24px + 卡片 `px-4` 16px，即行高 16px + `padding-block` 各 12px）、不再单独占据一整行——页面不得给面包屑追加 `mb-*`（会重新把内容表面推下去一行）。页面不得自行内联 `max-width`，也不得改动容器内边距。认证页、错误页与功能不可用说明页改用 `CentralLayout`（见「组件与变体约定 · 全屏居中页骨架」）。
- **AppBar**（`AppHeader.vue`）：扁平（`elevation="0"`），与页面内容之间由 `.zk-hairline-bottom` 外壳类分隔。工具栏按钮用 `variant="text"`。**两侧按钮簇由容器统一间距**：`.v-toolbar__prepend` 与 `.v-toolbar__append` 内的按钮间隔统一为 `--zk-space-3`（12px），由 `main.scss` 对 `.v-application .v-app-bar` 下的这两个容器声明 `gap` 实现——Vuetify 的这两个簇虽是 flex 容器但未设 `gap`，簇内按钮之间没有任何默认间距（默认外边距只作用于 `.v-toolbar__content > .v-btn:first-child / :last-child`）；若各按钮自行声明 `mr-*` 撑开，末尾按钮会缺外边距、左侧 logo 与租户切换按钮贴合，故顶栏按钮一律不得自行声明 `mr-*` / `ml-*` 来调间距，新增控件直接受益于容器 `gap`。
- **数据表页脚**：每页数目下拉（`.v-data-table-footer__items-per-page .v-select`）比常规紧凑控件再压一档，高度统一为 `--zk-control-height-dense`（32px）——由 `main.scss` 覆写 `--v-input-control-height`，SearchTable / 原生 `v-data-table` / InnerEditTable 共用；页面与组件不得就地调整该控件高度。
- **列表租户列默认隐藏**：列表数据已按当前租户隔离时，`tenant` 列默认隐藏（表头 `defaultVisible: false`），用户仍可在列设置中手动开启；跨租户的系统级列表（如系统状态）保留该列。
- **全局 focus**：`:focus-visible` 渲染 2px `primary` 描边 + 2px offset（`main.scss`），禁止抑制或替换。
- **表单 / 列表页组装顺序**：每个列表页依次由 `TabView`（标签栏）→ 筛选行 → `ActionButtonGroup` → `SearchTable` 组成：
  - 标签栏独占页面 sheet 顶部一行。
  - 单条件简单筛选（单个 `v-select` / 日期字段）置于同一行左侧；多条件复杂筛选（表达式 / 条件 chip，如 `ExpressionField`）独占一行。
  - 操作按钮组（`ActionButtonGroup`）位于筛选行右侧，默认纯图标：`variant="text"` 使描边与 sheet / card 表面一致，按钮名经 `:title` tooltip 悬停展示。`collapsible` 且收起时，常驻的刷新 / 新建按钮保持可见，次要按钮收到 chevron 之后。

### 功能开关与不可用态（Feature Flags & Unavailable State）

**核心原则：功能未开通时，相关入口不隐藏，而是「展示但不可用」，并把用户引导到开通入口。**

- **单一数据来源**：功能可用性与「不可用原因」一律由后端 `features` 接口（`internal/domain/features` → `POST /api/v1/features/list`）下发，原因按请求语言本地化。前端只保留功能键常量（`stores/features.ts` 的 `FEATURE_*`）用于引用，**禁止**在前端自行推断可用性或自造原因文案。`stores/features.ts` 是前端唯一访问点，按语言缓存（`loadedLang`），语言切换自动重载；拉取失败时清空缓存并置 `loadFailed`（表达「状态未知」，语义与用法见 `agent-docs/frontend-core.md`「features store 的加载态（loadFailed）」），不标记已加载，下次导航自动重试。
- **侧边栏入口不隐藏**：`navigation.ts` 上声明了 `feature` 的导航分组 / 子项，在功能关闭时**禁止**从侧边栏过滤掉，必须以不可用态展示：
  - 标题用次级文本色（`text-on-surface-variant`）置灰；
  - 追加**锁定标识**（见下条「导航标识徽章」）；
  - 子项的功能键为「子项自身 `feature` 优先，否则继承所属分组」，见 `MainLayout.vue` 的 `childFeature`。
  - `loadFailed`（状态未知）时**既不置灰也不挂锁定标识**：把服务故障画成「未开通」会让用户去重复配置。
- **导航标识徽章**（`components/base/NavBadge.vue`）：侧边栏的「锁定」与「租户」两类标识是**同一组件族的两个变体**，父级与子级共用同一组件、同一套解析规则，禁止就地各写一套图标 + tooltip：
  - 标识种类由 `navigation.ts` 的 `navBadgeOf(unavailable, tenantScoped)` 统一解析：**锁定优先于租户**——页面既然已经不可用，再说明它是否随租户变化已无意义，故两者同时命中时只返回 `lock`；父级与子级共用该函数，保证同类标识语义处处一致。
  - `lock`：`mdi-lock-outline` + `color="warning"`（不可用是**状态**，用语义色）；tooltip 取 `navbar.featureUnavailable`。
  - `tenant`：`mdi-alpha-n-box-outline` + `color="primary"`（租户是**归属**而非状态，禁止用语义色表达）；tooltip 取 `navbar.tenantScoped`。
  - **tooltip 文案只表达「标识是什么」且必须单行**：受左侧可用宽度预算（约 6~7 个汉字）限制，文案须短（`navbar.featureUnavailable` / `navbar.tenantScoped` 两个键，中英同步精简），字数超出时**优先精简文案**而非放宽宽度。**禁止**把后端下发的具体不可用原因塞进 tooltip：技术细节长且随实现变化，必然折行或被翻到右侧（该原因只由说明页承载）。
  - **子级标识**：命中条件由子项自身决定（见上条的功能键继承规则）。
  - **父级标识**：**仅在全部子项命中同一语义时**才跟随展示——部分子项不可用、或部分子项与租户无关时，父级标识会以偏概全，故不展示；判定基于该分组当前可见（已按权限过滤）的子项，即用户实际看到的子项。
  - 无标识时**不提供** `#append` 插槽（用 `v-if` 控制），避免空容器参与布局。
  - **tooltip 一律朝左展开，且必须用 `max-width` 属性限制宽度**：这不是装饰而是行为约束——Vuetify 的位置策略（`connectedLocationStrategy`）在首选方向放不下时会**自动翻到对侧**，而标识紧贴抽屉右侧、左侧可用空间只有约 133px，宽度超过该值的 tooltip 会被翻到右侧，造成同类标识方向不一致。该宽度只能用 Vuetify 的 `max-width` 属性（`makeDimensionProps` 会把它作为**行内样式**写到 `.v-overlay__content`），**不能**用 CSS 类覆盖；新增/改动这类 tooltip 文案时禁止移除该限制。
  - 父级标识复用分组标题行的 `#append` 插槽，而该插槽会接管 Vuetify 默认注入的展开箭头，故必须在同一插槽内保留一个**不指定 `icon`** 的 `v-icon` 以继承父级 `VListGroup` 经 defaults 注入的 `appendIcon`：否则展开箭头消失，或被迫重复声明箭头图标及其展开态映射（先例见 `MainLayout.vue` 的父级 `#append`）。
- **入口隐藏的两类例外**（除此之外一律「展示但不可用」）：
  - **抽屉 / 浮层类能力入口可以隐藏**：这类入口打开的是抽屉或浮层、没有可跳转的说明页，置灰留在原地也没有目的地（先例：`AppHeader.vue` 的顶栏 AI 助手入口按 `v-show="aiAssistantAvailable"` 隐藏，因为助手是抽屉）。**隐藏后必须在打开路径上提供原因与开通引导**——现状由抽屉内的 `v-alert` 承载不可用原因与开通入口；不满足这一点就退回「展示但不可用」。
  - **没有对应页面、无法跳转的非导航入口**：如登录页「忘记密码」链接，仍按功能开关隐藏——展示置灰却无处可去没有意义。
- **页面级引导统一走路由守卫 + 独立说明页**，禁止各功能页各自处理不可用态：
  - 路由 → 功能的映射由 `navigation.ts` 的 `featureOfRoute` 推导（子项 `feature` 优先，否则继承分组；未登记在导航中的路由返回 `undefined`），只维护一份声明；
  - `router/index.ts` 的守卫对 `requiresAuth` 路由校验：命中关闭功能时先 `load(true)` **强制刷新一次**功能开关再重定向到 `Feature Unavailable`。理由：前端没有「配置变更推送」通道，用户刚在开通页完成开通后若直接返回，缓存中的旧可用性会把自己再次拦回说明页；
  - 刷新后仍 `loadFailed`（状态未知）时**放行**，不重定向到说明页：把服务抖动说成「功能未开通」会误导用户去重复配置，此时失败由后端接口在页面内报错呈现；
  - 说明页 `pages/[language]/feature-unavailable.vue` 走 `CentralLayout` + `v-empty-state`（`mdi-lock-outline` + `color="warning"`），功能键经 query 传入。其文案与引导全部取自单一来源：功能展示名取导航分组标题，开通入口取分组 `activationRoute` 声明的路由名（标题与所需权限经 `navChildByRoute` 复用导航中既有子项），**禁止**在本页二次声明功能名或权限字面量；
  - 该页同时承载「状态未知」：`loadFailed` 时改展示失败文案（`page.featureUnavailable.loadFailed`）并提供**重试按钮**（再 `load(true)`，在途时禁用防重复点击），开通引导此时不展示——拿不到状态就不该断言「未开通」；
  - 用户具备开通入口所需权限时展示「前往 {page} 开通」主按钮；不具备时改提示联系管理员，**禁止**引导其前往无权访问的页面；
  - 说明页是死胡同页面，必须同时提供「返回上一级」退出入口（`action.backPrevious`）：优先 `router.back()` 回到进入本页前的页面，直接用 URL 打开本页无历史可回退时退化为首页，避免按钮无响应或把用户带出应用。**为此守卫的该次重定向必须用 `router.push` 而非 `router.replace`**：守卫先于 `finalizeNavigation` 执行，被拦截的导航尚未写入历史，`replace` 顶掉的是用户当前所在页面的条目，说明页会变成「无上一级」的死胡同（用户点按钮或浏览器后退都只能越过该页）。
- **该约束只覆盖侧边栏导航入口**：首页快速开始选择器（`pages/[language]/index.vue`）仍按功能开关过滤链接卡片；其卡片本身不带可用性标识，点击后同样由路由守卫引导到说明页。
- **新增一项功能开关时必须同时**：后端在 `internal/domain/features` 注册，并在不可用原因可解释时下发 `reason`（依赖方实现 `Reasoned` 可选接口，见 `internal/domain/ai/runtime.go`）；前端在 `navigation.ts` 的对应分组 / 子项上声明 `feature`，有页面级开通入口时声明 `activationRoute`。
- **平台级入口按租户隐藏（与功能开关相反）**：`navigation.ts` 上声明 `systemOnly` 的子项只在当前租户为系统租户（`stores/local.ts` 的 `SYSTEM_TENANT`，与后端 `base.SystemTenant` 一致）时展示与可访问。原因：内置系统用户组（superuser / admin / platform-ops）的 p 行物化在 `nsp="*"`，持有系统角色的成员在任意租户下权限判定均通过，仅靠 `perm` 无法区分租户；而平台级资源（租户清单、LLM 配置、系统状态、配置同步）在普通租户下数据不可用，入口必须隐藏而非置灰。侧边栏、首页快速开始、路由守卫与功能开通入口统一经 `navChildAllowed(child, can, tenant)` 判定，禁止在调用处各自比较租户名。

### 图表（Charts）

所有 ECharts 实例必须由 `web/src/utils/chartTheme.ts` 的主题辅助函数驱动，以跟随当前亮 / 暗 Vuetify 主题。

- `useChartTheme()` —— 响应式，返回随亮暗切换同步的 `ComputedRef<ChartTheme>`；在组件内配合 `computed` 生成图表 option。
- `withChartTheme(option, theme)` —— 纯合并：把主题默认值并入 ECharts option。页面显式值优先（深合并，数组替换）；`grid` 刻意留给页面默认值。

```ts
const chartTheme = useChartTheme();
const option = computed(() =>
  withChartTheme({/* 页面专属 series、xAxis、yAxis 等 */}, chartTheme.value),
);
```

**调色板**：系列色按固定顺序构建 —— `primary → secondary → success → warning → error → info`（去重），再用派生的主色明暗补足到 8 色（向白混 70% / 45%、向黑混 20% / 35%）。系列色一律顺序取自 `ChartTheme.palette`，禁止硬编码系列颜色。

**文本、网格与 tooltip**：

| 元素                               | 颜色来源                                             |
| ---------------------------------- | ---------------------------------------------------- |
| 文本（标题、轴标签、tooltip 文本） | `textColor` = `on-surface`（回退 `on-background`）   |
| 图例 / 弱化标签                    | `subTextColor` = `on-surface-variant`                |
| 网格 / 轴线 / 分割线               | `gridColor` = 文本色 12% 透明度（`rgba(..., 0.12)`） |
| tooltip 背景                       | `tooltipBg` = `surface`                              |
| tooltip 描边                       | `tooltipBorder` = `surface-variant`                  |

### 单一信任源（Single Source of Truth）

- **根 `AGENTS.md` 与 `agent-docs/frontend-*.md` 共同构成前端设计系统的唯一信任源**：视觉令牌、色板、组件视觉基线与开发禁令全部收敛于此，不存在第二份设计文档。
- `agent-docs/frontend-design.md`「样式体系分层（Style Layering）」所列源文件均为规范的**实现载体**（该节表格是载体清单的唯一权威处，此处不重复枚举）；`.zk-*` 完整清单以 `styles/main.scss` 为准，组件默认值清单与 `plugins/vuetify.ts` 的 `defaults` 对象同步维护。
- 规范与实现**不得相互矛盾**：发现不一致时，先判断哪一方是错的，再同时修正实现与规范，禁止只改一边，也禁止为此新增第二份文档。
