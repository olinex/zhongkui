<script setup lang="ts">
import { computed } from "vue";
import { useData, withBase } from "vitepress";
import type { DefaultTheme } from "vitepress";
import type { FilingConfig } from "./types";

// themeConfig.filing 是构建期注入的扩展字段，VitePress 默认主题类型未声明它。
const { theme } = useData();
const records = computed(
  () => (theme.value as DefaultTheme.Config & { filing?: FilingConfig }).filing?.records ?? [],
);
</script>

<template>
  <!-- 备案信息：未注入备案号时 records 为空，整块不渲染（内网部署无备案信息，也不留占位）。
       外框（边框 / 底色 / 内外间距）由布局底栏承载，这里只负责链接本身。 -->
  <nav v-if="records.length > 0" class="zk-filing-records">
    <a
      v-for="record in records"
      :key="record.number"
      class="zk-filing-records__link"
      :href="record.url"
      target="_blank"
      rel="noopener noreferrer"
    >
      <img
        v-if="record.icon"
        class="zk-filing-records__icon"
        :src="withBase(record.icon)"
        width="36"
        height="40"
        alt=""
        aria-hidden="true"
      />
      <span>{{ record.label }}：{{ record.number }}</span>
    </a>
  </nav>
</template>

<style scoped>
.zk-filing-records {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  color: var(--vp-c-text-3);
  font-size: 12px;
  line-height: 20px;
}

.zk-filing-records__link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: inherit;
  text-decoration: none;
  transition: color 0.2s;
}

/* 警方徽标：随字号等比缩放，保持原始宽高比，不参与挤压 */
.zk-filing-records__icon {
  width: auto;
  height: 1.5em;
  flex: 0 0 auto;
}

.zk-filing-records__link:hover {
  color: var(--vp-c-brand-1);
  text-decoration: underline;
  text-underline-offset: 2px;
}
</style>
