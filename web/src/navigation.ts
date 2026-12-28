// navigation.ts
// 共享的侧边栏导航配置（侧边栏与首页快速开始选择器的单一事实来源）。
// 链接标题为 i18n 键（navbar.*）；导航目标为路由名 + 参数。

import { Perm } from "@/perms";
import { FEATURE_AI } from "@/stores/features";
import { SYSTEM_TENANT } from "@/stores/local";

import type { NavPerm } from "@/perms";

// 权限点定义（object / act）来自 @/perms 的单一清单，此处仅转出类型供调用方使用。
export type { NavPerm };

// RequiredPerm 导航项所需权限点：单个权限点，或权限点数组（数组表示「任一命中」即可）。
// 后者用于同时承载多个数据范围的页面（如知识库的租户范围与系统共享范围分属不同权限点，
// 只持有系统范围的只读角色仍应看到入口）。
export type RequiredPerm = NavPerm | NavPerm[];

// NavChild 单个导航子项（侧边栏的具体页面入口）。
export interface NavChild {
  title: string;
  icon: string;
  routeName: string;
  params?: Record<string, string>;
  // 是否受租户影响：为 true 时在侧边栏子项上叠加 Tenant 标识，
  // 指明该页面随租户切换而变化；false 或缺省表示与租户无关
  tenantScoped?: boolean;
  // 所属功能开关键：设置后该子项随对应功能开关（关闭时）置为不可用态，但仍展示
  feature?: string;
  // 所需权限点：设置后该子项仅在当前用户具备该权限时可见（数组为「任一命中」）
  perm?: RequiredPerm;
  // 平台级入口：仅系统租户下展示与可访问。内置系统用户组的 p 行物化在 nsp="*"，
  // 持有系统角色的成员在任意租户下权限判定均通过，故平台级资源入口必须额外按当前
  // 租户判定，否则在普通租户界面会展示出该租户下不可用的入口
  systemOnly?: boolean;
}

// NavGroup 导航分组（侧边栏的一级分组，含其下的导航子项）。
export interface NavGroup {
  title: string;
  icon: string;
  value: string;
  childrens: NavChild[];
  // 所属功能开关键：设置后该分组随对应功能开关（关闭时）置为不可用态，但仍展示
  feature?: string;
  // 开通入口：该功能不可用时引导用户前往执行开通的页面（路由名）。该路由须是导航中
  // 既有登记的页面，其标题与所需权限由 navChildByRoute 解析，避免二次声明标题/权限字面量；
  // 缺省表示该功能无页面级开通入口（如依赖配置文件的能力），此时「功能不可用」页不展示引导
  activationRoute?: string;
}

// NavBadgeKind 导航项标识的种类：lock 表示功能不可用，tenant 表示该页面受租户影响。
export type NavBadgeKind = "lock" | "tenant";

