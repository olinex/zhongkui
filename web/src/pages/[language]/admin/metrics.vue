<template>
  <main-layout current-nav="admin">
    <template #body>
      <!-- 无指标读权限：直接经 URL 进入时只展示说明，不发起任何请求 -->
      <v-card v-if="!canReadMetrics" flat>
        <div class="pa-4">
          <v-alert
            type="info"
            variant="tonal"
            :title="$t('page.adminMetrics.notice.noPermissionTitle')"
            :text="$t('page.adminMetrics.notice.noPermission')"
          />
        </div>
      </v-card>

      <!-- 指标序列页：只承载时间序列；各识别域的聚合指标放在对应识别域子页的「指标聚合」内 -->
      <v-card v-else flat>
        <div class="pa-4 d-flex flex-column ga-3">
          <!-- 时间序列：指标 / 时间范围 / 步长可选，按识别域拆成多条序列；
               主题、调色板与轴线样式由 LineChart 内部合成，页面只声明数据形状 -->
          <div class="d-flex flex-column ga-2">
            <div class="d-flex flex-wrap align-center ga-3">
              <span class="zk-section-title">{{ $t("page.adminMetrics.timeseries.title") }}</span>
              <v-spacer />
              <refresh-control
                v-model:interval="refreshInterval"
                :loading="refreshing"
                @refresh="refreshAll(true)"
                @auto-refresh="refreshAll()"
              />
            </div>
            <v-row density="compact" class="align-center">
              <v-spacer />
              <v-col cols="auto">
                <v-select
                  v-model="metricName"
                  :items="metricOptions"
                  :label="$t('page.adminMetrics.field.metric')"
                  :no-data-text="$t('page.adminMetrics.notice.emptyMetrics')"
                />
              </v-col>
              <v-col cols="auto">
                <v-select
                  v-model="rangeSeconds"
                  :items="rangeOptions"
                  :label="$t('page.adminMetrics.field.range')"
                />
              </v-col>
              <v-col cols="auto">
                <v-select
                  v-model="stepSeconds"
                  :items="stepOptions"
                  :label="$t('page.adminMetrics.field.step')"
                />
              </v-col>
            </v-row>
            <line-chart v-if="timeseriesVisible" :option="timeseriesOption" height="280px" />
            <v-empty-state
              v-else
              icon="mdi-chart-timeline-variant"
              :title="$t('page.adminMetrics.timeseries.empty')"
            />
          </div>
        </div>
      </v-card>
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Admin Metrics
meta:
  title: title.adminMetrics
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="admin-metrics">
// 第三方
import { DateTime } from "luxon";

// 插件 / 工具
import { getResponse } from "@/apis/base";
import { metricNamesGet, metricTimeseriesGet } from "@/apis/metrics";
import { Perm } from "@/perms";
import { permAllowed } from "@/navigation";
import { useAppStore } from "@/stores/app";
import { useUserStore } from "@/stores/user";
import { EnumClass, enumLabelOf, ensureEnum } from "@/utils/enums";
import i18n, { localeDatetimeFormat, localeTimeFormat } from "@/utils/i18n";

// 类型
import type { MetricNameOut, MetricPointOut, MetricTimeseriesOut } from "@/apis/metrics";
import type { LineChartOption } from "@/components/@types/charts";
import type { NavPerm } from "@/navigation";

// 识别入口指标名：指标清单缺少该项时回退清单首项
const METRIC_ATTEMPTS = "zk.identification.attempts";
// ATTRIBUTE_DOMAIN 时间序列的分组维度：后端白名单内的 zk.domain，按识别域拆成多条序列
const ATTRIBUTE_DOMAIN = "zk.domain";

// TimeRangeOption 时间范围下拉项：seconds 为跨度，回退到后端的相对时间窗口
interface TimeRangeOption {
  value: number;
  title: string;
}

const appStore = useAppStore();
const userStore = useUserStore();

