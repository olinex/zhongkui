import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig } from "vitepress";
import type { DefaultTheme } from "vitepress";
import type { BuildInfo, FilingConfig, FilingRecord, VersionSwitcherConfig } from "./theme/types";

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

// 载入 docs/.env.<mode>（与 web 的 .env.development 对齐）：VitePress 的配置在 Node 端执行，
// 不会像浏览器侧那样自动读取 .env 文件，故用 Node 内置能力显式载入，
// 使直接执行 `pnpm dev` 也能拿到本地默认值（如示例备案号）。
// 模式判定与 Vite 一致：build 为 production，其余按 development；已存在的同名环境变量优先，
// 因此 CI / 镜像构建仍可用环境变量覆盖。
const docsRoot = path.resolve(configDir, "..");
const envFile = path.resolve(
  docsRoot,
  `.env.${process.env.NODE_ENV === "production" ? "production" : "development"}`,
);
if (fs.existsSync(envFile)) {
  process.loadEnvFile(envFile);
}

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

// 备案信息（ICP / 公安备案）：只在构建期通过环境变量注入了备案号时才渲染页脚条目。
// 项目可能部署在内网，此时既不需要备案号，也不展示任何占位内容——DOCS_ICP_NUMBER 等
// 变量为空时 records 为空数组，主题据此整块不渲染。
const ICP_QUERY_URL = "https://beian.miit.gov.cn/";
// 公安备案查询地址以备案号中的数字部分作为 code 参数
const POLICE_QUERY_PREFIX = "https://beian.mps.gov.cn/#/query/webSearch?code=";

// queryURL 取环境变量里的查询链接：缺省或不是 http(s) 时回落官方查询入口，
// 避免把非法配置渲染成点不开的链接。
function queryURL(value: string | undefined, fallback: string): string {
  const url = (value || "").trim();
  return /^https?:\/\//i.test(url) ? url : fallback;
}

// resolveFiling 把环境变量解析为页脚备案条目：备案号为空即视为该条目未配置，整条丢弃。
function resolveFiling(): FilingConfig {
  const records: FilingRecord[] = [];

  const icpNumber = (process.env.DOCS_ICP_NUMBER || "").trim();
  if (icpNumber) {
    records.push({
      label: "ICP 备案号",
      number: icpNumber,
      url: queryURL(process.env.DOCS_ICP_URL, ICP_QUERY_URL),
    });
  }

  const policeNumber = (process.env.DOCS_POLICE_NUMBER || "").trim();
  if (policeNumber) {
    const code = policeNumber.replace(/\D/g, "");
    records.push({
      label: "公安备案号",
      number: policeNumber,
      url: queryURL(process.env.DOCS_POLICE_URL, `${POLICE_QUERY_PREFIX}${code}`),
      // 公安备案要求备案号前展示警方徽标；路径由主题经 withBase 拼接站点 base
      icon: "/police.png",
    });
  }

  return { records };
}

// 构建标识（tag / commit）：与控制台共用 VITE_BUILD_* —— 同一次镜像构建（web.Dockerfile）
// 已把这对变量注入到同一个编译环境，文档站不再单独引入一套变量，避免两处取值漂移。
// 未注入时回落到与 web/build.config.ts 一致的默认值，保证产物里总能看到一组可读标识。
// 展示见 .vitepress/theme/BuildStamp.vue。
function resolveBuildInfo(): BuildInfo {
  return {
    tag: (process.env.VITE_BUILD_TAG || "").trim() || "dev",
    commit: (process.env.VITE_BUILD_COMMIT || "").trim() || "unknown",
  };
}

// 站点对外地址（协议 + 域名，如 https://example.com），用于生成 sitemap。
// 未设置时不产出 sitemap，避免把错误域名写进搜索引擎。
const siteOrigin = (process.env.DOCS_SITE_URL || "").trim().replace(/\/+$/, "");
// 部署子路径：VitePress 生成的 sitemap 路径不含 base，需在此补上，
// 保证 sitemap 中的 URL 与实际访问地址一致（如 /docs/curated/...）。
const basePath = (process.env.DOCS_BASE || "/").replace(/\/+$/, "");
const sitemapConfig = siteOrigin
  ? {
      sitemap: {
        hostname: siteOrigin,
        // item.url 是不带前导斜杠的页面相对路径，拼接时统一补成「base + / + 路径」。
        transformItems: (items: any[]) =>
          items.map((item) => ({
            ...item,
            url: `${basePath}/${item.url.replace(/^\/+/, "")}`,
          })),
      },
    }
  : {};

export default defineConfig({
  lang: "zh-CN",
  title: "zhongkui 文档",
  description: "网络流量采集、标签计算与风险告警平台",
  // 部署到子路径时通过 DOCS_BASE 覆盖，例如 DOCS_BASE=/zhongkui/ scripts/docs.sh build
  base: process.env.DOCS_BASE || "/",
  // sitemap 由 VitePress 按页面结构自动生成，文档站无需在别处维护 URL 清单。
  ...sitemapConfig,
  cleanUrls: true,
  markdown: {
    config: (md) => {
      // Mermaid 围栏不交给 Shiki：Shiki 的 mermaid 语法只做代码高亮，不会画图。
      // 这里把围栏转成全局 <Mermaid> 组件，由客户端按当前明暗主题渲染 SVG。
      const defaultFence = md.renderer.rules.fence;
      md.renderer.rules.fence = (tokens, idx, options, env, self) => {
        const token = tokens[idx];
        const language = token.info.trim().split(/\s+/)[0];
        if (language === "mermaid") {
          return `<Mermaid code="${encodeURIComponent(token.content)}"></Mermaid>\n`;
        }
        return defaultFence
          ? defaultFence(tokens, idx, options, env, self)
          : self.renderToken(tokens, idx, options);
      };
    },
  },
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
    // 版本切换、备案信息与构建标识是主题扩展字段（类型见 .vitepress/theme/types.ts），
    // 故整体断言为默认主题配置。
    versionSwitcher: resolveVersionSwitcher(),
    filing: resolveFiling(),
    buildInfo: resolveBuildInfo(),
  } as DefaultTheme.Config,
});
