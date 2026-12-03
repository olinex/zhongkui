// 侧边栏收起状态的持久化。主题入口（尽早恢复，减少刷新时的展开闪现）
// 与切换按钮共用同一份键名与类名，故单独成模块，避免两处各写一份字面量。

const STORAGE_KEY = "zk-docs-sidebar-collapsed";
const COLLAPSED_CLASS = "zk-sidebar-collapsed";

// isSidebarCollapsed 读取上次的收起状态；localStorage 不可用（隐私模式）时按展开处理。
export function isSidebarCollapsed(): boolean {
  try {
    return window.localStorage.getItem(STORAGE_KEY) === "1";
  } catch {
    return false;
  }
}

// applySidebarCollapsed 把收起状态写到 <html> 的类名上，布局变化见 SidebarToggle.vue 的全局样式块。
export function applySidebarCollapsed(collapsed: boolean): void {
  document.documentElement.classList.toggle(COLLAPSED_CLASS, collapsed);
}

// saveSidebarCollapsed 记录本次状态；写入失败只影响下次刷新的默认值。
export function saveSidebarCollapsed(collapsed: boolean): void {
  try {
    window.localStorage.setItem(STORAGE_KEY, collapsed ? "1" : "0");
  } catch {
    // 忽略：本次会话内的收起仍然生效
  }
}