// can 单点权限判定：与侧边栏导航共用同一 can(obj, act) 口径与 Perm 清单
const can = (perm: NavPerm): boolean => userStore.can(perm.obj, perm.act);

// 读权限：授权快照未加载时 can() 恒为 false，据此不渲染入口也不发起请求
const canReadMetrics = computed<boolean>(() => permAllowed(Perm.admin.metrics.summary, can));

// ---- 顶栏：刷新间隔与时间范围 ----
const refreshInterval = ref(30000);
const refreshing = ref(false);

// rangeSeconds 时间范围跨度（秒），驱动时间序列的查询窗口
const rangeSeconds = ref<number>(3600);
const stepSeconds = ref<number>(60);

const rangeOptions = computed<TimeRangeOption[]>(() => [
  { value: 3600, title: i18n.global.t("page.adminMetrics.range.hour") },
  { value: 21600, title: i18n.global.t("page.adminMetrics.range.sixHours") },
  { value: 86400, title: i18n.global.t("page.adminMetrics.range.day") },
  { value: 604800, title: i18n.global.t("page.adminMetrics.range.week") },
]);

const stepOptions = computed<TimeRangeOption[]>(() =>
  [60, 300, 900, 3600].map((seconds) => ({
    value: seconds,
    title: i18n.global.t("page.adminMetrics.stepOption", { seconds }),
  })),
);

// ---- 时间序列 ----
const metricNames = ref<MetricNameOut[]>([]);
const metricName = ref<string>("");
const timeseries = ref<MetricTimeseriesOut | null>(null);

const metricOptions = computed<Array<{ title: string; value: string }>>(() =>
  metricNames.value.map((item) => ({
    title: item.displayName || item.metricName,
    value: item.metricName,
  })),
);

// timeseriesBuckets 所有序列的时间桶并集（各序列只返回确有数据的桶），按桶起点升序
const timeseriesBuckets = computed<string[]>(() => {
  const buckets = new Set<string>();
  for (const series of timeseries.value?.series ?? []) {
    for (const point of series.points) {
      buckets.add(point.bucket);
    }
  }
  return [...buckets].sort();
});

const timeseriesVisible = computed<boolean>(() =>
  (timeseries.value?.series ?? []).some((series) => series.points.length > 0),
);

// DIMENSIONLESS_UNITS 无量纲单位：空串与 OTel 约定的 "1" 都表示指标没有物理单位，纵轴不标注
const DIMENSIONLESS_UNITS = new Set(["", "1"]);

// UNIT_LABEL_KEYS 枚举类 metricUnit 之外的时间 / 字节等 UCUM 符号到本地短标签的兜底映射；
// 注册表内的单位（次 / 条 / 个 / 秒 / 毫秒 / 比例 / 批次 / 分）一律取后端枚举文案
const UNIT_LABEL_KEYS: Record<string, string> = {
  seconds: "unit.second",
  us: "unit.microsecond",
  µs: "unit.microsecond",
  microseconds: "unit.microsecond",
  ns: "unit.nanosecond",
  nanoseconds: "unit.nanosecond",
  By: "unit.byte",
};

// metricUnit 当前指标的计量单位：时间序列响应为窗口内的权威值，未返回时回退指标清单登记值
const metricUnit = computed<string>(() => {
  const registered = metricNames.value.find((item) => item.metricName === metricName.value)?.unit;
  const unit = (timeseries.value?.unit ?? registered ?? "").trim();
  return DIMENSIONLESS_UNITS.has(unit) ? "" : unit;
});

// unitLabel 单位的展示文案：优先取后端枚举类 metricUnit 的本地化 label，
// 枚举未覆盖的符号再退回本地短标签，仍未登记则保留原值
const unitLabel = computed<string>(() => {
  const unit = metricUnit.value;
  if (unit === "") {
    return "";
  }
  const enumLabel = enumLabelOf(EnumClass.metricUnit, unit);
  if (enumLabel !== unit) {
    return enumLabel;
  }
  const fallbackKey = UNIT_LABEL_KEYS[unit];
  return fallbackKey === undefined ? unit : i18n.global.t(fallbackKey);
});

