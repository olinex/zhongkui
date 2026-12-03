<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { applySidebarCollapsed, isSidebarCollapsed, saveSidebarCollapsed } from "./sidebar";

// 侧边栏收起状态：先按默认展开渲染，挂载后恢复上次选择，
// 避免服务端预渲染结果与首次渲染不一致。布局变化由 <html> 上的
// zk-sidebar-collapsed 类驱动（见下方全局样式块），故此处只维护交互状态。
const collapsed = ref(false);

watch(collapsed, (value) => {
  applySidebarCollapsed(value);
  saveSidebarCollapsed(value);
});

onMounted(() => {
  collapsed.value = isSidebarCollapsed();
});

const label = computed(() => (collapsed.value ? "展开导航" : "收起导航"));
</script>

<template>
  <!-- 侧边栏收起 / 展开把手：展开时贴内容区左上角，收起后回到视口左侧，
       只在侧边栏常驻的桌面断点出现（小屏由默认主题的抽屉承载）。 -->
  <button
    type="button"
    class="zk-sidebar-toggle"
    :title="label"
    :aria-label="label"
    :aria-expanded="!collapsed"
    aria-controls="VPSidebarNav"
    @click="collapsed = !collapsed"
  >
    <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">
      <path
        d="M10 3 5 8l5 5"
        fill="none"
        stroke="currentColor"
        stroke-width="1.6"
        stroke-linecap="round"
        stroke-linejoin="round"
      />
    </svg>
  </button>
</template>

<style scoped>
/* 摆放位置：让出常驻侧边栏的宽度，落在内容区左上角。
   纵向与 VPLocalNav（「本页导航」那一行）垂直居中对齐：该行高 48px
   （上下内边距 12 / 11px + 24px 行高 + 1px 下边框），故 24px 的把手
   偏移 (48 - 24) / 2 = 12px；1280px 以上该行隐藏时，把手同样贴在
   导航栏下方的留白里。 */
.zk-sidebar-toggle {
  position: fixed;
  top: calc(var(--vp-nav-height) + 12px);
  left: calc(var(--vp-sidebar-width) + 8px);
  z-index: var(--vp-z-index-nav);
  display: none;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: 1px solid var(--vp-c-divider);
  border-radius: 6px;
  background-color: var(--vp-c-bg);
  color: var(--vp-c-text-3);
  transition: color 0.2s, background-color 0.2s, border-color 0.2s;
}

.zk-sidebar-toggle:hover {
  border-color: var(--vp-c-brand-1);
  background-color: var(--vp-c-bg-soft);
  color: var(--vp-c-text-1);
}

.zk-sidebar-toggle:focus-visible {
  outline: 2px solid var(--vp-c-brand-1);
  outline-offset: 2px;
}

/* 大屏内容区左右有留白，把手跟随内容区的左边界 */
@media (min-width: 1440px) {
  .zk-sidebar-toggle {
    left: calc((100vw - var(--vp-layout-max-width)) / 2 + var(--vp-sidebar-width) + 8px);
  }
}

/* 侧边栏只在桌面断点常驻 */
@media (min-width: 960px) {
  .zk-sidebar-toggle {
    display: flex;
  }
}

@media (prefers-reduced-motion: reduce) {
  .zk-sidebar-toggle {
    transition: none;
  }
}
</style>

<style>
/* 收起态：隐藏固定侧边栏，并让内容区吃掉原先让给侧边栏的左内边距
   （与默认主题 .VPContent 的两个断点一一对应）。类名加在 <html> 上，
   故只能写在全局样式块里；选择器权重高于同名的 scoped 规则，
   收起时把手一并回到视口左侧、箭头翻转指向右侧。 */
@media (min-width: 960px) {
  html.zk-sidebar-collapsed .VPSidebar {
    display: none;
  }

  html.zk-sidebar-collapsed .VPContent.has-sidebar {
    padding-left: 0;
  }

  html.zk-sidebar-collapsed .zk-sidebar-toggle {
    left: 8px;
  }

  html.zk-sidebar-collapsed .zk-sidebar-toggle svg {
    transform: rotate(180deg);
  }
}

@media (min-width: 1440px) {
  html.zk-sidebar-collapsed .VPContent.has-sidebar {
    padding-left: calc((100vw - var(--vp-layout-max-width)) / 2);
  }
}
</style>
