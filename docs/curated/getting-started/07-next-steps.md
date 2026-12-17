# 下一步读什么：三条路线与文档地图

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`docs/curated/explanation`、`docs/curated/kernel`、`docs/curated/how-to`、`docs/curated/tutorials`、`docs/generated`

> 面向：已经读完入门几篇、知道系统大概长什么样，但面对几十篇文档不知道该从哪篇翻起的人。
> 目标：读完之后能回答——我这类角色该按什么顺序读、我心里那个具体问题对应哪一篇、哪些文档是「先建直觉」哪些是「动手时查」、以及两条不同投入程度的最短路径。
> 说明：本文只是导航，不重复任何一篇的内容；规范与细节以 `AGENTS.md`、`agent-docs/` 与各篇原文为准。

---

## 1. 先用一句话说清

入门篇解决的是「有这个系统、它大概怎么运转」；本文解决的是**之后往哪走**。

zhongkui 的文档分六种，每种回答的问题不一样：有的建立直觉，有的解释设计取舍，有的教你按步骤做完一件事，有的是从代码里生成的字段清单。搞清楚「我现在要的是哪一种」，比按目录顺序硬读有效得多。

---

## 2. 一个生活里的类比：先看路网图，再选路线

把文档集想成一座城市的交通信息：有一张总览路网图、几本分区详图、几份施工手册，还有一份自动生成的实时设施清单。

- **总览路网图**就是入门篇与系统总览：告诉你城市有几个区、主路怎么连。
- **分区详图**是 explanation（说明）与 kernel（内核）两册：同一个路口挖到管线层，讲的是「为什么这条路这么修」。
- **施工手册**是 how-to 与 tutorials：手里有活时照着做，做完就算完成。
- **设施清单**是 `docs/generated`：由代码自动生成，回答「这根管子确切多粗」，但它不会告诉你城市规划。

没人会从设施清单开始读城市指南。正确的顺序是：**先总览，再按你当前的目的地选一条路线，需要动手时翻手册，需要抠细节时查清单。**

---

## 3. 一张总图：六种文档各自的位置

```mermaid
flowchart TD
  GS["getting-started 入门<br/>建立心智模型"]
  EX["explanation 说明<br/>为什么这样设计"]
  TU["tutorials 教程<br/>按步骤跑通一条业务链路"]
  HO["how-to 操作指南<br/>完成一件具体的事"]
  KE["kernel 内核<br/>数据通路与内存细节"]
  GE["docs/generated 生成参考<br/>字段 / 接口 / 配置 / 枚举明细"]

  GS --> EX
  GS --> TU
  GS --> HO
  EX --> KE
  EX --> GE
  TU --> GE
  HO --> EX
```

这张图的关键是**方向**：所有深入阅读都从入门层出发，很少有人能靠直接翻说明层读懂系统。反过来，当你读说明层某一段卡住时，正确的动作是回到入门层对应那一篇，而不是硬啃原文。

还有一条虚线关系没有画出来但很重要：`docs/generated` 只能「查」，不能「读通」——它是从代码、迁移 SQL 和包注释里导出的明细，适合回答「这个字段叫什么」，不适合回答「这个系统在干什么」。

---

## 4. 三条路线：按角色选顺序

三条路线的内容较长，用表格比横向流程图更容易在窄屏完整阅读：

| 你现在的目的 | 推荐顺序 |
| --- | --- |
| 产品 / 运营：想弄清平台能做什么 | 系统总览 → 术语表 → 教程总览 → 接入流量 → 标签与事件 → 通知 → 功能开关 |
| 运维 / 安全运营：要让平台稳定运行 | 部署教程 → 系统总览 → 可观测与审计 → 采集链路 → 排障 → 加密 → 访问控制 |
| 研发：要改代码 | 代码地图 → 后端分层 → 请求链路 → 领域模型 → 流量查询 → 前端架构 → 构建发布 |

