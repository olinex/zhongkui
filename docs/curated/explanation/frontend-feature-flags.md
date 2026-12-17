# 前端功能开关与不可用态

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/features/features.go`、`internal/adapter/http/views/features.go`、`web/src/stores/features.ts`、`web/src/navigation.ts`、`web/src/router/index.ts`、`web/src/pages/[language]/feature-unavailable.vue`

面向：需要新增功能开关、排查「入口为什么置灰 / 页面为什么被拦住」或接入全局能力态的研发。
> 目标：读完之后能回答——功能可用性由谁裁决、前端在哪一层缓存与消费、侧边栏与路由守卫各承担什么、说明页的文案与开通入口从哪来、权限不足与功能未开通如何区分，以及新增一项开关要改哪些地方。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/frontend-components.md` 为准；视觉令牌与组件基线见 `frontend-design-system.md`。

---

## 1. 结论摘要

zhongkui 的部分能力依赖运行期条件才能启用（AI 助手需要对话档位与 embedding 档位都绑定了可用模型，密码重置依赖系统 SMTP）。这类可用性由**后端功能注册表**统一裁决，前端只负责呈现：

1. **单一裁决方**。`internal/domain/features` 定义 `Feature`（`Key` + `Enabled`）与可选 `Reasoned`（额外给 `DisabledReason(lang)`）；`Registry.List(lang)` 按装配顺序输出 `{key, enabled, reason}`，`Registry.IsEnabled(key)` 供服务端视图层自用。未注册的键一律视为关闭。
2. **端点公共且无需认证**。`POST /api/v1/features/list`（`internal/adapter/http/catalog.go` 注册为 `access.Public`），视图层用 `middlewares.GetLanguage(c)` 取语言，`reason` 因此是**按请求语言本地化**的文案。
3. **前端只有两个功能键常量**。`web/src/stores/features.ts` 的 `FEATURE_AI = "ai"` 与 `FEATURE_PASSWORD_RESET = "passwordReset"`，与后端 `features.Key` 保持一致；前端不推断可用性、不自造原因。
4. **缓存键是「语言」而非时间**。`load(force)` 在 `loadedLang === 当前语言` 且非强制时直接返回；语言切换后自动重新拉取，因为 `reason` 是本地化文案。
5. **拉取失败按「全部关闭」处理，且不标记已加载**（`loadedLang` 复位为空串），下一次导航会自动重试——可用性的最终裁决方始终是后端。
6. **侧边栏不隐藏、只置灰**。`navigation.ts` 上声明了 `feature` 的分组 / 子项在功能关闭时仍展示，标题降为 `on-surface-variant` 并追加锁定徽章；点击进入后由路由守卫统一引导。
7. **路由守卫是唯一的页面级门禁**。`router/index.ts` 对 `requiresAuth` 路由用 `featureOfRoute(route.name)` 推导功能键，命中关闭时**先 `load(true)` 强制刷新一次**再判断，仍关闭才重定向到 `Feature Unavailable` 说明页。
8. **重定向使用 `next(location)`**：它等价于 `push` 语义且原子中止本次导航，既保留「说明页有上一级」的历史行为，又不会在守卫末尾再次 `next()` 完成原导航。
9. **说明页的文案与入口全部来自导航声明**：功能展示名取分组标题、开通入口取分组 `activationRoute` 并经 `navChildByRoute` 复用既有子项的标题与权限点，本页不二次声明任何功能名或权限字面量。
10. **权限与功能开关是两套正交机制**：权限决定「能不能看这个入口」，功能开关决定「这项能力当前是否开通」；`meta.requiresPerm` 当前只声明不拦截，越权页由后端 403 兜底（见第 7 节）。

一句话概括：**后端说「能不能用」，导航说「长什么样」，守卫说「进不进得去」，说明页说「为什么」和「去哪开通」。**

---

## 2. 范围与边界

| 负责 | 不负责（见对应文档） |
| --- | --- |
| 功能键的注册、装配与下发契约 | 权限点清单与 RBAC 判定（`request-access-control.md`） |
| 前端开关缓存、导航置灰、路由门禁、说明页 | 侧边栏徽章的视觉基线（`frontend-design-system.md`） |
| 全局能力态（AI 未启用）在各入口的呈现 | AI 运行时装配与档位绑定细节（`ai-runtime-turns.md`） |
| 开关的刷新时机与失败语义 | 路由生成、布局与守卫的其余分支（`frontend-architecture.md`） |

不覆盖：租户切换、登录态与 401 处理（属守卫的另一组分支，见 `frontend-architecture.md`）；后端中间件与鉴权链（见 `request-access-control.md`）。

