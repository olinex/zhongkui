<template>
  <app-dialog
    v-model="opened"
    :title="dialogTitle"
    :subtitle="subtitle"
    icon="mdi-tag-multiple"
    size="lg"
    :loading="cloudLoading || heatmapLoading"
  >
    <div class="d-flex flex-column ga-4">
      <!-- 时间范围：标签统计受 tag_summings 30 天保留窗口限制，说明置于输入框下方 -->
      <div class="d-flex flex-column ga-2">
        <date-time-range-field
          v-model="range"
          :label="$t('apiAggregation.tagStats.rangeLabel')"
          density="compact"
        />
        <span class="zk-hint">{{ $t("apiAggregation.tagStats.rangeHint") }}</span>
      </div>
      <v-alert v-if="rangeError" type="warning" variant="tonal" density="compact">
        {{ rangeError }}
      </v-alert>

      <!-- 标签词云：字号映射命中次数，点击标签联动下方热力图；TopN 可按需调整 -->
      <div>
        <div class="d-flex align-center ga-2 mb-2">
          <span class="zk-label-caps">{{ $t("apiAggregation.tagStats.tagCloudTitle") }}</span>
          <v-select
            v-model="cloudLimit"
            :items="CLOUD_LIMIT_OPTIONS"
            :label="$t('apiAggregation.tagStats.topN')"
            density="compact"
            variant="outlined"
            hide-details
            class="api-tag-cloud-limit"
            @update:model-value="reloadStats"
          />
        </div>
        <div v-if="cloudLoading" class="d-flex justify-center py-6">
          <v-progress-circular indeterminate color="primary" />
        </div>
        <v-alert v-else-if="cloudError" type="error" variant="tonal" density="compact">
          <div class="d-flex flex-wrap align-center justify-space-between ga-2">
            <span>{{ cloudError }}</span>
            <v-btn prepend-icon="mdi-refresh" variant="text" size="small" @click="reload">
              {{ $t("apiAggregation.tagStats.retry") }}
            </v-btn>
          </div>
        </v-alert>
        <v-alert v-else-if="cloudItems.length === 0" type="info" variant="tonal" density="compact">
          {{ emptyLabel }}
        </v-alert>
        <word-cloud-chart v-else :items="cloudItems" @select="onSelectTag" />
      </div>

      <!-- 时序热力图：未选标签时全部标签汇总为单行热度 -->
      <div>
        <div class="d-flex flex-wrap align-center ga-2 mb-2">
          <span class="zk-label-caps">{{ $t("apiAggregation.tagStats.heatmapTitle") }}</span>
          <v-chip
            v-if="selectedTag"
            size="x-small"
            variant="tonal"
            closable
            @click:close="clearTag"
          >
            {{ selectedTag }}
          </v-chip>
          <span v-else class="zk-hint">{{ $t("apiAggregation.tagStats.allTags") }}</span>
          <span v-if="heatmap" class="zk-hint">
            {{ $t("apiAggregation.tagStats.total", { count: heatmap.total }) }}
          </span>
        </div>
        <div v-if="heatmapLoading" class="d-flex justify-center py-6">
          <v-progress-circular indeterminate color="primary" />
        </div>
        <v-alert v-else-if="heatmapError" type="error" variant="tonal" density="compact">
          {{ heatmapError }}
        </v-alert>
        <v-alert v-else-if="!heatmapChartData" type="info" variant="tonal" density="compact">
          {{ emptyLabel }}
        </v-alert>
        <div v-else class="d-flex justify-center">
          <heatmap-chart
            :x-labels="heatmapChartData.xLabels"
            :y-labels="heatmapChartData.yLabels"
            :values="heatmapChartData.values"
          />
        </div>
      </div>
    </div>
  </app-dialog>
</template>

<script setup lang="ts" name="api-meta-tag-stats">
import type { AxiosPromise } from "axios";
import { DateTime } from "luxon";

import type {
  ApiMetaTagHeatmapOut,
  ApiMetaTagStatsOut,
  TagStatsQuery,
} from "@/apis/@types/traffic";
import { getResponse } from "@/apis/base";
import i18n from "@/utils/i18n";