三条路线都把「系统全貌」当成地基，但排在前面的东西不同：产品关心「能做什么」，运维关心「先跑起来、坏了怎么办」，研发关心「代码在哪、为什么这么写」。下面给出每条的推荐顺序与一句理由。

### 4.1 产品 / 运营路线

| 顺序 | 读这篇 | 一句话理由 |
| --- | --- | --- |
| 1 | [系统总览](../explanation/system-overview.md) | 用一章看清平台有哪些能力、两条主数据流怎么走 |
| 2 | [术语表](../explanation/glossary.md) | 租户（tenant，可以理解为一间互不串门的办公室）、标签、事件这些词先对齐 |
| 3 | [教程总览](../tutorials/00-roadmap.md) | 知道平台被设计成一条怎样的使用链路，13 章分别解决什么问题 |
| 4 | [接入流量](../tutorials/01-ingest-traffic.md) | 一切功能的起点：没有流量，后面所有页面都是空的 |
| 5 | [标签引擎与事件](../explanation/tag-engine-and-events.md) | 讲清「给流量打标签」与「把命中升级成告警」是两层规则，产品设计常在这里出错 |
| 6 | [通知投递](../explanation/notification-delivery.md) | 告警怎么真正到达人：渠道、目标、通知组与模板的关系 |
| 7 | [功能开关](../explanation/frontend-feature-flags.md) | 判断某个功能在当前部署里是否可用，以及不可用时页面会怎么表现 |

### 4.2 运维 / 安全运营路线

| 顺序 | 读这篇 | 一句话理由 |
| --- | --- | --- |
| 1 | [Docker Compose 部署](../tutorials/deploy-docker-compose.md) | 先用容器起一套能点的环境，后面所有故障描述才有参照物 |
| 2 | [系统总览](../explanation/system-overview.md) | 知道四个进程与五个外部依赖，停摆时能第一时间判断是哪一段 |
| 3 | [可观测与审计](../explanation/observability-and-audit.md) | 健康探针、指标与审计行怎么读，排障的望远镜 |
| 4 | [采集链路](../explanation/capture-pipeline.md) | 「怎么没有新数据」的答案大多在这条链路上 |
| 5 | [排障手册](../how-to/troubleshooting.md) | 按现象查步骤，比从原理推更快 |
| 6 | [字段加密与密钥管理](../explanation/field-encryption-and-kms.md) | 密码本缺失会导致拒绝启动，这类 fail-closed 行为必须先知道 |
| 7 | [请求链路与访问控制](../explanation/request-access-control.md) | 租户、认证、RBAC 的判定顺序，做安全审计绕不开 |
| 8 | [Helm 部署](../tutorials/deploy-helm.md) | 上生产时按它落地 Kubernetes 形态 |

### 4.3 研发路线

| 顺序 | 读这篇 | 一句话理由 |
| --- | --- | --- |
| 1 | [代码地图](06-code-map.md) | 先知道东西摆在哪，后面每篇都能对上目录 |
| 2 | [后端分层架构](../explanation/backend-architecture.md) | 六层职责、依赖方向与新增代码该放哪一层 |
| 3 | [请求链路与访问控制](../explanation/request-access-control.md) | 一次接口调用要过哪些中间件，改接口前必读 |
| 4 | [领域模型](../explanation/domain-model.md) | 实体、外键、删除语义与租户归属，改数据前必读 |
| 5 | [流量数据与查询](../explanation/traffic-data-and-query.md) | 流量存哪、怎么查、保留期多长，是平台最核心的数据面 |
| 6 | [前端应用架构](../explanation/frontend-architecture.md) | 页面、API 层、store、路由守卫怎么串起来 |
| 7 | [采集链路](../explanation/capture-pipeline.md) | 想改抓包或解析，这里是入口；再往下才是内核层 |
| 8 | [构建、发布与质量门禁](../explanation/build-release-and-quality.md) | 提交前一键跑什么、版本怎么注入、镜像之间什么关系 |

