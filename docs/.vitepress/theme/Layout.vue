<script setup lang="ts">
import DefaultTheme from "vitepress/theme";
import FilingRecords from "./FilingRecords.vue";
import SidebarToggle from "./SidebarToggle.vue";
import VersionSwitcher from "./VersionSwitcher.vue";

// 沿用默认主题布局，只追加三处：侧边栏收起把手、左侧导航栏顶部的版本切换入口、
// 页面底部的备案信息条（后两者按构建期配置自行决定是否渲染）。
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
    <!-- 默认主题的页脚在有侧边栏的文档页会被隐藏，备案信息改由布局底部插槽承载，
         保证任何页面（含首页与 404）都可见。 -->
    <template #layout-bottom>
      <FilingRecords />
    </template>
  </Layout>
</template>
