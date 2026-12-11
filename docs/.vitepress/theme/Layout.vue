<script setup lang="ts">
import DefaultTheme from "vitepress/theme";
import BuildStamp from "./BuildStamp.vue";
import FilingRecords from "./FilingRecords.vue";
import SidebarToggle from "./SidebarToggle.vue";
import VersionSwitcher from "./VersionSwitcher.vue";

// 沿用默认主题布局，只追加三处：侧边栏收起把手、左侧导航栏顶部的版本切换入口、
// 页面底栏（备案信息与构建标识，两者按构建期配置自行决定是否渲染）。
const { Layout } = DefaultTheme;
</script>

<template>
  <Layout>
    <template #layout-top>
      <SidebarToggle />
    </template>
    <template #sidebar-nav-before>
      <VersionSwitcher />
    </template>
    <!-- 默认主题的页脚在有侧边栏的文档页会被隐藏，底栏改由布局底部插槽承载，
         保证任何页面（含首页与 404）都可见。 -->
    <template #layout-bottom>
      <footer class="zk-site-footer">
        <FilingRecords />
        <BuildStamp />
      </footer>
    </template>
  </Layout>
</template>

<style scoped>
/* 站点底栏：左侧导航栏是 position: fixed 且铺满视口高度，居中的内容会被它压住，
   故整行靠右排列——备案信息在左、构建标识在最右，窄屏自动换行。
   颜色与字号取 VitePress 主题变量，明暗自动适配。 */
.zk-site-footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 4px 16px;
  padding: 16px 24px;
  border-top: 1px solid var(--vp-c-gutter);
  background-color: var(--vp-c-bg);
}

@media (min-width: 768px) {
  .zk-site-footer {
    padding: 16px 32px;
  }
}
</style>
