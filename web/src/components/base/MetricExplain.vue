<template>
  <div class="d-flex flex-column ga-1">
    <span>{{ desc }}</span>
    <span class="font-mono metric-explain-formula">{{ formula }}</span>
  </div>
</template>

<script setup lang="ts" name="metric-explain">
// 统计指标的悬浮说明正文：固定由「通俗解释 + 计算公式」两部分组成，
// 说明与公式文案由调用方按指标传入，保证同一指标在不同位置的解释一致。
defineProps<{
  // desc 通俗易懂的解释
  desc: string;
  // formula 指标的计算公式
  formula: string;
}>();
</script>

<style scoped>
/* 公式用等宽字体并稍弱化，与解释文本在视觉上区分 */
.metric-explain-formula {
  opacity: 0.8;
}
</style>
