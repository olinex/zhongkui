<template>
  <v-tooltip location="top" :max-width="TOOLTIP_MAX_WIDTH">
    <template #activator="{ props: activatorProps }">
      <v-icon
        v-bind="activatorProps"
        icon="mdi-information-outline"
        size="x-small"
        :aria-label="desc"
        class="metric-hint"
      />
    </template>
    <metric-explain :desc="desc" :formula="formula" />
  </v-tooltip>
</template>

<script setup lang="ts" name="metric-hint">
// TOOLTIP_MAX_WIDTH 说明正文包含解释与公式两行，限制宽度避免悬浮层过宽
const TOOLTIP_MAX_WIDTH = 300;

// 指标说明入口：指标标签旁的 info 图标，悬停展示解释与计算公式。
// 悬浮正文复用 MetricExplain，与直接挂在指标 chip 上的说明保持同一结构。
defineProps<{
  // desc 通俗易懂的解释
  desc: string;
  // formula 指标的计算公式
  formula: string;
}>();
</script>

<style scoped>
/* 说明入口弱于指标正文：使用次要字色并以 help 光标提示可悬停 */
.metric-hint {
  color: rgb(var(--v-theme-on-surface-variant));
  cursor: help;
}
</style>