// navigationGroups 侧边栏导航的完整分组声明。
export const navigationGroups: NavGroup[] = [
  {
    title: "navbar.tagEvent.self",
    icon: "mdi-tag-multiple",
    value: "tagEvent",
    childrens: [
      {
        title: "navbar.tagEvent.tagRule",
        icon: "mdi-label",
        routeName: "Tag Rule List",
        tenantScoped: true,
        perm: Perm.tag.rule.list,
      },
      {
        title: "navbar.tagEvent.tagEventRule",
        icon: "mdi-alert-decagram",
        routeName: "Tag Event Rule List",
        tenantScoped: true,
        perm: Perm.tag.eventRule.list,
      },
      {
        title: "navbar.tagEvent.record",
        icon: "mdi-history",
        routeName: "Tag Event Record List",
        tenantScoped: true,
        perm: Perm.tag.record.list,
      },
    ],
  },
  {
    title: "navbar.traffic.self",
    icon: "mdi-wifi-marker",
    value: "traffic",
    childrens: [
      {
        title: "navbar.traffic.ipv4Tcp",
        icon: "mdi-ip-network",
        routeName: "Traffic List",
        params: { type: "ipv4-tcp" },
        tenantScoped: true,
        perm: Perm.traffic.ipv4Tcp.list,
      },
      {
        title: "navbar.traffic.ipv6Tcp",
        icon: "mdi-ip-network-outline",
        routeName: "Traffic List",
        params: { type: "ipv6-tcp" },
        tenantScoped: true,
        perm: Perm.traffic.ipv6Tcp.list,
      },
      {
        title: "navbar.traffic.httpTransport",
        icon: "mdi-web",
        routeName: "Traffic List",
        params: { type: "http-transport" },
        tenantScoped: true,
        perm: Perm.traffic.httpTransport.list,
      },
      {
        title: "navbar.traffic.http2Transport",
        icon: "mdi-web-sync",
        routeName: "Traffic List",
        params: { type: "http2-transport" },
        tenantScoped: true,
        perm: Perm.traffic.http2Transport.list,
      },
      {
        title: "navbar.traffic.apiAggregation",
        icon: "mdi-graph-outline",
        routeName: "Traffic Api Aggregation",
        tenantScoped: true,
        // API 元信息列表、页面汇总与 API 树分属不同权限点：任一命中即可见入口
        perm: [
          Perm.traffic.apiAggregation.metaList,
          Perm.traffic.apiAggregation.treeChildren,
          Perm.traffic.apiAggregation.summary,
        ],
      },
      {
        title: "navbar.traffic.fingerprint",
        icon: "mdi-fingerprint",
        routeName: "Traffic Fingerprint",
        tenantScoped: true,
        // 维度列表、汇总与标签统计分属三个权限点：任一命中即可见入口
        perm: [
          Perm.traffic.dimension.list,
          Perm.traffic.fingerprint.stats,
          Perm.traffic.dimension.summary,
        ],
      },
    ],
  },
  {
    title: "navbar.notification.self",
    icon: "mdi-bell-outline",
    value: "notification",
    childrens: [
      {
        title: "navbar.notification.channel",
        icon: "mdi-email-multiple",
        routeName: "Notification Channel List",
        tenantScoped: true,
        perm: Perm.notification.channel.list,
      },
      {
        title: "navbar.notification.target",
        icon: "mdi-account-arrow-right-outline",
        routeName: "Notification Target List",
        tenantScoped: true,
        perm: Perm.notification.target.list,
      },
      {
        title: "navbar.notification.group",
        icon: "mdi-account-group-outline",
        routeName: "Notification Group List",
        tenantScoped: true,
        perm: Perm.notification.group.list,
      },
      {
        title: "navbar.notification.template",
        icon: "mdi-file-document-edit-outline",
        routeName: "Notification Template List",
        tenantScoped: true,
        perm: Perm.notification.template.list,
      },
      {
        title: "navbar.notification.record",
        icon: "mdi-history",
        routeName: "Notification Record List",
        tenantScoped: true,
        perm: Perm.notification.record.list,
      },
    ],
  },
  {
    title: "navbar.ai.self",
    icon: "mdi-robot-outline",
    value: "ai",
    feature: FEATURE_AI,
    // AI 能力的开通入口：LLM 模型注册与档位绑定都在 LLM 配置页完成
    activationRoute: "Admin LLM Config",
    childrens: [
      {
        title: "navbar.ai.knowledge",
        icon: "mdi-book-open-variant",
        routeName: "AI Knowledge List",
        tenantScoped: true,
        // 知识库分「当前租户（可写）」与「系统知识库（只读共享）」两个分栏，两者权限点不同：
        // 租户报告读者只持有系统范围，若只按租户范围判定会连只读分栏一起隐藏
        perm: [Perm.ai.doc.list, Perm.ai.doc.systemList],
      },
      {
        title: "navbar.ai.memory",
        icon: "mdi-brain",
        routeName: "AI Memory List",
        tenantScoped: true,
        perm: Perm.ai.memory.list,
      },
      {
        title: "navbar.ai.skill",
        icon: "mdi-lightning-bolt-outline",
        routeName: "AI Skill List",
        tenantScoped: true,
        perm: Perm.ai.skill.list,
      },
      {
        title: "navbar.ai.periodicReport",
        icon: "mdi-file-chart-outline",
        routeName: "AI Periodic Report List",
        tenantScoped: true,
        perm: Perm.ai.periodicReport.planList,
      },
    ],
  },
  {
    title: "navbar.etl.self",
    icon: "mdi-timetable",
    value: "etl",
    // ETL 是全局资源（队列 / 任务 / 定时任务不按租户隔离），其权限点登记为
    // scope=system，只属于平台角色；租户角色不具备，故按权限点隐藏而非仅靠接口 403
    childrens: [
      {
        title: "navbar.etl.server",
        icon: "mdi-server",
        routeName: "ETL Server List",
        perm: Perm.etl.inspector.serverList,
      },
      {
        title: "navbar.etl.queue",
        icon: "mdi-timeline",
        routeName: "ETL Queue List",
        perm: Perm.etl.inspector.queueList,
      },
      {
        title: "navbar.etl.task",
        icon: "mdi-timetable",
        routeName: "ETL Task List",
        perm: Perm.etl.inspector.taskList,
      },
      {
        title: "navbar.etl.scheduler",
        icon: "mdi-calendar-clock",
        routeName: "ETL Scheduler List",
        perm: Perm.etl.inspector.schedulerList,
      },
    ],
  },
  {
    // 反馈闭环：标签 / 标签事件 / API 三个识别域子页，每个子页均含 L1 / L2 / L3 指标看板与
    // 识别反馈分区；通用指标明细浏览（指标序列）归属系统管理。
    title: "navbar.feedbackLoop.self",
    icon: "mdi-autorenew",
    value: "feedbackLoop",
    childrens: [
      {
        title: "navbar.feedbackLoop.tag",
        icon: "mdi-label",
        routeName: "Feedback Loop Tag",
        tenantScoped: true,
        // 指标看板与识别反馈分属不同权限点：任一命中即可见入口
        perm: [
          Perm.admin.metrics.summary,
          Perm.feedbackLoop.metrics.catalog,
          Perm.feedbackLoop.metrics.rollups,
          Perm.feedbackLoop.feedback.list,
        ],
      },
      {
        title: "navbar.feedbackLoop.risk",
        icon: "mdi-alert-decagram",
        routeName: "Feedback Loop Risk",
        tenantScoped: true,
        // 同上：各分区任一命中即可见入口
        perm: [
          Perm.admin.metrics.summary,
          Perm.feedbackLoop.metrics.catalog,
          Perm.feedbackLoop.metrics.rollups,
          Perm.feedbackLoop.feedback.list,
        ],
      },
      {
        title: "navbar.feedbackLoop.api",
        icon: "mdi-api",
        routeName: "Feedback Loop Api",
        tenantScoped: true,
        // 同上：各分区任一命中即可见入口
        perm: [
          Perm.admin.metrics.summary,
          Perm.feedbackLoop.metrics.catalog,
          Perm.feedbackLoop.metrics.rollups,
          Perm.feedbackLoop.feedback.list,
        ],
      },
    ],
  },
  {
    title: "navbar.admin.self",
    icon: "mdi-wrench",
    value: "admin",
    childrens: [
      {
        title: "navbar.admin.user",
        icon: "mdi-account",
        routeName: "Admin User List",
        // 用户按 owner_tenant 归属、并按当前租户的成员关系可见（租户自治后随租户变化）
        tenantScoped: true,
        perm: Perm.admin.user.list,
      },
      {
        title: "navbar.admin.role",
        icon: "mdi-shield-account",
        routeName: "Admin Role List",
        // 角色按 owner_tenant 归属裁剪：当前租户角色 + 共享内置角色
        tenantScoped: true,
        perm: Perm.admin.role.list,
      },
      {
        title: "navbar.admin.group",
        icon: "mdi-account-group",
        routeName: "Admin Group List",
        // 用户组按 owner_tenant 归属裁剪：当前租户用户组 + 共享内置用户组
        tenantScoped: true,
        perm: Perm.admin.group.list,
      },
      {
        title: "navbar.admin.tenant",
        icon: "mdi-tag-multiple",
        routeName: "Admin Tenant List",
        // 租户清单属平台级资源（对普通租户不可见），仅系统租户展示
        systemOnly: true,
        perm: Perm.admin.tenant.list,
      },
      {
        title: "navbar.admin.capturer",
        icon: "mdi-lan",
        routeName: "Admin Capturer List",
        // 采集器列表固定按 X-Tenant 裁剪，属租户隔离资源
        tenantScoped: true,
        perm: Perm.admin.capturer.list,
      },
      {
        title: "navbar.admin.llmConfig",
        icon: "mdi-robot-happy-outline",
        routeName: "Admin LLM Config",
        // 模型、档位绑定与行为参数均为平台级配置，仅系统租户展示
        systemOnly: true,
        perm: Perm.admin.llm.modelList,
      },
      {
        title: "navbar.datasource.self",
        icon: "mdi-database-import-outline",
        routeName: "Datasource List",
        tenantScoped: true,
        perm: Perm.datasource.list,
      },
      {
        title: "navbar.admin.systemStatus",
        icon: "mdi-server",
        routeName: "Admin System Status",
        // 服务与依赖状态反映平台进程，仅系统租户展示
        systemOnly: true,
        perm: Perm.admin.service.list,
      },
      {
        title: "navbar.admin.metrics",
        icon: "mdi-chart-timeline-variant",
        routeName: "Admin Metrics",
        // 指标清单 / 概览 / 时间序列均按请求租户过滤，属租户隔离资源
        tenantScoped: true,
        // 指标清单、概览与时间序列分属不同权限点：任一命中即可见入口
        perm: [Perm.admin.metrics.names, Perm.admin.metrics.summary, Perm.admin.metrics.timeseries],
      },
      {
        title: "navbar.admin.configSync",
        icon: "mdi-transit-connection-variant",
        routeName: "Admin Config Sync",
        // 变更通道与审计事件属平台级资源，仅系统租户展示
        systemOnly: true,
        perm: Perm.admin.configSync.list,
      },
    ],
  },
];