// axisTitle 纵轴标题：指标展示名 + 量纲单位（如「Redis 连接创建耗时 (秒)」）；
// 无量纲或单位缺失时只保留展示名，避免出现空括号
const axisTitle = computed<string>(() => {
  const name = timeseries.value?.displayName || timeseries.value?.metricName || "";
  const unit = unitLabel.value;
  return unit === "" ? name : `${name} (${unit})`;
});

// ATTRIBUTE_ENUM_CLASS 指标标签 → 枚举类：域 / 阶段 / 结果 / 模型键 / 协议的展示文案
// 由后端枚举注册表下发；其余标签（服务）没有枚举类，按原值展示
const ATTRIBUTE_ENUM_CLASS: Record<string, string> = {
  domain: EnumClass.identificationDomain,
  stage: EnumClass.identificationStage,
  outcome: EnumClass.identificationOutcome,
  model: EnumClass.modelKey,
  protocol: EnumClass.apiProtocol,
};

// seriesLabel 序列展示名：按标签取值翻译（域名 / 模型键），无标签时回退指标展示名
const seriesLabel = (labels: Record<string, string>): string => {
  const values = Object.entries(labels)
    .filter(([, value]) => value !== "")
    .map(([key, value]) => {
      const enumClass = ATTRIBUTE_ENUM_CLASS[key];
      return enumClass === undefined ? value : enumLabelOf(enumClass, value);
    });
  if (values.length === 0) {
    return timeseries.value?.displayName || timeseries.value?.metricName || "";
  }
  return values.join(" / ");
};

// histogramValue 直方图的时间桶取值：桶内样本总和 / 样本数（平均值），
// 使纵轴量纲与指标本身一致（如耗时指标为秒），而非只看样本计数；
// 桶内样本数为 0 时不取值，断点由图表自行省略
const histogramValue = (point: MetricPointOut): number | null =>
  point.count > 0 ? point.sum / point.count : null;

// formatMetricValue 指标数值展示：整数按千分位，小数最多保留 6 位，避免浮点尾差刷屏
const formatMetricValue = (value: number): string =>
  Number.isInteger(value)
    ? value.toLocaleString()
    : value.toLocaleString(undefined, { maximumFractionDigits: 6 });

// timeseriesOption 页面专属图表项：只声明数据形状（series / xAxis / yAxis / tooltip），
// 调色板、文字色、网格与提示框样式由 LineChart 内部按当前主题合并
const timeseriesOption = computed<LineChartOption>(() => {
  const buckets = timeseriesBuckets.value;
  const isHistogram = (timeseries.value?.metricType ?? "") === "histogram";
  const unit = unitLabel.value;
  const samplesLabel = i18n.global.t("page.adminMetrics.axis.samples");
  const formatBucket = (bucket: string): string => {
    const dt = DateTime.fromISO(bucket);
    if (!dt.isValid) {
      return bucket;
    }
    return rangeSeconds.value <= 21600 ? localeTimeFormat(dt) : localeDatetimeFormat(dt);
  };
  const series = (timeseries.value?.series ?? []).map((item) => {
    const values = new Map(item.points.map((point) => [point.bucket, point]));
    // counts 与 data 同序：直方图提示框按 dataIndex 取该时间桶的样本数
    const counts = buckets.map((bucket) => values.get(bucket)?.count ?? 0);
    return {
      name: seriesLabel(item.labels),
      type: "line" as const,
      smooth: true,
      showSymbol: false,
      data: buckets.map((bucket) => {
        const point = values.get(bucket);
        if (!point) {
          return null;
        }
        return isHistogram ? histogramValue(point) : point.value;
      }),
      // 提示框：数值补量纲单位；直方图再补该桶样本数，避免平均值失去样本量上下文
      tooltip: {
        valueFormatter: (value: unknown, dataIndex: number): string => {
          const text =
            typeof value === "number"
              ? formatMetricValue(value)
              : value === null
                ? "—"
                : String(value);
          const withUnit = unit === "" ? text : `${text} ${unit}`;
          return isHistogram
            ? `${withUnit}（${samplesLabel} ${counts[dataIndex] ?? 0}）`
            : withUnit;
        },
      },
    };
  });
  return {
    tooltip: { trigger: "axis" },
    legend: { orient: "horizontal", left: "center", data: series.map((item) => item.name) },
    xAxis: { type: "category", data: buckets.map(formatBucket) },
    yAxis: {
      type: "value",
      name: axisTitle.value,
    },
    series,
  };
});

