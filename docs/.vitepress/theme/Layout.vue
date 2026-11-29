<script setup lang="ts">
import DefaultTheme from "vitepress/theme";
import VersionSwitcher from "./VersionSwitcher.vue";

// 沿用默认主题布局，只在左侧导航栏顶部追加版本切换入口；
// 是否渲染由 VersionSwitcher 按构建期开关与清单可用性自行决定。
const { Layout } = DefaultTheme;
</script>

<template>
  <Layout>
    <template #sidebar-nav-before>
      <VersionSwitcher />
    </template>
  </Layout>
</template>