// filterNavigationByPerm 按权限点与平台级归属过滤导航：未声明 perm 的子项保留，判定不通过
// 的子项剔除，过滤后子项为空的分组整体丢弃。feature 过滤由调用方负责，本函数不做。
export function filterNavigationByPerm(
  groups: NavGroup[],
  can: (perm: NavPerm) => boolean,
  tenant: string,
): NavGroup[] {
  return groups
    .map((group) => {
      return {
        ...group,
        childrens: group.childrens.filter((child) => navChildAllowed(child, can, tenant)),
      };
    })
    .filter((group) => group.childrens.length > 0);
}

// navChildAllowed 判断导航子项在当前租户下是否可见且可访问：systemOnly 子项仅系统租户通过，
// 其余按声明的权限点判定。侧边栏、首页快速开始、路由守卫与「功能不可用」页共用本判定，
// 避免各处各自展开租户与权限条件而产生不一致。
export function navChildAllowed(
  child: NavChild,
  can: (perm: NavPerm) => boolean,
  tenant: string,
): boolean {
  if (child.systemOnly && tenant !== SYSTEM_TENANT) {
    return false;
  }
  return permAllowed(child.perm, can);
}

// permAllowed 判断导航项声明的权限点是否满足：未声明视为满足，数组按「任一命中」判定。
// 仅做权限点判定，不含平台级入口的租户条件（见 navChildAllowed）。
export function permAllowed(
  perm: RequiredPerm | undefined,
  can: (perm: NavPerm) => boolean,
): boolean {
  if (!perm) {
    return true;
  }
  return Array.isArray(perm) ? perm.some((item) => can(item)) : can(perm);
}

