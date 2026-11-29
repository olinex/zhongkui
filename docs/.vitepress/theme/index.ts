import type { Theme } from "vitepress";
import DefaultTheme from "vitepress/theme";
import Layout from "./Layout.vue";

// 自定义主题只做布局插槽扩展，其余外观、组件与行为全部沿用默认主题。
export default {
  extends: DefaultTheme,
  Layout,
} satisfies Theme;