---

## 3. 数据来源：后端功能注册表

### 3.1 契约

| 类型 / 函数 | 形状 | 作用 |
| --- | --- | --- |
| `Feature` | `Key() string` + `Enabled() bool` | 一项功能开关的实现契约 |
| `IsEnabled` | `Enabled() bool` | 依赖提供方的最小能力（由 `*mail.Sender` 满足） |
| `Reasoned` | `IsEnabled` + `DisabledReason(*base.Language) string` | 额外报告不可用原因（由 `*ai.Runtime` 满足），文案按语言本地化 |
| `Out` | `{key, enabled, reason}` | 列表接口的序列化项，`reason` 在可用或未实现 `Reasoned` 时为空串 |
| `Registry.List(lang)` | `[]Out` | 依装配顺序返回快照 |
| `Registry.IsEnabled(key)` | `bool` | 供服务端视图层自用；**未注册视为关闭** |

包注释给出的新增约定是：实现 `Feature` 接口、在 `internal/app/provider` 的装配处加入构造器、`Key` 用开头小写驼峰、`Enabled` 必须是能真实反映可用性的派生判断（依赖配置是否完整、依赖服务是否可用），而不是读一个布尔开关。

### 3.2 两个内置开关

| 键常量 | 值 | 依赖 | 判定 |
| --- | --- | --- | --- |
| `PasswordResetKey` | `passwordReset` | 系统邮件直发器（`Sender.Enabled`） | SMTP 能力可用时开启 |
| `AiKey` | `ai` | `ai.Runtime.Enabled` / `DisabledReason` | 对话档位与 embedding 档位均有可用模型绑定时开启 |

装配点：`internal/app/provider/features.go` 的 `features.NewRegistry(features.PasswordReset(sender), features.Ai(rt))`。`aiFeature` 不解析 LLM 配置，只转发 `Runtime` 的结论与原因——「LLM 接入细节对 features 不可见」是刻意的解耦。

服务端自己也用同一注册表：`internal/adapter/http/views/user/user.go` 在密码重置相关处理里调用 `deps.FeatureRegistry.IsEnabled(features.PasswordResetKey)`，而不是直接读 `[smtp]` 配置。

### 3.3 数据流

```mermaid
flowchart TD
  P["provider 装配<br/>NewRegistry(PasswordReset, Ai)"] --> R["features.Registry<br/>List / IsEnabled"]
  R --> V["POST /api/v1/features/list<br/>公共端点，按语言下发 reason"]
  V --> A["web/src/apis/features.ts<br/>featuresListGet"]
  A --> S["stores/features.ts<br/>enabled / reasons / loadedLang"]
  S --> N["MainLayout 与 navigation.ts<br/>置灰 + 锁定徽章"]
  S --> G["router/index.ts 守卫<br/>featureOfRoute 门禁"]
  S --> U["feature-unavailable.vue<br/>原因与开通引导"]
  S --> H["AppHeader / index.vue / sign-in<br/>能力态与入口裁剪"]
```

这张图说明「一个判定，五处消费」：后端注册表是唯一判定点，前端 store 是唯一缓存点，除守卫会 `load(true)` 之外，其余消费方**只读缓存、不发请求**。因此开关的变化在两个时刻被感知——下一次导航（守卫的预取 / 强制刷新）与页面内显式 `load(true)`（如 LLM 档位绑定成功后）。

---

## 4. 前端状态层

### 4.1 store 字段

| 字段 / 动作 | 语义 |
| --- | --- |
| `enabled: Record<string, boolean>` | 功能键 → 是否开启 |
| `reasons: Record<string, string>` | 功能键 → 不可用原因（后端按语言下发；可用时为空串） |
| `loadedLang: string` | 已加载开关所属语言；空串表示「尚未成功加载」 |
| `load(force = false)` | 语言相同且非强制时直接返回；成功写三字段；失败清空并复位 `loadedLang` |
| `isEnable(key)` | `enabled[key] ?? false`——未加载 / 未注册一律视为关闭 |
| `reasonOf(key)` | `reasons[key] ?? ""`——无原因时由调用方回退通用文案 |

### 4.2 为什么以语言为缓存键

`reason` 是后端按 `Accept-Language`（经 `middlewares.GetLanguage`）生成的本地化文案。若只按「加载过」缓存，切到英文后说明页仍会显示中文原因。因此 `loadedLang` 记录语言而不是时间戳，语言变化即视为缓存失效。

### 4.3 失败语义