// featureGroupOf 按功能键取声明该功能的导航分组：功能展示名取该分组的标题，开通入口取
// 分组上的 activationRoute，供「功能不可用」说明页与侧边栏共用同一份声明。
export function featureGroupOf(key: string): NavGroup | undefined {
  return navigationGroups.find((group) => group.feature === key);
}

// featureOfRoute 取路由所属的功能键：子项自身声明的 feature 优先，否则继承所属分组；
// 未登记在导航中的路由（如错误页、说明页本身）返回 undefined。
export function featureOfRoute(routeName: string): string | undefined {
  for (const group of navigationGroups) {
    const child = group.childrens.find((item) => item.routeName === routeName);
    if (child) {
      return child.feature ?? group.feature;
    }
  }
  return undefined;
}

// navChildByRoute 按路由名取导航子项：用于把功能开通入口的路由名解析为标题与所需权限
// （开通入口本身已在导航中登记，避免标题与权限点的字面量二次声明）。
export function navChildByRoute(routeName: string): NavChild | undefined {
  for (const group of navigationGroups) {
    const child = group.childrens.find((item) => item.routeName === routeName);
    if (child) {
      return child;
    }
  }
  return undefined;
}

// permOfRoute 取该路由在导航声明中的权限点：与 featureOfRoute 同构，是「路由名 → 导航声明」
// 的解析入口，供路由守卫判断页面是否登记了页面级权限（返回 undefined 表示该页面未在导航
// 登记权限点，页面级判定无从展开，交由后端接口鉴权兜底）。
export function permOfRoute(routeName: string): RequiredPerm | undefined {
  return navChildByRoute(routeName)?.perm;
}

// navBadgeOf 解析导航项标识：功能不可用优先于受租户影响——页面既然已经不可用，再说明它是否
// 随租户变化已无意义，故两者同时命中时只返回 lock；均未命中时无标识。父级与子级共用此规则，
// 使其标识语义始终一致。
export function navBadgeOf(unavailable: boolean, tenantScoped: boolean): NavBadgeKind | undefined {
  if (unavailable) {
    return "lock";
  }
  return tenantScoped ? "tenant" : undefined;
}
