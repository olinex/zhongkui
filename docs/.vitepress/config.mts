import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig } from "vitepress";
import type { DefaultTheme } from "vitepress";
import type { VersionSwitcherConfig } from "./theme/types";

// 文档站点直接以 docs/ 为根：nav.json 与 index.md 均由 zki create docs 生成，
// 侧边栏只从 nav.json 读取，避免在站点配置里维护第二份导航清单。
// 多版本文档为可选能力：开关与清单约定见 resolveVersionSwitcher 与 .vitepress/theme/。

// NavItem 对应 nav.json 中的一条文档项。
interface NavItem {
  title: string;
  summary: string;
  output: string;
  category: string;
  /** 侧边栏父分类；为空表示直接挂在分区下。 */
  group?: string;
  source: string;
  roles: string[];
  owner: string;
}

// NavSection 对应 nav.json 中的一个导航分区。
interface NavSection {
  key: string;
  label: string;
  items: NavItem[];
}

// NavFile 是 nav.json 的顶层结构。
interface NavFile {
  generatedBy: string;
  sections: NavSection[];
}

const configDir = path.dirname(fileURLToPath(import.meta.url));
const nav = JSON.parse(
  fs.readFileSync(path.resolve(configDir, "../nav.json"), "utf8"),
) as NavFile;

// linkOf 把 nav.json 中的 docs 相对路径转换为站点路由（去掉 .md 后缀）。
// cleanUrls 下 index.md 对应所在目录的路由，而不是 .../index，否则会 404。
function linkOf(output: string): string {
  const route = output.replace(/\.md$/, "");
  const withSlash = route.startsWith("/") ? route : `/${route}`;
  if (withSlash === "/index") return "/";
  if (withSlash.endsWith("/index")) {
    return withSlash.slice(0, -"/index".length) + "/";
  }
  return withSlash;
}

// sidebarOf 由 nav.json 生成侧边栏：首项固定为总目录，其余按分区分组，
// 参考分区默认折叠，避免上百篇参考页淹没教程与指南。
function sidebarOf(): DefaultTheme.SidebarItem[] {
  const groups: DefaultTheme.SidebarItem[] = nav.sections.map((section) => ({
    text: section.label,
    collapsed: section.key === "reference",
    items: itemsOf(section.items),
  }));
  return [{ text: "文档总目录", link: "/" }, ...groups];
}

// itemsOf 把连续同名的 group 条目收拢为一个父分类，其余条目直接挂在分区下。
// 分组依据完全来自 nav.json，避免在站点配置里维护第二份导航清单。
function itemsOf(items: NavItem[]): DefaultTheme.SidebarItem[] {
  const out: DefaultTheme.SidebarItem[] = [];
  let i = 0;
  while (i < items.length) {
    const current = items[i];
    if (!current.group) {
      out.push({ text: current.title, link: linkOf(current.output) });
      i += 1;
      continue;
    }
    const children: DefaultTheme.SidebarItem[] = [];
    while (i < items.length && items[i].group === current.group) {
      children.push({ text: items[i].title, link: linkOf(items[i].output) });
      i += 1;
    }
    out.push({ text: current.group, collapsed: children.length > 8, items: children });
  }
  return out;
}

// VitePress 会给内部链接套上 base（/docs/ 下 "/" 会变成 "/docs/"），且仅凭
// target="_blank" 无法绕过（normalizeLink 只按协议判断外部链接）。
// 因此默认使用相对 base 的 /console，由 nginx 302 到控制台根路径；
// 若控制台在独立域名，可通过 DOCS_CONSOLE_URL 传完整 URL。
// 本地 dev 未设置 DOCS_CONSOLE_URL 时不渲染该入口，避免指向文档站自身的 404。
const consoleURL = process.env.DOCS_CONSOLE_URL;
const consoleNav: DefaultTheme.NavItem[] = consoleURL
  ? [
      {
        text: "管理控制台",
        link: consoleURL,
        target: "_blank",
        rel: "noopener",
      },
    ]
  : [];

// 多版本文档开关：DOCS_MULTI_VERSION 显式开/关（1/true/on/yes 与 0/false/off/no），
// 未设置时以 docs/public/versions.json 是否存在自动判定。
// 关闭时主题不渲染版本下拉框、也不请求清单；开启后由页面在客户端下载清单，
// 清单不可下载或没有合法版本项时同样隐藏下拉框。
function resolveVersionSwitcher(): VersionSwitcherConfig {
  const flag = (process.env.DOCS_MULTI_VERSION || "").trim().toLowerCase();
  const explicit = ["1", "true", "on", "yes"].includes(flag)
    ? true
    : ["0", "false", "off", "no"].includes(flag)
      ? false
      : undefined;
  return {
    enabled:
      explicit ??
      fs.existsSync(path.resolve(configDir, "../public/versions.json")),
    // 默认取当前构建 base 下的 versions.json；多版本部署时用 DOCS_VERSIONS_URL 指向共享清单，
    // 让历史版本页面也能看到后续新增的版本。
    url: (process.env.DOCS_VERSIONS_URL || "").trim() || "versions.json",
    // DOCS_VERSION 与清单中的 version 匹配即选中；为空时选中 latest 项。
    current: (process.env.DOCS_VERSION || "").trim() || undefined,
  };
}

export default defineConfig({
  lang: "zh-CN",
  title: "zhongkui 文档",
  description: "网络流量采集、标签计算与风险告警平台",
  // 部署到子路径时通过 DOCS_BASE 覆盖，例如 DOCS_BASE=/zhongkui/ scripts/docs.sh build
  base: process.env.DOCS_BASE || "/",
  cleanUrls: true,
  // 镜像构建上下文不含 .git，无法读取提交时间，通过 DOCS_LAST_UPDATED=false 关闭
  lastUpdated: process.env.DOCS_LAST_UPDATED !== "false",
  // 模板含占位符与起草须知，只用于写作，不进入站点。
  srcExclude: ["templates/**"],
  themeConfig: {
    nav: [
      ...consoleNav,
      { text: "开始使用", link: "/curated/tutorials/linux-dev" },
      { text: "核心概念", link: "/curated/explanation/system-overview" },
      { text: "参考", link: "/generated/reference/" },
    ],
    sidebar: sidebarOf(),
    outline: { level: [2, 3], label: "本页导航" },
    search: { provider: "local" },
    editLink: {
      pattern: "https://gitee.com/olinex/zhongkui/edit/master/docs/:path",
      text: "在 Gitee 上编辑此页",
    },
    docFooter: { prev: "上一篇", next: "下一篇" },
    lastUpdatedText: "最后更新",
    returnToTopLabel: "回到顶部",
    sidebarMenuLabel: "目录",
    darkModeSwitchLabel: "主题",
    footer: {
      message: "Apache-2.0 许可",
      copyright: "Copyright 2026 The zhongkui Authors",
    },
    // 版本切换是主题扩展字段（类型见 .vitepress/theme/types.ts），故整体断言为默认主题配置。
    versionSwitcher: resolveVersionSwitcher(),
  } as DefaultTheme.Config,
});