// DEFAULT_RANGE_HOURS 打开弹窗时的默认统计窗口：最近 24 小时
const DEFAULT_RANGE_HOURS = 24;
// MAX_RANGE_DAYS 允许的最大统计跨度：tag_summings 保留 30 天
const MAX_RANGE_DAYS = 30;
// CLOUD_LIMIT_OPTIONS 词云 TopN 可选项：与后端 limit 参数对应
const CLOUD_LIMIT_OPTIONS = [20, 50, 100, 200];
// DEFAULT_CLOUD_LIMIT 词云默认展示数量
const DEFAULT_CLOUD_LIMIT = 50;

interface TagCloudItem {
  name: string;
  value: number;
}

const props = withDefaults(
  defineProps<{
    // modelValue 弹窗开关
    modelValue: boolean;
    // title 弹窗标题；缺省沿用 API 聚合页既有文案，兼容旧调用
    title?: string;
    // subtitle 副标题：当前统计对象的可读标识（API 方法 + 路径模板 / 指纹签名）
    subtitle?: string;
    // statsRequest 统计请求：时间范围 / 聚焦标签 / TopN 由弹窗给出，
    // 统计对象（API 元信息 ID / 指纹维度与签名）由调用方在闭包中补齐
    statsRequest: (query: TagStatsQuery) => AxiosPromise;
    // emptyText 无数据时的空状态文案；缺省沿用标签统计通用文案
    emptyText?: string;
  }>(),
  {
    title: undefined,
    subtitle: "",
    emptyText: undefined,
  },
);

const emits = defineEmits<{
  "update:modelValue": [value: boolean];
}>();

const opened = computed<boolean>({
  get: () => props.modelValue,
  set: (value) => emits("update:modelValue", value),
});

// dialogTitle 弹窗标题：调用方未指定时回退 API 聚合页文案
const dialogTitle = computed<string>(
  () => props.title || i18n.global.t("apiAggregation.tagStats.title"),
);

// emptyLabel 空状态文案：调用方可按统计对象定制，缺省沿用标签统计通用文案
const emptyLabel = computed<string>(
  () => props.emptyText || i18n.global.t("apiAggregation.tagStats.empty"),
);

// range 统计时间范围；未选完整时为 null
const range = ref<[DateTime, DateTime] | null>(null);
// selectedTag 当前热力图聚焦的标签；空串表示全部标签汇总
const selectedTag = ref("");
// cloudLimit 词云展示的标签数量（TopN）
const cloudLimit = ref(DEFAULT_CLOUD_LIMIT);
// cloudItems 词云数据（标签 → 命中次数）
const cloudItems = ref<TagCloudItem[]>([]);
const cloudLoading = ref(false);
const cloudError = ref("");
// heatmap 热力图原始响应：稀疏桶序列（只含命中的桶），网格补全由 heatmapChartData 负责
const heatmap = ref<ApiMetaTagHeatmapOut | null>(null);
const heatmapLoading = ref(false);
const heatmapError = ref("");

// loadSeq 请求序号：快速切换标签或时间范围时只允许最后一次结果写入
let loadSeq = 0;
// suppressRangeReload 打开弹窗重置时间范围时抑制范围监听触发重复加载
let suppressRangeReload = false;

// defaultRange 默认统计窗口：最近 24 小时，分钟对齐
const defaultRange = (): [DateTime, DateTime] => {
  const to = DateTime.now().set({ second: 0, millisecond: 0 });
  return [to.minus({ hours: DEFAULT_RANGE_HOURS }), to];
};

// rangeError 时间范围校验：必填、起止有序且不超过 30 天；为空表示合法
const rangeError = computed<string>(() => {
  if (!range.value) {
    return i18n.global.t("apiAggregation.tagStats.rangeInvalid");
  }
  const [from, to] = range.value;
  if (!from.isValid || !to.isValid || from.toMillis() >= to.toMillis()) {
    return i18n.global.t("apiAggregation.tagStats.rangeInvalid");
  }
  if (to.diff(from, "days").days > MAX_RANGE_DAYS) {
    return i18n.global.t("apiAggregation.tagStats.rangeTooLong", { days: MAX_RANGE_DAYS });
  }
  return "";
});