三条路线之外，还有两类文档不按顺序读，只在需要时查：`how-to/` 的其余几篇（加通知渠道、加数据源插件、加枚举类、加前端页面、写迁移、配置密钥管理），以及 `docs/generated/` 的全部明细。

---

## 5. 我想知道 X，该读哪篇

| 我想知道 | 读这篇 | 为什么是这篇 |
| --- | --- | --- |
| 这个平台整体能干什么 | [系统总览](../explanation/system-overview.md) | 一张图讲清进程、存储与两条主数据流 |
| 一次页面请求在后端怎么走 | [请求链路与访问控制](../explanation/request-access-control.md) | 中间件顺序、租户解析、认证与授权判定 |
| 流量是怎么被抓上来的 | [采集链路](../explanation/capture-pipeline.md) | 抓包、落盘、上传、上报四段的分工 |
| 数据到底存在哪、能存多久 | [领域模型](../explanation/domain-model.md)、[流量数据与查询](../explanation/traffic-data-and-query.md) | 两个库的分工、TTL 与查询方式 |
| 标签怎么打、告警怎么产生 | [标签引擎与事件](../explanation/tag-engine-and-events.md) | 两层规则、聚合与事件状态机 |
| 告警怎么发出去、发失败了怎么办 | [通知投递](../explanation/notification-delivery.md) | 渠道 / 目标 / 通知组 / 模板与重试语义 |
| AI 助手一轮对话怎么跑完 | [AI 运行时与回合](../explanation/ai-runtime-turns.md) | 回合循环、事件投影与中断恢复 |
| AI 能调哪些工具、技能怎么定义 | [AI 工具、技能与 MCP](../explanation/ai-tools-skills-mcp.md) | 工具白名单、技能注册与权限边界 |
| 知识库检索（RAG，先检索再让模型回答）怎么实现 | [知识库与 RAG](../explanation/ai-knowledge-rag.md) | 分块、向量、混合检索与生成文档分区 |
| 前端视觉规范与设计令牌在哪 | [前端设计基座](../explanation/frontend-design-system.md) | 令牌、色板、排版与就地样式禁令 |
| 某个功能为什么在页面上不可用 | [功能开关](../explanation/frontend-feature-flags.md) | 功能键、不可用原因与说明页 |
| 怎么构建、怎么发版、提交前跑什么 | [构建、发布与质量门禁](../explanation/build-release-and-quality.md) | Makefile、检查脚本、镜像与版本注入 |
| 加密字段、密钥、密码本怎么配 | [字段加密与密钥管理](../explanation/field-encryption-and-kms.md) | 加密列、密钥派生与启动期校验 |
| 指标、审计、日志从哪看 | [可观测与审计](../explanation/observability-and-audit.md) | 探针、指标点与审计表 |
| XDP（网卡驱动层的最早抓包挂载点）是什么、怎么用 | [XDP 与 BPF 设计](../kernel/xdp_bpf_design.md) | 后端选型、过滤翻译与热更新的设计动机 |
| AF_XDP（把包零拷贝送到用户态的通道）怎么实现 | [AF_XDP 数据通路](../kernel/af-xdp-datapath.md) | 内存模型、环形队列与读写指针 |
| 怎么部署到服务器或集群 | [Docker Compose](../tutorials/deploy-docker-compose.md)、[Helm](../tutorials/deploy-helm.md)、[二进制](../tutorials/deploy-binary.md) | 三种形态各自的入口文件与前置步骤 |
| 线上出问题了怎么查 | [排障手册](../how-to/troubleshooting.md) | 按现象组织的检查清单 |

---

## 6. 文档分区地图：什么时候读哪一区

前五个分区都在 `docs/curated/` 下，最后一个是代码生成的 `docs/generated/`。本区（入门篇）各篇的分工是：

