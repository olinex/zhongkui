<script setup lang="ts">
import { computed } from "vue";
import { useData } from "vitepress";
import type { DefaultTheme } from "vitepress";
import type { FilingConfig } from "./types";

// themeConfig.filing 是构建期注入的扩展字段，VitePress 默认主题类型未声明它。
const { theme } = useData();
const records = computed(
  () => (theme.value as DefaultTheme.Config & { filing?: FilingConfig }).filing?.records ?? [],
);
</script>

<template>
  <!-- 备案信息：未注入备案号时 records 为空，整块不渲染（内网部署无备案信息，也不留占位）。 -->
  <footer v-if="records.length > 0" class="zk-filing-records">
    <a
      v-for="record in records"
      :key="record.number"
      class="zk-filing-records__link"
      :href="record.url"
      target="_blank"
      rel="noopener noreferrer"
    >
      {{ record.label }}：{{ record.number }}
    </a>
  </footer>
</template>

<style scoped>
/* 站点底部备案条：靠右单行，窄屏自动换行。左侧导航栏是 position: fixed 且铺满视口高度，
   居中的备案链接会被它压住，故一律靠右对齐、只占侧边栏右侧的可见区域。
   颜色与字号全部取 VitePress 主题变量，明暗自动适配。 */
.zk-filing-records {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 4px 16px;
  padding: 16px 24px;
  border-top: 1px solid var(--vp-c-gutter);
  background-color: var(--vp-c-bg);
  color: var(--vp-c-text-3);
  font-size: 12px;
  line-height: 20px;
}

@media (min-width: 768px) {
  .zk-filing-records {
    padding: 16px 32px;
  }
}

.zk-filing-records__link {
  color: inherit;
  text-decoration: none;
  transition: color 0.2s;
}

.zk-filing-records__link:hover {
  color: var(--vp-c-brand-1);
  text-decoration: underline;
  text-underline-offset: 2px;
}
</style>