拉取失败时 store 写入 `enabled = {}`、`reasons = {}`、`loadedLang = ""`：不保留旧值（避免展示已失效的可用状态），也不标记已加载（下一次导航自动重试）。副作用是**失败与「全部关闭」在前端不可区分**，见第 14 节。

---

## 5. 导航声明与不可用态

### 5.1 声明字段

| 字段 | 所在类型 | 含义 |
| --- | --- | --- |
| `feature?: string` | `NavChild` / `NavGroup` | 所属功能键；关闭时该子项 / 分组置为不可用态但仍展示 |
| `activationRoute?: string` | `NavGroup` | 页面级开通入口的路由名；缺省表示该功能没有页面级开通入口 |
| `perm?: NavPerm \| NavPerm[]` | `NavChild` | 所需权限点（数组为「任一命中」），由 `permAllowed` 统一判定 |
| `tenantScoped?: boolean` | `NavChild` | 页面是否随租户变化（决定租户徽章） |

当前只有 AI 分组声明了 `feature: FEATURE_AI` 与 `activationRoute: "Admin LLM Config"`；密码重置不进入导航，因此只在前端开关常量与登录页使用。

### 5.2 功能键解析

`MainLayout.vue` 的 `childFeature(parent, child)` = `child.feature ?? parent.feature`——**子项自身优先，否则继承所属分组**，所以 AI 分组下的四个子项无需逐个声明。`navigation.ts` 的 `featureOfRoute(routeName)` 用同一规则反查路由所属功能键，未登记在导航中的路由返回 `undefined`（说明页、错误页、AI 文档详情页都属于这一类）。

### 5.3 不可用态呈现

| 位置 | 呈现 | 判定 |
| --- | --- | --- |
| 子项标题 | 改挂 `span.on-surface-variant` 置灰 | `isChildUnavailable` |
| 子项标识 | `NavBadge` 锁定徽章 | `childBadge` → `navBadgeOf` |
| 分组标题 | 仅在**全部**子项命中同一语义时跟随展示 | `groupBadge` |
| 点击行为 | 不拦截，进入后由守卫引导 | `router/index.ts` |

徽章是同一组件族的两个变体，禁止就地各写一套图标 + tooltip：

| 变体 | 图标 + 色 | tooltip 键 | 语义 |
| --- | --- | --- | --- |
| `lock` | `mdi-lock-outline` + `warning` | `navbar.featureUnavailable` | 功能不可用（是**状态**，用语义色） |
| `tenant` | `mdi-alpha-n-box-outline` + `primary` | `navbar.tenantScoped` | 页面受租户影响（是**归属**，不用语义色） |

`navBadgeOf(unavailable, tenantScoped)` 统一解析并遵循**锁定优先于租户**：页面既然已经不可用，再说明它是否随租户变化已无意义。父级与子级共用该函数，避免同类标识语义分叉。

两条容易踩的细节：

- **tooltip 宽度只能用属性、不能用类**。`NavBadge` 传 `location="left"` 与 `:max-width="132"`；Vuetify 的位置策略在首选方向放不下时会翻到对侧，而标识紧贴抽屉右侧、左侧可用空间约 133px，超宽就会被翻到右边，导致同类标识方向不一致。该值同时是文案预算（约 6~7 个汉字），因此**具体不可用原因禁止塞进 tooltip**——它只由说明页承载。
- **父级 `#append` 必须保留一个不指定 `icon` 的 `v-icon`**，以继承 `VListGroup` 经 defaults 注入的展开箭头；否则展开箭头消失或被迫重复声明箭头及其展开态映射。

---

## 6. 路由守卫与说明页

### 6.1 守卫流程

```mermaid
flowchart TD
  B["beforeEach"] --> I["requiresAuth 或 guestOnly 且未初始化<br/>userStore.init()"]
  I --> L{"语言段合法？"}
  L -->|"否"| E404["next 404"]
  L -->|"是"| AU{"requiresAuth 且会话有效？"}
  AU -->|"否"| E401["next 401 带 redirect"]
  AU -->|"是"| CS["configSync.init() + ensureTenantVisible()"]
  CS --> FL["features.load() 预取"]
  FL --> FK{"featureOfRoute 得到功能键？"}
  FK -->|"否"| OK["语言切换 / 枚举预取 / 标题 / next"]
  FK -->|"是"| EN{"isEnable 为真？"}
  EN -->|"是"| OK
  EN -->|"否"| FR["features.load(true) 强制刷新"]
  FR --> EN2{"仍为关闭？"}
  EN2 -->|"否"| OK
  EN2 -->|"是"| FU["next(Feature Unavailable)<br/>query.feature = 键"]
  FU --> OK
```