- [从这里开始](00-start-here.md) → [zhongkui 是什么](01-what-is-zhongkui.md)：先建立「这系统在干什么」的印象。
- [一次点击的旅程](02-request-journey.md) → [一个数据包的旅程](03-packet-journey.md)：两条主链路的直觉版。
- [从标签到告警](04-tag-to-alert.md) → [AI 助手怎么工作](05-ai-assistant.md)：业务链路与 AI 能力的直觉版。
- [代码地图](06-code-map.md) → 本文：从「知道有什么」过渡到「知道去哪找」。

| 分区 | 什么时候读 | 读完得到什么 |
| --- | --- | --- |
| `getting-started/`（本区，00-07 篇） | 刚接触项目，或需要给新人讲清一个概念 | 心智模型：知道有什么、大致怎么运转 |
| `explanation/` | 准备改这块代码、或要为一个设计决策做判断 | 取舍与理由：为什么这样分层、这样存储、这样降级 |
| `kernel/` | 要改抓包数据通路，或排查「内核态收不到包」 | 内存布局、环形队列、批处理与背压细节 |
| `how-to/` | 手里有一个具体任务，需要照着做完 | 可执行的步骤清单与验证方法 |
| `tutorials/` | 想完整跑通一条业务链路（流量 → 标签 → 告警 → 通知 → AI） | 一条被验证过的端到端路径 |
| `docs/generated/` | 需要确切的字段名、接口出入参、配置项、枚举取值 | 与代码逐行一致的明细参考 |

两点使用习惯值得提前养成：

- **`docs/generated/` 是代码派生的参考，不要手改。** 它由生成器写入，每个文件都带「请勿编辑」标记；要改内容就去改源码、迁移 SQL 或包注释，再重新生成。
- **`explanation/` 是深入层。** 读不懂不是你的问题，而是缺了前置直觉——回到本区 00-06 各篇对应主题重读，通常比在原地反复读说明层更快。

---

## 7. 两条最短路径

### 7.1 只想快速上手（目标是「能用」）

```text
部署一篇（Compose 或 Linux 开发环境）
        ↓
教程 01 接入流量  →  教程 03 第一个标签  →  教程 05 第一条风险规则  →  教程 06 告警渠道
```

对应的四篇：[接入流量](../tutorials/01-ingest-traffic.md)、[第一个标签](../tutorials/03-first-tag.md)、[第一条风险规则](../tutorials/05-first-risk-rule.md)、[告警渠道](../tutorials/06-alert-channel.md)。

这条路径不要求你理解分层与存储，只要求跟着做完就能看到「流量进得来、标签打得对、告警发得出」。中途卡住时再回来查第 5 节的表格。

### 7.2 准备长期维护（目标是「敢改」）

```text
06 代码地图 → 后端分层架构 → 请求链路与访问控制 → 领域模型
        ↓
流量数据与查询 → 前端应用架构 → 构建、发布与质量门禁
        ↓
按需专项：采集链路 / AI 运行时 / 标签引擎 / 内核抓包
```

这条路径上的七篇依次是：[代码地图](06-code-map.md)、[后端分层架构](../explanation/backend-architecture.md)、[请求链路与访问控制](../explanation/request-access-control.md)、[领域模型](../explanation/domain-model.md)、[流量数据与查询](../explanation/traffic-data-and-query.md)、[前端应用架构](../explanation/frontend-architecture.md)、[构建、发布与质量门禁](../explanation/build-release-and-quality.md)。

这条路径的重点是**边界**：知道哪一层能依赖哪一层、哪些字段加密、哪些表只追加不删除、提交前必须跑什么。这些边界比记住具体函数名更有长期价值。

---

## 8. 下一步读什么

如果你只打算再读一篇，就读 [系统总览](../explanation/system-overview.md)：它把进程、存储、两条数据流、失败模式与首版边界压在一页里，是本套文档里信息密度最高的一篇，也是之后每次迷路时最值得回来的地方。

入门阶段到这里就结束了。后面不需要一次读完所有文档——遇到问题时能快速定位到正确的那一篇，比通读更接近「熟悉这个项目」的状态。

祝你读得顺利，改得安心。
