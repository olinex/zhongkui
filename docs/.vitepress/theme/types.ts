// 版本切换相关类型：由 docs/.vitepress/config.mts（构建期注入）与主题组件共用。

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