// baseParams 公共查询参数：仅时间范围，统计对象由调用方的 statsRequest 闭包补齐
const baseParams = (): TagStatsQuery | null => {
  if (!range.value) {
    return null;
  }
  const [from, to] = range.value;
  return {
    timestampFrom: from.toUTC().toISO() ?? "",
    timestampTo: to.toUTC().toISO() ?? "",
    tag: selectedTag.value || undefined,
    limit: cloudLimit.value,
  };
};

// failText 通用失败文案
const failText = (): string => i18n.global.t("apiAggregation.tagStats.loadFailed");

// loadStats 一次请求同时加载词云与热力图：两者由后端同一次聚合扫描返回；
// heatmapOnly=true 时只把热力图置为加载态，切换标签时不打断词云的展示
const loadStats = async (heatmapOnly = false): Promise<void> => {
  const params = baseParams();
  if (!params || rangeError.value !== "") {
    return;
  }
  const seq = ++loadSeq;
  if (!heatmapOnly) {
    cloudLoading.value = true;
    cloudError.value = "";
  }
  heatmapLoading.value = true;
  heatmapError.value = "";
  const fail = (message?: string): void => {
    if (seq !== loadSeq) {
      return;
    }
    const text = message || failText();
    if (!heatmapOnly) {
      cloudError.value = text;
    }
    heatmapError.value = text;
  };
  await getResponse<ApiMetaTagStatsOut>(
    props.statsRequest(params),
    async (rsp) => {
      if (seq !== loadSeq) {
        return;
      }
      cloudItems.value = (rsp.data.cloud.tags ?? []).map((item) => ({
        name: item.tag,
        value: item.count,
      }));
      heatmap.value = rsp.data.heatmap;
    },
    async (rsp) => fail(rsp.summary),
    async () => fail(),
    async () => fail(),
    async () => {
      if (seq === loadSeq) {
        cloudLoading.value = false;
        heatmapLoading.value = false;
      }
    },
  );
};

// reload 失败重试：重新拉取词云与热力图
const reload = (): void => {
  void loadStats();
};

// reloadStats 词云 TopN 变化时重新拉取：后端同一次查询同时产出两个区块
const reloadStats = (): void => {
  void loadStats();
};

// onSelectTag 点击词云标签：再次点击同一个标签取消选中，回到全部标签
const onSelectTag = (tag: string): void => {
  selectedTag.value = selectedTag.value === tag ? "" : tag;
  void loadStats(true);
};

// clearTag 清除标签选中，回到全部标签汇总
const clearTag = (): void => {
  if (selectedTag.value === "") {
    return;
  }
  selectedTag.value = "";
  void loadStats(true);
};

// HEATMAP_HOUR_MODE_MAX_HOURS 跨度不超过该值时按「小时 × 分钟」展示；
// 超过后按「日期 × 小时」展示，避免 30 天窗口出现上百个小时列
const HEATMAP_HOUR_MODE_MAX_HOURS = 24;

