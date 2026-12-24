<template>
  <central-layout>
    <template #prepend>
      <app-header />
    </template>
    <template #body>
      <!-- 无权限说明页：路由守卫在导航登记的页面权限点不满足时重定向至此，
           使「侧边栏按权限隐藏的页面」手输 URL 也得到明确说明而非渲染注定失败的页面 -->
      <v-empty-state
        icon="mdi-shield-lock-outline"
        color="warning"
        :title="$t('page.forbidden.title')"
        :text="$t('page.forbidden.hint')"
      >
        <template #actions>
          <v-btn variant="text" @click="goBackPrevious">
            {{ $t("action.backPrevious") }}
          </v-btn>
          <v-btn variant="text" :to="{ name: 'Home', params: { language: appStore.language } }">
            {{ $t("action.backHome") }}
          </v-btn>
        </template>
      </v-empty-state>
    </template>
  </central-layout>
</template>

<route lang="yaml">
name: "403"
meta:
  title: title.err403
  requiresAuth: true
  requiresPerm: false
</route>

<script setup lang="ts" name="forbidden">
import router from "@/router";
import { useAppStore } from "@/stores/app";

const appStore = useAppStore();

// goBackPrevious 返回上一级：回到进入本页前所处的页面（守卫以 next(location) 中止原导航，
// 该历史记录即用户手动访问越权页面前所在的页面）。直接用 URL 打开本页时无历史可回退，
// 此时退化为回到首页，避免按钮点击后无响应或把用户带出应用。
const goBackPrevious = () => {
  const state = window.history.state as { back?: string | null } | null;
  if (state?.back) {
    router.back();
    return;
  }
  router.push({ name: "Home", params: { language: appStore.language } });
};
</script>
