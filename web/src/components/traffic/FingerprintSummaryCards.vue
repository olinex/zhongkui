<template>
  <!-- 汇总区块作为 TabView 的 header 插槽内容渲染：与 tab 栏 / 列表共享同一卡片表面，
       自身不再套 v-card，避免两张同色卡片之间露出页面底色造成割裂 -->
  <div class="px-4 pt-3 pb-2">
    <!-- 卡片标题行：统计口径以右上角 info 图标承载悬浮说明，避免常驻说明文字占据标题行 -->
    <div class="d-flex flex-wrap align-center ga-2 mb-2">
      <span class="zk-label-caps">{{ $t("fingerprint.summary.title") }}</span>
      <v-spacer />
      <v-progress-circular v-if="loading" indeterminate size="16" color="primary" />
      <v-tooltip
        location="top"
        :text="$t('fingerprint.summary.hint')"
        :max-width="TOOLTIP_MAX_WIDTH"
      >
        <template #activator="{ props: activatorProps }">
          <v-icon
            v-bind="activatorProps"
            icon="mdi-information-outline"
            size="x-small"
            :aria-label="$t('fingerprint.summary.hint')"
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
          {{ $t("fingerprint.summary.retry") }}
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

<script setup lang="ts" name="fingerprint-summary-cards">
import numeral from "numeral";

import type { DimensionSummaryItem, DimensionSummaryOut } from "@/apis/@types/traffic";
import { getResponse } from "@/apis/base";
import { dimensionSummary } from "@/apis/traffic";
import { useAppStore } from "@/stores/app";
import i18n from "@/utils/i18n";

// PLACEHOLDER 无数据 / 未加载时的数值占位符：保持指标排版稳定
const PLACEHOLDER = "—";

// TOOLTIP_MAX_WIDTH 统计口径说明的悬浮层最大宽度：限制单行长度，避免悬浮层过宽
const TOOLTIP_MAX_WIDTH = 300;

// 客户端 / 服务端维度取值：同一通用汇总接口通过 dimensions 参数取回两类分项
const CLIENT_DIMENSION = "fpTcpClientSig";
const SERVER_DIMENSION = "fpTcpServerSig";

const appStore = useAppStore();

// summary 通用维度汇总数据；未加载成功时为 null，指标位回退占位符
const summary = ref<DimensionSummaryOut | null>(null);
const loading = ref(false);
const error = ref("");

// formatCount 计数展示：千分位，命中次数可能达到百万级
const formatCount = (value: number): string => numeral(value).format("0,0");

// sideOf 取指定维度的汇总项，缺失时回退 0，避免模板分支判空
const sideOf = (dimension: string): DimensionSummaryItem =>
  summary.value?.items.find((item) => item.dimension === dimension) ?? {
    dimension,
    items: 0,
    hits: 0,
  };

const clientSide = computed<DimensionSummaryItem>(() => sideOf(CLIENT_DIMENSION));
const serverSide = computed<DimensionSummaryItem>(() => sideOf(SERVER_DIMENSION));
// totalSignatures 签名总数：客户端 + 服务端两个维度的「(协议, 签名)」去重计数之和；
// 汇总接口缺省同时统计 HTTP/1.x 与 HTTP/2，同一签名在两种协议下各计一次（与列表独立统计口径一致）
const totalSignatures = computed<number>(() => clientSide.value.items + serverSide.value.items);
const totalHits = computed<number>(() => clientSide.value.hits + serverSide.value.hits);

// shareOf 命中占比：总命中为 0 时回退占位符，避免 0 除 0
const shareOf = (hits: number): string =>
  totalHits.value > 0 ? numeral(hits / totalHits.value).format("0.0%") : PLACEHOLDER;

// sideText 单个维度的分项文案：签名数与命中占比各占一行
const sideText = (signatures: number, hits: number): string[] => [
  i18n.global.t("fingerprint.summary.signaturesUnit", { count: formatCount(signatures) }),
  i18n.global.t("fingerprint.summary.share", { ratio: shareOf(hits) }),
];

// metrics 四个指标：签名总数、命中总次数与客户端 / 服务端命中分布（含占比）。
// 分项说明为逐行文案数组；对应指标为 0 时给空数组，模板据此不渲染任何分项行。
const metrics = computed(() => {
  const data = summary.value;
  const t = i18n.global.t;
  return [
    {
      key: "totalSignatures",
      icon: "mdi-fingerprint",
      label: t("fingerprint.summary.totalSignatures"),
      value: data ? formatCount(totalSignatures.value) : PLACEHOLDER,
      sub:
        data && totalSignatures.value > 0
          ? [
              t("fingerprint.summary.clientSignatures", {
                count: formatCount(clientSide.value.items),
              }),
              t("fingerprint.summary.serverSignatures", {
                count: formatCount(serverSide.value.items),
              }),
            ]
          : [],
    },
    {
      key: "totalHits",
      icon: "mdi-counter",
      label: t("fingerprint.summary.totalHits"),
      value: data ? formatCount(totalHits.value) : PLACEHOLDER,
      sub:
        data && totalHits.value > 0
          ? [
              t("fingerprint.summary.clientHitsCount", {
                count: formatCount(clientSide.value.hits),
              }),
              t("fingerprint.summary.serverHitsCount", {
                count: formatCount(serverSide.value.hits),
              }),
            ]
          : [],
    },
    {
      key: "clientHits",
      icon: "mdi-laptop",
      label: t("fingerprint.summary.clientHits"),
      value: data ? formatCount(clientSide.value.hits) : PLACEHOLDER,
      sub:
        data && clientSide.value.hits > 0
          ? sideText(clientSide.value.items, clientSide.value.hits)
          : [],
    },
    {
      key: "serverHits",
      icon: "mdi-server",
      label: t("fingerprint.summary.serverHits"),
      value: data ? formatCount(serverSide.value.hits) : PLACEHOLDER,
      sub:
        data && serverSide.value.hits > 0
          ? sideText(serverSide.value.items, serverSide.value.hits)
          : [],
    },
  ];
});

// load 加载汇总：失败仅在本卡片内提示，不阻塞下方列表
const load = async (): Promise<void> => {
  loading.value = true;
  error.value = "";
  const fail = (message?: string): void => {
    error.value = message || i18n.global.t("fingerprint.summary.loadFailed");
  };
  await getResponse<DimensionSummaryOut>(
    dimensionSummary([CLIENT_DIMENSION, SERVER_DIMENSION]),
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