这张图把门禁压缩成三步：**推导功能键 → 命中关闭则强制刷新一次 → 仍关闭才重定向**。

强制刷新的理由写在代码注释里：前端没有「配置变更推送」通道，用户可能刚在开通页完成开通，缓存里的旧可用性会把自己再次拦回说明页。多一次请求换取「开通后下一次导航即可通过」，是这里的取舍。

使用 `next(location)` 而非 `router.replace` 的理由同样写在代码注释里：守卫先于 `finalizeNavigation` 执行，被拦截的导航尚未写入历史，`replace` 顶掉的是用户**当前所在页面**的条目，说明页随即成为「无上一级」的死胡同。`next(location)` 以 push 语义原子中止本次导航，并在同一处直接返回，避免「派生新导航 + 继续执行末尾 `next()`」的双导航竞态。

### 6.2 说明页的数据来源

`web/src/pages/[language]/feature-unavailable.vue` 走 `CentralLayout`（420px 固定宽度）+ `v-empty-state`（`mdi-lock-outline` + `color="warning"`），功能键经 `query.feature` 传入：

| 呈现项 | 来源 | 回退 |
| --- | --- | --- |
| 标题 | `page.featureUnavailable.title`，参数为该功能的展示名 | 功能键缺失时用 `title.featureUnavailable` |
| 功能展示名 | `featureGroupOf(key).title`（即导航分组标题） | 空串 |
| 正文 | `featuresStore.reasonOf(key)`（后端本地化原因） | `page.featureUnavailable.hint` |
| 开通入口 | 分组 `activationRoute` → `navChildByRoute` → `permAllowed` | 权限不足时不渲染按钮，改提示 `contactAdmin` |
| 退出 | `action.backPrevious`（优先 `router.back()`）与 `action.backHome` | 无历史时退化为首页 |

`goBackPrevious` 通过 `window.history.state.back` 判断是否真有上一级：直接用 URL 打开本页时没有历史可回退，此时退化为首页，避免按钮点了没反应或把用户带出应用。

路由元信息是 `requiresAuth: true` + `requiresPerm: false`：说明页本身对任何已登录用户可见，不做权限裁剪——否则会把「无权开通」的用户挡在解释之外。

---

## 7. 权限与功能开关的区别

| 维度 | 权限（RBAC） | 功能开关（feature flag） |
| --- | --- | --- |
| 回答的问题 | 这个用户能不能访问这份数据 / 这个页面 | 这项能力在当前部署里是否已开通 |
| 数据来源 | 用户授权（`stores/user.ts` 的 `can(obj, act)`）与 `web/src/perms.ts` | 后端 `features.Registry` |
| 前端作用点 | 侧边栏与首页按 `filterNavigationByPerm` 过滤；接口 403 兜底 | 侧边栏置灰（不过滤）、路由守卫重定向、说明页 |
| 不满足时的表现 | 入口直接不出现；直接输 URL 会渲染但接口 403 | 入口仍出现但置灰；进入后被引导到说明页 |
| 变更主体 | 管理员授予角色 / 权限点 | 部署配置或依赖服务状态（绑模型、配 SMTP） |
| 是否可自助恢复 | 需管理员授权 | 有开通入口时用户可自行前往开通 |

关键事实：`meta.requiresPerm` 目前在 45 个页面中的 34 个上声明为 `true`，但 `router/index.ts` 没有读取它——越权访问靠后端 403 与导航过滤兜底，界面表现为「空表 + 提示」。这一点与功能开关形成对照：**功能开关有前端门禁，权限没有**（改进建议见第 16 节）。

因此「置灰可见」只适用于功能开关；权限不足应当是「不可见或不可达」，两者不可混用——把权限不足也做成置灰会误导用户去点一个永远打不开的入口。

---

## 8. 全局能力态：AI 未启用

AI 未启用是当前唯一跨多个入口的全局能力态，它在六处呈现，且**每处的判定来源不同**：

| 入口 | 行为 | 判定来源 |
| --- | --- | --- |
| 侧边栏 AI 分组 | 子项置灰 + 锁定徽章，分组跟随 | `featuresStore.isEnable(FEATURE_AI)` |
| AI 功能页 | 守卫重定向到说明页（含原因与开通入口） | `featureOfRoute` + `isEnable` |
| 顶栏助手按钮 | `v-show` 隐藏（不展示置灰） | `userStore.valid && isEnable(FEATURE_AI)` |
| 首页快速开始 / 报告看板 | 卡片按开关过滤；看板仅在可用时渲染 | `index.vue` |
| AI 文档详情页 | 页面内 `v-empty-state`，且不发详情请求 | 页面自判 `isEnable(FEATURE_AI)` |
| 助手抽屉内 | `v-alert type="warning"` + 「前往 LLM 配置开通」按钮，输入禁用 | `agentStatusGet` 返回的 `aiStatus` |

