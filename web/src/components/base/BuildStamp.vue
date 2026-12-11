<template>
  <!-- 构建标识：由 PageFooter 静态排在页面内容末尾的极淡文本，随页面滚动，
       悬停加深，点击复制完整标识（tag + commit）。 -->
  <button
    type="button"
    class="build-stamp zk-build-stamp"
    :title="buildTitle"
    @click="copyToClipboard(buildTitle)"
  >
    {{ buildInfo.tag }} · {{ shortCommit }}
  </button>
</template>

<script setup lang="ts" name="build-stamp">
import { copyToClipboard } from "@/utils/clipboard";

// 编译期常量：由 vite.config.mts 读取环境变量并兜底 build.config.ts 的默认值后注入
const buildInfo = __BUILD_INFO__;
// 默认展示短哈希；完整 commit 保留在 title 与复制内容中，便于粘贴核对
const shortCommit = computed(() =>
  buildInfo.commit.length > 7 ? buildInfo.commit.slice(0, 7) : buildInfo.commit,
);
const buildTitle = `${buildInfo.tag} (${buildInfo.commit})`;
</script>

<style scoped>
/* 仅保留文本排布约束：左右位置由 PageFooter 统一承担 */
.build-stamp {
  white-space: nowrap;
  user-select: none;
}
</style>