// metricWindow 当前指标查询窗口：to 取请求时刻，保证刷新后窗口随之前移
const metricWindow = (): { from: string; to: string } => {
  const to = DateTime.utc();
  return { from: to.minus({ seconds: rangeSeconds.value }).toISO() ?? "", to: to.toISO() ?? "" };
};

// notifyError 统一错误提示
const notifyError = (summary: string): void => {
  appStore.notify({ text: summary, timeout: 3000, color: "error" });
};

// ---- 数据加载 ----
const loadMetricNames = async (): Promise<void> => {
  await getResponse<{ items: MetricNameOut[] }>(
    metricNamesGet(metricWindow()),
    async (rsp) => {
      // 异常响应可能缺少 data/items：回退空清单，避免整页因单次查询中断
      const items = rsp.data?.items ?? [];
      metricNames.value = items;
      const names = items.map((item) => item.metricName);
      if (!metricName.value || !names.includes(metricName.value)) {
        // 缺省选尝试量指标（指标序列的入口指标），无则取清单首项
        metricName.value = names.includes(METRIC_ATTEMPTS) ? METRIC_ATTEMPTS : (names[0] ?? "");
      }
    },
    async (rsp) => notifyError(rsp.summary),
  );
};

const loadTimeseries = async (): Promise<void> => {
  if (!metricName.value) {
    timeseries.value = null;
    return;
  }
  await getResponse<MetricTimeseriesOut>(
    metricTimeseriesGet({
      ...metricWindow(),
      metricName: metricName.value,
      stepSeconds: stepSeconds.value,
      groupBy: [ATTRIBUTE_DOMAIN],
    }),
    async (rsp) => {
      timeseries.value = rsp.data ?? null;
    },
    async (rsp) => notifyError(rsp.summary),
  );
};

// refreshAll 立即刷新时间序列：指标清单先拉取，使缺省指标在首次加载时即已确定
const refreshAll = async (showLoading = false): Promise<void> => {
  if (!canReadMetrics.value) {
    return;
  }
  if (showLoading) {
    refreshing.value = true;
  }
  try {
    await loadMetricNames();
    await loadTimeseries();
  } finally {
    refreshing.value = false;
  }
};

// ---- 联动刷新 ----
// 时间范围变化：时间序列的查询窗口随之改变
watch(rangeSeconds, () => {
  void loadTimeseries();
});

// 指标与步长只影响时间序列
watch([metricName, stepSeconds], () => {
  void loadTimeseries();
});

// 挂载：有读权限时才拉取首批数据；识别域枚举用于时间序列的序列命名。
// 定时刷新由 RefreshControl 自持。
onMounted(async () => {
  if (!canReadMetrics.value) {
    return;
  }
  await ensureEnum(EnumClass.identificationDomain);
  await ensureEnum(EnumClass.identificationStage);
  await ensureEnum(EnumClass.identificationOutcome);
  await ensureEnum(EnumClass.modelKey);
  await ensureEnum(EnumClass.apiProtocol);
  await ensureEnum(EnumClass.metricUnit);
  await refreshAll();
});
</script>