三处需要单独说明：

- **文档详情页必须自判**。它由引用溯源 / 系统知识库以新标签页打开、未登记在侧边栏导航中，`featureOfRoute` 对它返回 `undefined`，守卫不会门禁；因此页面在 `aiEnabled` 为假时渲染空态并**不发起任何请求**，`watch([docID, systemSource, aiEnabled], loadDetail)` 保证能力恢复时自动补拉。
- **助手抽屉用的是 `agentStatusGet`（`POST /api/v1/ai/status`）而不是功能开关**。它需要档位清单、默认档位、上下文上限等运行期信息；开关只回答「是否可用」。抽屉内 `aiEnabled` 在状态未加载时默认 `true`（`aiStatus ? aiStatus.enabled : true`），即**宁可放行让后端报错，也不因状态未到而误锁输入**。
- **顶栏按钮是「隐藏」而非「置灰」**。助手是抽屉而非页面，没有可跳转的说明页，因此在入口处隐藏、把解释与开通路径留给抽屉内部，避免出现「置灰但没处可去」的死入口。这与第 12 节的例外条款方向一致，但目前尚未登记进规范（见第 16 节）。

LLM 配置页绑定 / 解绑档位成功后调用 `featuresStore.load(true)`，使顶栏与侧边栏无需刷新页面即按最新状态显隐——这是「页面内显式刷新」的唯一先例。

---

## 9. 缓存与刷新时机

| 时机 | 调用 | 是否发请求 | 说明 |
| --- | --- | --- | --- |
| 每次导航（`requiresAuth && exists`） | `load()` | 同语言时否 | 保证页面渲染前开关已就绪 |
| 守卫命中关闭功能 | `load(true)` | 是 | 排除「刚开通仍被拦」的自我阻挡 |
| 语言切换 | `load()`（由 `loadedLang` 触发） | 是 | `reason` 是本地化文案 |
| 拉取失败后下一次导航 | `load()` | 是 | 失败不写 `loadedLang`，天然重试 |
| LLM 档位绑定 / 解绑成功 | `load(true)` | 是 | 让能力态即时生效 |
| 登录页挂载 | `load()` | 仅首次 | 登录页不在守卫的 `requiresAuth` 分支内，需自行预取 |
| 其它组件 | 只读 `isEnable` / `reasonOf` | 否 | 禁止额外请求 |

---

## 10. 不可用态组件表

| 组件 / 位置 | 不可用表现 | 关键文件 |
| --- | --- | --- |
| 侧边栏子项 | 标题置灰 + 锁定徽章，仍可点击 | `layouts/MainLayout.vue` |
| 侧边栏分组标题 | 全部子项同语义时跟随徽章 | 同上（`groupBadge`） |
| 导航徽章 | 图标 + tooltip，宽度受 132px 预算约束 | `components/base/NavBadge.vue` |
| 路由守卫 | 重定向说明页并携带功能键 | `router/index.ts` |
| 说明页 | 空态 + 原因 + 开通 / 联系管理员 + 返回 | `pages/[language]/feature-unavailable.vue` |
| 全屏居中骨架 | 420px 固定宽度、内部滚动 | `layouts/CentralLayout.vue` |
| 顶栏 AI 助手 | 隐藏 | `components/base/AppHeader.vue` |
| 首页快速开始 / 报告看板 | 过滤 / 不渲染 | `pages/[language]/index.vue` |
| 登录页「忘记密码」 | 隐藏 | `pages/[language]/auth/sign-in.vue` |
| AI 文档详情页 | 页面内空态，不发请求 | `pages/[language]/ai/document/[id].vue` |
| 助手抽屉 | warning 提示 + 开通按钮 + 输入禁用 | `components/ai/AssistantDrawer.vue` |

---

## 11. 常见误用