// heatmapChartData 依据统计跨度自适应热力图坐标轴，并把后端返回的稀疏桶铺满为完整网格：
//   - 跨度 ≤ 24h：横轴为小时、纵轴为分钟段（由后端时间桶大小决定行数）；
//   - 跨度 > 24h：横轴为日期、纵轴为 0-23 时。
// 后端只返回确有命中的桶，未命中的单元在这里按坐标轴范围补 0，保证网格完整而不是只剩少量孤立方格。
const heatmapChartData = computed<{
  xLabels: string[];
  yLabels: string[];
  values: [number, number, number][];
} | null>(() => {
  const data = heatmap.value;
  const span = range.value;
  if (!data || !span) {
    return null;
  }
  const [from, to] = span;

  if (to.diff(from, "hours").hours <= HEATMAP_HOUR_MODE_MAX_HOURS) {
    // 小时 × 分钟：每一列是一个小时，每一行是该小时内的一个时间桶
    const rowsPerHour = Math.max(1, Math.round(60 / data.bucketMinutes));
    const hours: DateTime[] = [];
    const lastHour = to.startOf("hour");
    for (
      let cursor = from.startOf("hour");
      cursor.toMillis() <= lastHour.toMillis();
      cursor = cursor.plus({ hours: 1 })
    ) {
      hours.push(cursor);
    }
    const hourIndex = new Map<number, number>();
    hours.forEach((hour, index) => hourIndex.set(hour.toMillis(), index));

    const counts = new Map<string, number>();
    for (const bucket of data.buckets) {
      const dt = DateTime.fromISO(bucket.start).toLocal();
      if (!dt.isValid) {
        continue;
      }
      const x = hourIndex.get(dt.startOf("hour").toMillis());
      if (x === undefined) {
        continue;
      }
      const y = Math.floor(dt.minute / data.bucketMinutes);
      if (y < 0 || y >= rowsPerHour) {
        continue;
      }
      const key = `${x}#${y}`;
      counts.set(key, (counts.get(key) ?? 0) + bucket.count);
    }

    const xLabels = hours.map((hour) => `${hour.toFormat("MM-dd")} ${hour.toFormat("HH")}`);
    const yLabels = Array.from({ length: rowsPerHour }, (_, row) =>
      String(row * data.bucketMinutes).padStart(2, "0"),
    );
    const values: [number, number, number][] = [];
    hours.forEach((_, x) => {
      for (let y = 0; y < rowsPerHour; y += 1) {
        values.push([x, y, counts.get(`${x}#${y}`) ?? 0]);
      }
    });
    return { xLabels, yLabels, values };
  }

  // 日期 × 小时：每一列是一个自然日，每一行是 0-23 时
  const counts = new Map<string, number>();
  for (const bucket of data.buckets) {
    const dt = DateTime.fromISO(bucket.start).toLocal();
    if (!dt.isValid) {
      continue;
    }
    const key = `${dt.toISODate()}#${dt.hour}`;
    counts.set(key, (counts.get(key) ?? 0) + bucket.count);
  }
  const days: DateTime[] = [];
  const lastDay = to.startOf("day");
  for (
    let cursor = from.startOf("day");
    cursor.toMillis() <= lastDay.toMillis();
    cursor = cursor.plus({ days: 1 })
  ) {
    days.push(cursor);
  }
  const yLabels = Array.from({ length: 24 }, (_, hour) => `${String(hour).padStart(2, "0")}:00`);
  const values: [number, number, number][] = [];
  days.forEach((day, x) => {
    for (let hour = 0; hour < 24; hour += 1) {
      values.push([x, hour, counts.get(`${day.toISODate()}#${hour}`) ?? 0]);
    }
  });
  return {
    xLabels: days.map((day) => day.toFormat("MM-dd")),
    yLabels,
    values,
  };
});

// 打开弹窗或切换统计对象（副标题变化）：重置标签与时间范围后加载两个区块
watch(
  () => [props.modelValue, props.subtitle] as const,
  ([open]) => {
    if (!open) {
      loadSeq += 1;
      return;
    }
    selectedTag.value = "";
    cloudItems.value = [];
    heatmap.value = null;
    cloudError.value = "";
    heatmapError.value = "";
    suppressRangeReload = true;
    range.value = defaultRange();
    suppressRangeReload = false;
    void loadStats();
  },
  { immediate: true },
);

// 时间范围变化：清除标签选中并重新加载；打开弹窗时由上面统一加载，避免重复请求
watch(
  range,
  () => {
    if (suppressRangeReload || !props.modelValue) {
      return;
    }
    selectedTag.value = "";
    void loadStats();
  },
  { flush: "sync" },
);
</script>

<style scoped>
/* 词云 TopN 选择器：固定窄宽度，避免抢占标题行空间 */
.api-tag-cloud-limit {
  max-width: 110px;
}
</style>
