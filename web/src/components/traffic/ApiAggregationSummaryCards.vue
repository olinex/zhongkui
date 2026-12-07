<template>
  <!-- 汇总区块作为 TabView 的 header 插槽内容渲染：与 tab 栏 / 列表共享同一卡片表面，
       自身不再套 v-card，避免两张同色卡片之间露出页面底色造成割裂 -->
  <div class="px-4 pt-3 pb-2">
    <!-- 卡片标题行：统计口径以右上角 info 图标承载悬浮说明，避免常驻说明文字占据标题行 -->
    <div class="d-flex flex-wrap align-center ga-2 mb-2">
      <span class="zk-label-caps">{{ $t("apiAggregation.summary.title") }}</span>
      <v-spacer />
      <v-progress-circular v-if="loading" indeterminate size="16" color="primary" />
      <v-tooltip
        location="top"
        :text="$t('apiAggregation.summary.hint')"
        :max-width="TOOLTIP_MAX_WIDTH"
      >
        <template #activator="{ props: activatorProps }">
          <v-icon
            v-bind="activatorProps"
            icon="mdi-information-outline"
            size="x-small"
            :aria-label="$t('apiAggregation.summary.hint')"
            class="summary-hint"
          />
        </template>
      </v-tooltip>
    </div>

    <!-- 汇总加载失败：仅影响本卡片，不影响下方列表；提供重试入口 -->
    <v-alert v-if="error" type="error" variant="tonal" density="compact" class="mb-2">
      <div class="d-flex flex-wrap align-center justify-space-between ga-2">
        <span>{{ error }}</span>
        <v-btn prepend-icon="mdi-refresh" variant="text" size="small" @click="load">
          {{ $t("apiAggregation.summary.retry") }}
        </v-btn>
      </div>
    </v-alert>

    <!-- 指标区：每个指标一个 info tonal 指标块，块感与页面提示条（v-alert tonal）保持一致；
         四块始终等分一行，不做换行，窄容器下随宽度收缩 -->
    <div class="d-flex ga-3">
      <div v-for="metric in metrics" :key="metric.key" class="summary-metric">
        <div class="d-flex align-center ga-2">
          <v-icon :icon="metric.icon" size="x-small" />
          <span class="zk-label-caps">{{ metric.label }}</span>
        </div>
        <span class="text-h6">{{ metric.value }}</span>
        <!-- 分项说明逐行展示：每个分项独占一行，避免用「·」把两类信息挤在同一行；
             值为 0 时 sub 为空数组，自动不渲染 -->
        <span v-for="line in metric.sub" :key="line" class="zk-hint">{{ line }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts" name="api-aggregation-summary-cards">
import numeral from "numeral";

import type { ApiMetaSummaryOut } from "@/apis/@types/traffic";
import { getResponse } from "@/apis/base";
import { apiMetaSummary } from "@/apis/traffic";
import { useAppStore } from "@/stores/app";
import i18n from "@/utils/i18n";

// PLACEHOLDER 无数据 / 未加载时的数值占位符：保持指标排版稳定
const PLACEHOLDER = "—";

// TOOLTIP_MAX_WIDTH 统计口径说明的悬浮层最大宽度：限制单行长度，避免悬浮层过宽
const TOOLTIP_MAX_WIDTH = 300;

const appStore = useAppStore();

// summary 汇总数据；未加载成功时为 null，指标位回退占位符
const summary = ref<ApiMetaSummaryOut | null>(null);
const loading = ref(false);
const error = ref("");

// formatCount 计数展示：千分位，命中次数可能达到百万级
const formatCount = (value: number): string => numeral(value).format("0,0");

// formatAverage 平均次数展示：保留一位小数并加千分位，避免平均数只看整数丢掉量级差异
const formatAverage = (value: number): string => numeral(value).format("0,0.0");

// activeShareOf 活跃占比：API 总数为 0 时返回空串，调用方据此不渲染该分项；
// 百分比格式由 numeral 统一产出（含 % 号），避免调用方再拼接导致 0.7% 这类量纲错误
const activeShareOf = (active: number, total: number): string =>
  total > 0 ? numeral(active / total).format("0.0%") : "";

// metrics 四个指标：API 总数、命中总次数、平均命中次数与 24 小时活跃 API 数量。
// 分项说明为逐行文案数组；对应指标为 0 时给空数组，模板据此不渲染任何分项行。
const metrics = computed(() => {
  const data = summary.value;
  const t = i18n.global.t;
  const activeShare = data ? activeShareOf(data.activeApis, data.totalApis) : "";
  return [
    {
      key: "totalApis",
      icon: "mdi-routes",
      label: t("apiAggregation.summary.totalApis"),
      value: data ? formatCount(data.totalApis) : PLACEHOLDER,
      sub:
        data && data.totalApis > 0
          ? [t("apiAggregation.summary.methodsCovered", { count: formatCount(data.methodCount) })]
          : [],
    },
    {
      key: "totalHits",
      icon: "mdi-counter",
      label: t("apiAggregation.summary.totalHits"),
      value: data ? formatCount(data.totalHits) : PLACEHOLDER,
      sub:
        data && data.totalHits > 0
          ? [t("apiAggregation.summary.avgHitsPerApi", { count: formatAverage(data.avgHits) })]
          : [],
    },
    {
      key: "avgHits",
      icon: "mdi-chart-line",
      label: t("apiAggregation.summary.avgHits"),
      value: data ? formatAverage(data.avgHits) : PLACEHOLDER,
      sub:
        data && data.maxHits > 0
          ? [t("apiAggregation.summary.maxHitsPerApi", { count: formatCount(data.maxHits) })]
          : [],
    },
    {
      key: "activeApis",
      icon: "mdi-flash-outline",
      label: t("apiAggregation.summary.activeApis"),
      value: data ? formatCount(data.activeApis) : PLACEHOLDER,
      sub: activeShare !== "" ? [t("apiAggregation.summary.activeShare", { pct: activeShare })] : [],
    },
  ];
});

// load 加载汇总：失败仅在本卡片内提示，不阻塞下方列表
const load = async (): Promise<void> => {
  loading.value = true;
  error.value = "";
  const fail = (message?: string): void => {
    error.value = message || i18n.global.t("apiAggregation.summary.loadFailed");
  };
  await getResponse<ApiMetaSummaryOut>(
    apiMetaSummary(),
    async (rsp) => {
      summary.value = rsp.data;
    },
    async (rsp) => fail(rsp.summary),
    async () => fail(),
    async () => fail(),
    async () => {
      loading.value = false;
    },
  );
};

// 租户由全局按钮统一切换：切换后按新租户重新加载汇总
watch(
  () => appStore.tenant,
  () => {
    void load();
  },
);

onMounted(() => {
  void load();
});
</script>

<style scoped>
/* 汇总指标块：沿用 info tonal 提示条的同款底色与圆角，块内前景统一为 info 色；
   四块等分一行（flex-basis 0 + min-width 0），窄容器下等比收缩而不换行 */
.summary-metric {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
  padding: 12px 16px;
  color: rgb(var(--v-theme-info));
  background: rgba(var(--v-theme-info), 0.12);
  border-radius: 8px;
}

/* 块内标签与分项说明继承指标块前景色，避免全局次要色削弱 tonal 块的一致性 */
.summary-metric .zk-label-caps,
.summary-metric .zk-hint {
  color: inherit;
}

/* 统计口径入口弱于指标正文：使用次要字色并以 help 光标提示可悬停 */
.summary-hint {
  color: rgb(var(--v-theme-on-surface-variant));
  cursor: help;
}
</style>