| 误用 | 后果 | 正确做法 |
| --- | --- | --- |
| 在功能页里自己判断开关并渲染「不可用」 | 每个页面一套文案与样式，且与守卫重复 | 交给守卫 + 说明页；只有「未登记导航的页面」才自判 |
| 功能关闭时把入口 `v-if` 掉 | 用户以为产品没有这项能力 | 置灰 + 锁定徽章，点击由守卫引导 |
| 把后端 `reason` 塞进 tooltip | 文案长、必折行，tooltip 翻到右侧 | 原因只放说明页，tooltip 用固定短键 |
| 在说明页里再写功能名 / 权限字面量 | 与导航声明分叉，改一处漏一处 | 用 `featureGroupOf` / `navChildByRoute` 复用声明 |
| 用 `router.replace` 重定向到说明页 | 说明页变成无上一级的死胡同 | 用 `next(location)`（push 语义） |
| 用 `featuresStore.enabled[key] === true` 判断 | 绕过 `isEnable` 的「未加载即关闭」语义 | 统一 `isEnable(key)` |
| 前端拼装不可用原因文案 | 与后端本地化不一致 | 只展示 `reasonOf(key)`，缺省回退通用键 |
| 在每个页面 `onMounted` 里 `load()` | 重复请求，且与守卫预取竞态 | 只读缓存；需要强制刷新时显式 `load(true)` |
| 新增开关只改后端或只改前端 | 键不一致 → 前端永远视为关闭 | 后端注册 + 前端常量 + 导航声明三处同步 |
| 把权限不足也做成「置灰」 | 用户点了永远打不开 | 权限走过滤与 403，不用置灰 |

---

## 12. 边界与例外

- **唯一隐藏例外（已登记）**：没有对应页面、无法跳转的非导航入口仍按开关隐藏——如登录页「忘记密码」（受 `FEATURE_PASSWORD_RESET` 控制）。展示置灰却无处可去没有意义。
- **首页快速开始选择器不适用置灰规则**：`pages/[language]/index.vue` 仍按开关**过滤**链接卡片（卡片本身不带可用性标识），点击后同样由守卫引导到说明页。原因是卡片是「快捷入口」而非导航树节点，没有承载徽章的位置。
- **未登记在导航中的功能页不受守卫保护**：`featureOfRoute` 返回 `undefined` 即放行。当前只有 AI 文档详情页属于这一类，且已在该页内自行判定（见第 8 节）。
- **密码重置开关没有页面级开通入口**：它依赖部署期 SMTP 配置，`NavGroup.activationRoute` 无处可指，说明页因此不渲染「前往开通」按钮；它的两个页面（忘记密码 / 重置密码）也没有登记进侧边栏导航，`featureOfRoute` 对它们返回 `undefined`，守卫不会门禁——入口可见性完全由登录页自行判定。
- **说明页本身不受门禁**：`requiresPerm: false`，否则会拦住最需要看到解释的用户。

---

## 13. 关键不变量

1. **可用性只由后端裁决**：前端不得推断、不得缓存「自己算出来的」结论，`reason` 文案也不得自造。
2. **功能键三处一致**：`features.Key`（后端常量）、`stores/features.ts` 的 `FEATURE_*`、`navigation.ts` 的 `feature` 声明必须是同一字符串。
3. **未加载即关闭**：`isEnable` 对未加载 / 未注册的键返回 `false`，不允许「未知当作可用」。
4. **失败不写缓存**：拉取失败必须复位 `loadedLang`，保证下次导航重试。
5. **导航入口不因功能关闭而消失**（首页卡片与无页面入口除外）：置灰 + 徽章，不 `v-if`。
6. **页面级门禁只在守卫里做一次**：功能页不得各自实现不可用态（未登记导航的页面除外）。
7. **门禁前必须强制刷新一次**：否则刚开通的用户会被缓存再次拦回说明页。
8. **说明页重定向用 `push`**：`replace` 会破坏历史，使说明页无上一级。
9. **说明页不二次声明**：功能名取分组标题、开通入口取 `activationRoute` + `navChildByRoute`，权限点复用子项声明。
10. **锁定优先于租户**：`navBadgeOf` 同命中时只返回 `lock`；父级徽章只在全部子项同语义时展示。
11. **徽章 tooltip 单行**：宽度由 `max-width` 属性限制（约 6~7 个汉字），超长时精简文案而非放宽宽度。
12. **权限与开关不混用**：权限不足走不可见 / 403，能力未开通走置灰 / 说明页。

---

## 14. 失败模式与降级

