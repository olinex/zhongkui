<template>
  <div v-if="hasStats" class="d-flex flex-column">
    <v-divider class="my-3" />
    <div class="zk-label-caps">
      {{ $t("apiAggregation.childStats.title") }}
    </div>
    <div class="d-flex flex-column mt-1">
      <div class="zk-kv-row">
        <span class="zk-kv-label d-inline-flex align-center ga-1">
          {{ $t("apiAggregation.childStats.sample") }}
          <metric-hint
            :desc="$t('apiAggregation.metrics.sample.desc')"
            :formula="$t('apiAggregation.metrics.sample.formula')"
          />
        </span>
        <span class="zk-kv-value">{{ sampleN }}</span>
      </div>
      <div v-for="metric in metrics" :key="metric.key">
        <div class="zk-kv-row">
          <span class="zk-kv-label d-inline-flex align-center ga-1">
            {{ $t(metric.meanKey) }}
            <metric-hint
              :desc="$t(`apiAggregation.metrics.${metric.key}Mean.desc`)"
              :formula="$t(`apiAggregation.metrics.${metric.key}Mean.formula`)"
            />
          </span>
          <span class="zk-kv-value">{{ formatMetric(metric.mean) }}</span>
        </div>
        <div class="zk-kv-row">
          <span class="zk-kv-label d-inline-flex align-center ga-1">
            {{ $t(metric.spreadKey) }}
            <metric-hint
              :desc="$t(`apiAggregation.metrics.${metric.key}Spread.desc`)"
              :formula="$t(`apiAggregation.metrics.${metric.key}Spread.formula`)"
            />
          </span>
          <span class="zk-kv-value">
            {{ $t(spreadLabelKey(metric.cv)) }} · {{ spreadRatio(metric.cv) }}
          </span>
        </div>
        <v-progress-linear
          :model-value="Math.min(metric.cv * 100, 100)"
          height="4"
          rounded
          color="primary"
          class="mt-1 mb-2"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts" name="api-tree-child-stats">
import numeral from "numeral";

import type { ApiTreeFeatureStat, ApiTreeNode } from "@/apis/@types/traffic";

const props = defineProps<{
  // node 需要展示子节点统计的节点
  node: ApiTreeNode;
}>();

// SPREAD_UNIFORM_MAX / SPREAD_BALANCED_MAX 离散系数分档阈值：
// 标准差相对均值越小，后代节点在该维度上的分布越均匀；阈值为经验值，仅用于语义提示
const SPREAD_UNIFORM_MAX = 0.3;
const SPREAD_BALANCED_MAX = 0.7;

// hasStats 是否存在可展示的子节点统计；无后代节点时后端不返回 stats
const hasStats = computed<boolean>(() => (props.node.stats?.popularity.n ?? 0) > 0);

// sampleN 参与统计的后代节点数
const sampleN = computed<number>(() => props.node.stats?.popularity.n ?? 0);

// cvOf 离散系数 = 标准差 / 均值；均值为 0 时按 0 处理
const cvOf = (stat: ApiTreeFeatureStat): number => (stat.mean > 0 ? stat.std / stat.mean : 0);

// spreadLabelKey 离散程度语义标签：均匀 / 较均匀 / 分散
const spreadLabelKey = (cv: number): string => {
  if (cv < SPREAD_UNIFORM_MAX) {
    return "apiAggregation.childStats.spreadUniform";
  }
  if (cv < SPREAD_BALANCED_MAX) {
    return "apiAggregation.childStats.spreadBalanced";
  }
  return "apiAggregation.childStats.spreadDispersed";
};

// spreadRatio 离散系数展示：标准差相对均值的倍数，成正比指标可大于 1×
const spreadRatio = (cv: number): string => `${numeral(cv).format("0.00")}×`;

// formatMetric 均值展示：保留至多两位小数并带千分位
const formatMetric = (value: number): string => numeral(value).format("0,0.[00]");

// metrics 两类统计特征：热度（depth × hits）与值多样性（depth × 变体数）
const metrics = computed(() => {
  const stats = props.node.stats;
  if (!stats) {
    return [];
  }
  return [
    {
      key: "popularity",
      meanKey: "apiAggregation.childStats.popularityMean",
      spreadKey: "apiAggregation.childStats.popularitySpread",
      mean: stats.popularity.mean,
      cv: cvOf(stats.popularity),
    },
    {
      key: "concentration",
      meanKey: "apiAggregation.childStats.concentrationMean",
      spreadKey: "apiAggregation.childStats.concentrationSpread",
      mean: stats.concentration.mean,
      cv: cvOf(stats.concentration),
    },
  ];
});
</script>
