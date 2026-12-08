// 站点构建期配置的类型：由 docs/.vitepress/config.mts（构建期注入）与主题组件共用。

// FilingRecord 是一条备案信息：备案号与其查询链接。
export interface FilingRecord {
  // Label 是备案类型名称，直接展示在链接前，如「ICP 备案号」。
  label: string;
  // Number 是备案号原文，如「京ICP备2026000000号-1」。
  number: string;
  // URL 是该备案的查询链接；未单独配置时回落官方查询入口。
  url: string;
  // Icon 是备案号前的徽标路径（站点绝对路径，渲染时经 withBase 拼接 base）；
  // 公安备案按规范展示警方徽标，为空表示该项不需要徽标。
  icon?: string;
}

// FilingConfig 是构建期注入到 themeConfig.filing 的备案信息。
// 项目可能部署在内网，未注入备案号时 Records 为空，主题不渲染该区块、也不展示占位。
export interface FilingConfig {
  records: FilingRecord[];
}

// BuildInfo 是与一次构建对应的版本 tag 与 git commit，构建期注入到 themeConfig.buildInfo。
// 与控制台页面角落的构建标识同源（同一次镜像构建注入同一组值），供线上排障时核对产物版本。
export interface BuildInfo {
  // Tag 是构建 tag，如 v1.2.3；未注入时为 dev。
  tag: string;
  // Commit 是 git commit（短哈希）；未注入时为 unknown。
  commit: string;
}

// VersionSwitcherConfig 是构建期注入到 themeConfig.versionSwitcher 的开关与地址配置。
export interface VersionSwitcherConfig {
  // Enabled 为 false 时主题不渲染版本下拉框，也不请求清单。
  enabled: boolean;
  // URL 是 versions.json 的运行时地址：完整 URL 与 / 开头的站点绝对路径原样使用，
  // 其余按站点 base 拼接（默认 versions.json 位于文档站根目录）。
  url: string;
  // Current 是当前构建对应的版本标识，用于在下拉框中选中当前项；为空时选中 latest 项。
  current?: string;
}

// VersionEntry 是 versions.json 中的一条版本记录。
export interface VersionEntry {
  // Label 是下拉框展示名。
  label: string;
  // Href 是该版本文档的站点绝对路径或完整 URL；历史版本页面 base 不同，故不允许相对路径。
  href: string;
  // Version 是版本标识，与 DOCS_VERSION 对应。
  version?: string;
  // Latest 标记最新版本，未指定 DOCS_VERSION 时作为默认选中项。
  latest?: boolean;
}

// VersionFile 是 versions.json 的顶层结构。
export interface VersionFile {
  versions?: VersionEntry[];
}