| 失败点 | 行为 | 用户可见结果 | 风险 |
| --- | --- | --- | --- |
| `features/list` 请求失败 | `enabled` / `reasons` 清空，`loadedLang` 复位 | 所有功能入口置灰，AI 页面被拦到说明页 | 与「功能确实关闭」不可区分，原因是通用提示 |
| 后端 `Enabled` 抛错 / 依赖未就绪 | 视为关闭（`Enabled` 返回 false） | 同「未开通」 | 需要看后端日志才能定位 |
| `reason` 为空（未实现 `Reasoned`） | 说明页回退 `page.featureUnavailable.hint` | 只有通用解释 | 用户不知道具体缺什么 |
| 功能键前后端不一致 | 前端永远取不到 `enabled` → 恒关闭 | 入口恒置灰 | 静默，无报错 |
| 用户在另一窗口完成开通 | 本页缓存仍是旧值 | 需一次导航（或 `load(true)`）才恢复 | 无推送通道 |
| 说明页被直接打开（无 `feature`） | 标题回退通用键，正文回退 hint | 无开通引导 | 用户不知去哪个页面开通 |
| 开通入口所需权限不足 | 不渲染主按钮，改提示联系管理员 | 明确「找管理员」 | 无可自助路径 |
| 说明页无历史（直开 URL） | 「返回上一级」退化为首页 | 不出现无响应按钮 | 与浏览器后退行为略有差异 |
| `agentStatusGet` 失败 | `aiStatus = null`，`aiEnabled` 默认 true | 抽屉可用，操作由后端报错 | 错误延后暴露 |
| LLM 解绑后未刷新 | 顶栏入口仍显示 | 点开才报错 | 已在绑定面板内 `load(true)` 覆盖 |

---

## 15. 测试清单

前端没有测试脚本（`web/package.json` 只有 `type-check` / `lint` / `lint:style` / `format`），以下为人工回归清单，覆盖当前全部分支：

| # | 场景 | 预期 |
| --- | --- | --- |
| 1 | AI 档位未绑定，进入任意 AI 页面 | 侧边栏子项置灰 + 锁定徽章；页面被重定向到说明页，显示后端原因 |
| 2 | 在说明页点击开通入口（具备 `Perm.admin.llm.modelList`） | 跳到 LLM 配置页；绑定档位并返回后，入口恢复可点 |
| 3 | 不具备开通权限的账号打开说明页 | 不显示开通按钮，显示「联系管理员」文案 |
| 4 | 说明页点「返回上一级」 | 回到进入前的页面；直接 URL 打开时回首页 |
| 5 | 说明页后退（浏览器） | 回到被拦截前的页面（验证使用 `push`） |
| 6 | 切换到英文 / 中文 | 说明页原因文案随语言变化（验证 `loadedLang` 重取） |
| 7 | 模拟 `features/list` 失败 | 所有功能入口置灰且不进入加载态；下次导航自动重试 |
| 8 | 直接输 AI 页面 URL | 被守卫拦截到说明页，`query.feature=ai` |
| 9 | 未登录访问公开页 | 不触发开关请求以外的额外错误，`/features/list` 无需认证可成功 |
| 10 | 未启用 AI 时打开引用跳转的文档详情页 | 页面内空态，无详情 / 分块请求 |
| 11 | 未配置 SMTP 时打开登录页 | 「忘记密码」入口不显示 |
| 12 | AI 不可用时查看首页 | 快速开始不含 AI 卡片，报告看板不渲染 |
| 13 | `tenantScoped` 子项 | 显示租户徽章；与锁定同时命中时只显示锁定 |
| 14 | 分组内部分子项不可用 | 分组标题不显示任何徽章 |
| 15 | 新增一个开关（后端注册 + 前端常量 + 导航声明） | 三处一致才生效；缺任一处表现为恒关闭或入口不置灰 |

---

## 16. 已知不足与改进建议

### 16.1 门禁重定向缺少浏览器级回归

现状：门禁分支已改为 `return next({ name: "Feature Unavailable", ... })`，以 push 语义原子中止本次导航，历史行为与代码注释一致。剩余问题：现有检查以类型与静态约定为主，没有自动化用例覆盖「被拦截导航 → 说明页 → 浏览器后退回到原页面」这条路径。建议：补一条路由级 E2E（或 router 单测），断言 `window.history` 中保留被拦截页面，且原导航没有被末尾 `next()` 二次完成。

### 16.2 开关拉取失败与「功能确实关闭」不可区分

现象：`load()` 失败时清空 `enabled`，`isEnable` 对所有键返回 `false`。影响：依赖服务抖动时，用户看到的是「AI 未开通」而非「状态查询失败」，说明页也回退为通用提示；有开通权限的用户可能被引导去重复配置。建议：在 store 增加 `loadFailed` 标志，说明页据此区分文案（如「暂时无法获取功能状态，请稍后重试」并给重试按钮），守卫在 `loadFailed` 时**放行**并让后端在接口处报错，而不是把用户拦在说明页。

