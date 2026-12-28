<template>
  <v-app :theme="appStore.theme">
    <router-view />
    <!-- 全局悬浮「直达底部」按钮：列表内容过高时出现，可拖动/临时关闭 -->
    <scroll-to-bottom-fab />
    <!-- 全局 AI 助手抽屉：登录后挂载在 v-app 内，跨路由常驻，会话不随导航丢失；
         未登录（登出或会话失效）时不挂载，避免抽屉残留在登录页等公开页面 -->
    <assistant-drawer v-if="userStore.valid" v-model="assistantStore.opened" />
    <v-snackbar-queue v-model="appStore.messages" />
  </v-app>
</template>

<script setup lang="ts" name="App">
import { useAppStore } from "./stores/app";
import { useAssistantStore } from "./stores/assistant";
import { useEnumsStore } from "./stores/enums";
import { useFeaturesStore } from "./stores/features";
import { useUserStore } from "./stores/user";
import { mitter } from "@/utils/mitter";

const appStore = useAppStore();
const userStore = useUserStore();
const assistantStore = useAssistantStore();

// 登录态失效（登出或会话清空）时同步复位抽屉开关：此时抽屉随即被卸载，
// 若不复位，重新登录后会被上一次的开启态直接弹出
watch(
  () => userStore.valid,
  (valid) => {
    if (!valid) {
      assistantStore.close();
    }
  },
);

onBeforeMount(() => {
  userStore.refreshEventOn(mitter);
});

// 页面重新可见时按需强制刷新功能开关：切换语言不再重建页面，长驻页面不会再有导航触发
// 刷新，若开关在后台被改动，页面会一直停留在旧状态；标签页重新聚焦时才发一次请求，
// 代价很低，可保证入口可用性与后端最新开关一致。
function onVisibilityChange(): void {
  if (document.visibilityState === "visible" && userStore.valid) {
    useFeaturesStore().load(true);
  }
}

onMounted(() => {
  // 应用启动时对初始语言全量预取枚举条目并缓存（已加载同语言时内部跳过）；
  // 枚举值空间仅后端进程重启才可能更新，按语言永久缓存，语言切换后惰性获取。
  useEnumsStore().prefetch(appStore.language);
  document.addEventListener("visibilitychange", onVisibilityChange);
});

onUnmounted(() => {
  userStore.refreshEventOff(mitter);
  document.removeEventListener("visibilitychange", onVisibilityChange);
});
</script>
