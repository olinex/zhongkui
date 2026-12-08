<template>
  <!-- 页面页脚：备案信息与构建标识统一静态落在内容末尾，随页面滚动，
       不再以 fixed 跟随视口；未配置备案号时仅保留右侧构建标识。 -->
  <footer class="zk-page-footer">
    <filing-records />
    <build-stamp />
  </footer>
</template>

<script setup lang="ts" name="page-footer">
//
</script>

<style scoped>
/* 左右分列：左侧备案信息、右侧构建标识；仅剩构建标识时靠右对齐。
   margin-top: auto 在父级 flex 列中把页脚压到剩余空间底部，内容超高时自然回到内容末尾。 */
.zk-page-footer {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--zk-space-2) var(--zk-space-4);
  width: 100%;
  margin-top: auto;
  padding-top: var(--zk-space-6);
}

.zk-page-footer > :last-child {
  margin-left: auto;
}
</style>
