<script setup lang="ts">
import { computed } from "vue";
import { useData } from "vitepress";
import type { DefaultTheme } from "vitepress";
import type { BuildInfo } from "./types";

// themeConfig.buildInfo 是构建期注入的扩展字段，VitePress 默认主题类型未声明它。
const { theme } = useData();
const buildInfo = computed(
  () => (theme.value as DefaultTheme.Config & { buildInfo?: BuildInfo }).buildInfo,
);

// 完整标识：tag + 完整 commit，用于 title 与点击复制的内容，便于粘贴核对。
const buildLabel = computed(
  () => `${buildInfo.value?.tag ?? "dev"} (${buildInfo.value?.commit ?? "unknown"})`,
);

// 默认只展示短哈希，避免底栏被完整 commit 撑长。
const shortCommit = computed(() => {
  const commit = buildInfo.value?.commit ?? "unknown";
  return commit.length > 7 ? commit.slice(0, 7) : commit;
});

// 点击复制完整标识；复制失败不影响展示，完整 commit 仍可在悬停提示中查看。
function copy(): void {
  void navigator.clipboard?.writeText(buildLabel.value).catch(() => {});
}
</script>

<template>
  <!-- 构建标识：底栏里的极淡技术文本，悬停加深，点击复制完整标识（tag + commit）。
       与控制台页面角落的构建标识同源，供线上排障时核对文档与代码版本。 -->
  <button
    v-if="buildInfo"
    type="button"
    class="zk-build-stamp"
    :title="buildLabel"
    @click="copy"
  >
    {{ buildInfo.tag }} · {{ shortCommit }}
  </button>
</template>

<style scoped>
/* 常态低不透明度避免抢夺注意力，悬停 / 键盘聚焦时加深提示可点击复制；
   以按钮承载，需压掉浏览器默认外观，并保留对称内边距作为点击热区。 */
.zk-build-stamp {
  padding: 2px 6px;
  border: 0;
  background: none;
  color: var(--vp-c-text-3);
  font-family: var(--vp-font-family-mono);
  font-size: 12px;
  line-height: 20px;
  white-space: nowrap;
  user-select: none;
  cursor: pointer;
  opacity: 0.6;
  transition: opacity 0.2s;
}

.zk-build-stamp:hover,
.zk-build-stamp:focus-visible {
  opacity: 1;
}
</style>
