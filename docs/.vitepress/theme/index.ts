import type { Theme } from "vitepress";
import DefaultTheme from "vitepress/theme";
import Layout from "./Layout.vue";
import Mermaid from "./Mermaid.vue";
import { applySidebarCollapsed, isSidebarCollapsed } from "./sidebar";
import "./mermaid.css";

// 客户端启动即恢复侧边栏收起状态：静态页首次渲染时侧边栏是展开的，
// 若等切换组件挂载后再收起，会在刷新时闪一下展开态。
if (typeof window !== "undefined") {
  applySidebarCollapsed(isSidebarCollapsed());
}

// 自定义主题只做布局插槽扩展，其余外观、组件与行为全部沿用默认主题。
export default {
  extends: DefaultTheme,
  Layout,
  enhanceApp({ app }) {
    app.component("Mermaid", Mermaid);
  },
} satisfies Theme;