### 16.3 顶栏 AI 助手入口的隐藏未登记为例外

现象：`AppHeader.vue` 用 `v-show="aiAssistantAvailable"` 隐藏入口，与「入口不隐藏、只置灰」的核心原则不同。原因：助手是抽屉，没有可跳转的说明页，且置灰入口点了也没有目的地。影响：规范里登记的例外只有「无处可去的非导航入口」，此处未登记，评审时容易被判为违规。建议：把「抽屉 / 浮层类能力入口可隐藏」写入 `agent-docs/frontend-components.md` 的例外条款，并注明隐藏后须在打开路径上提供原因与开通引导（现状已在抽屉内以 `v-alert` 实现）。

### 16.4 首页报告看板缺少开关一致性测试

现状：`pages/[language]/index.vue` 的 `periodicReportBoardVisible` 已统一改为 `featuresStore.isEnable(FEATURE_AI)`，与其余调用点一致。剩余问题：没有测试拦截回退到 `enabled[key]` 的写法，而两者在「未加载」语义上并不等价。建议：补一条静态检查或组件测试，断言首页看板与快速开始都只经 `isEnable` 判定。

### 16.5 无「开关变更」推送，长驻页面状态会过期

现象：除守卫与 LLM 绑定面板外，前端没有任何刷新触发。影响：另一窗口解绑 embedding 档位后，当前页侧边栏与顶栏仍按旧状态显示，直到下一次导航或整页刷新。建议：复用既有的 SSE 或轮询通道下发开关变更（当前配置同步 `configSync` 已有变更通道），或在窗口重新获得焦点（`visibilitychange`）时 `load()`（它按语言去重，代价极低）。

### 16.6 门禁覆盖缺少自动化校验

现象：`featureOfRoute` 只认导航中已登记的路由，未登记的页面（如 AI 文档详情页）只能靠作者自觉自判。影响：新增一个 AI 子页面若忘记在 `navigation.ts` 登记，功能关闭时它仍可访问。建议：加一条轻量单测或脚本断言——凡路径或路由名匹配 `ai/` 前缀的页面，要么在导航中登记、要么在页面内显式调用 `isEnable(FEATURE_AI)` 并在注释里说明，二者缺一即报错。

### 16.7 说明页在缺少 `feature` 参数时没有引导

现象：直接打开 `/feature-unavailable` 时 `featureKey` 为空，标题回退通用键，正文回退 hint，且不渲染任何开通按钮。影响：用户不知道发生了什么，也不知道去哪里。建议：无 `feature` 时隐藏整页空态，改为重定向首页或展示「未指定功能」+ 返回首页单一按钮。

---

## 17. 源码索引

| 主题 | 文件 |
| --- | --- |
| 功能注册表与开关实现 | `internal/domain/features/features.go` |
| 注册表装配 | `internal/app/provider/features.go` |
| 列表接口视图 | `internal/adapter/http/views/features.go` |
| 端点与访问级别 | `internal/adapter/http/catalog.go` |
| 服务端自用开关 | `internal/adapter/http/views/user/user.go` |
| AI 可用性与原因 | `internal/domain/ai/runtime.go` |
| 视图层依赖注入 | `internal/adapter/http/views/deps.go` |
| 接口封装与类型 | `web/src/apis/features.ts`、`web/src/apis/@types/features.ts` |
| 开关 store 与键常量 | `web/src/stores/features.ts` |
| 导航声明与解析 | `web/src/navigation.ts` |
| 侧边栏不可用态 | `web/src/layouts/MainLayout.vue` |
| 徽章组件 | `web/src/components/base/NavBadge.vue` |
| 路由守卫 | `web/src/router/index.ts` |
| 说明页 | `web/src/pages/[language]/feature-unavailable.vue` |
| 全屏居中骨架 | `web/src/layouts/CentralLayout.vue` |
| 顶栏能力态 | `web/src/components/base/AppHeader.vue` |
| 首页入口裁剪 | `web/src/pages/[language]/index.vue` |
| 登录页忘记密码 | `web/src/pages/[language]/auth/sign-in.vue` |
| AI 文档详情页自判 | `web/src/pages/[language]/ai/document/[id].vue` |
| 助手抽屉能力态 | `web/src/components/ai/AssistantDrawer.vue` |
| 档位绑定后刷新 | `web/src/components/admin/LlmBindingPanel.vue` |
| 规范分册 | `agent-docs/frontend-components.md`、`agent-docs/frontend-core.md` |
