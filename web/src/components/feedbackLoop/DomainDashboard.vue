<template>
  <!-- 各分区均无读权限：只展示说明卡片，不渲染 tab 也不发起请求 -->
  <v-card v-if="tabs.length === 0" flat>
    <div class="pa-4">
      <v-alert
        type="info"
        variant="tonal"
        :title="$t('page.feedbackLoop.notice.noPermissionTitle')"
        :text="$t('page.feedbackLoop.notice.noPermission')"
      />
    </div>
  </v-card>

  <!-- 单个识别域按指标分层拆成四个分区：L1 基础指标 → L2 趋势 → L3 定性 → 识别反馈 -->
  <tab-view v-else v-model="tab" :items="tabs">
    <!-- 指标分区共用一条操作行：刷新控件对三个指标分区同时生效，反馈分区由列表组件自治 -->
    <template v-if="tab !== TAB.feedback" #actions>
      <refresh-control
        v-model:interval="refreshInterval"
        :loading="refreshing"
        @refresh="refreshAll(true)"
        @auto-refresh="refreshAll()"
      />
    </template>

    <template #summary>
      <div class="pa-4 d-flex flex-column ga-4">
        <!-- 时间范围只影响 L1 埋点聚合：L2 / L3 恒取后端最新聚合窗口 -->
        <div class="d-flex flex-column align-end ga-2 w-100">
          <v-select
            v-model="rangeSeconds"
            :items="rangeOptions"
            :label="$t('page.feedbackLoop.field.range')"
            density="compact"
            hide-details
            class="range-select"
          />
        </div>
        <span class="zk-hint">{{ $t("page.feedbackLoop.summary.scopeHint") }}</span>

        <!-- 计数 / 仪表类指标：定时段总量；指标名、单位与口径取自后端目录 -->
        <div v-if="counterMetrics.length > 0" class="d-flex flex-wrap ga-3">
          <div v-for="row in counterMetrics" :key="row.key" class="zk-summary-metric">
            <div class="d-flex align-center ga-2">
              <span class="zk-label-caps">{{ row.title }}</span>
              <v-tooltip
                v-if="specHintLines(row.spec).length > 0"
                location="top"
                :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
              >
                <template #activator="{ props: tipProps }">
                  <v-icon
                    v-bind="tipProps"
                    icon="mdi-information-outline"
                    size="x-small"
                    class="zk-spec-icon"
                  />
                </template>
                <div class="d-flex flex-column ga-1">
                  <span v-for="line in specHintLines(row.spec)" :key="line.key">
                    {{ $t("page.feedbackLoop.hint.line", { label: line.label, value: line.value }) }}
                  </span>
                </div>
              </v-tooltip>
            </div>
            <span class="text-h6">{{ formatCount(row.valueTotal) }}</span>
            <span class="zk-hint">{{ row.spec?.unitLabel }}</span>
          </div>
        </div>

        <!-- 分位 / 分布类指标：P10 / P50 / P90 与样本数 -->
        <v-data-table
          :headers="summaryHeaders"
          :items="distributionMetrics"
          :loading="summaryLoading"
          :no-data-text="$t('page.feedbackLoop.notice.emptySummary')"
          item-value="key"
          class="zk-feedback-loop-table"
          density="compact"
          hide-default-footer
        >
          <template #[`item.title`]="{ item: row }">
            <div class="d-flex align-center ga-2">
              <span :title="row.key">{{ row.title }}</span>
              <v-tooltip
                v-if="specHintLines(row.spec).length > 0"
                location="top"
                :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
              >
                <template #activator="{ props: tipProps }">
                  <v-icon
                    v-bind="tipProps"
                    icon="mdi-information-outline"
                    size="x-small"
                    class="zk-spec-icon"
                  />
                </template>
                <div class="d-flex flex-column ga-1">
                  <span v-for="line in specHintLines(row.spec)" :key="line.key">
                    {{ $t("page.feedbackLoop.hint.line", { label: line.label, value: line.value }) }}
                  </span>
                </div>
              </v-tooltip>
            </div>
          </template>
          <template #[`item.p10`]="{ item: row }">
            {{ quantileText(row.p10, row) }}
          </template>
          <template #[`item.p50`]="{ item: row }">
            {{ quantileText(row.p50, row) }}
          </template>
          <template #[`item.p90`]="{ item: row }">
            {{ quantileText(row.p90, row) }}
          </template>
          <template #[`item.histogramCount`]="{ item: row }">
            {{ formatCount(row.histogramCount) }}
          </template>
        </v-data-table>
      </div>
    </template>

    <template #trend>
      <div class="pa-4 d-flex flex-column ga-3">
        <span v-if="trendWindow" class="zk-hint">
          {{ $t("page.feedbackLoop.metricWindow", { window: trendWindow }) }}
        </span>
        <v-data-table
          :headers="trendHeaders"
          :items="trendRollups"
          :loading="trendLoading"
          :no-data-text="$t('page.feedbackLoop.notice.emptyTrend')"
          item-value="id"
          class="zk-feedback-loop-table"
          density="compact"
          hide-default-footer
        >
          <template #[`item.title`]="{ item: row }">
            <div class="d-flex align-center ga-2">
              <span :title="row.metricKey">{{ row.title }}</span>
              <v-tooltip
                v-if="specHintLines(specOf(row.metricKey), row.definition).length > 0"
                location="top"
                :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
              >
                <template #activator="{ props: tipProps }">
                  <v-icon
                    v-bind="tipProps"
                    icon="mdi-information-outline"
                    size="x-small"
                    class="zk-spec-icon"
                  />
                </template>
                <div class="d-flex flex-column ga-1">
                  <span
                    v-for="line in specHintLines(specOf(row.metricKey), row.definition)"
                    :key="line.key"
                  >
                    {{ $t("page.feedbackLoop.hint.line", { label: line.label, value: line.value }) }}
                  </span>
                </div>
              </v-tooltip>
            </div>
          </template>
          <template #[`item.value`]="{ item: row }">
            {{ formatMeasure(row.value, specOf(row.metricKey)) }}
          </template>
          <template #[`item.p10`]="{ item: row }">
            {{ formatMeasure(row.p10, specOf(row.metricKey)) }}
          </template>
          <template #[`item.p50`]="{ item: row }">
            {{ formatMeasure(row.p50, specOf(row.metricKey)) }}
          </template>
          <template #[`item.p90`]="{ item: row }">
            {{ formatMeasure(row.p90, specOf(row.metricKey)) }}
          </template>
          <template #[`item.deltaRatio`]="{ item: row }">
            {{ formatSignedRatio(row.deltaRatio) }}
          </template>
          <template #[`item.rollingMean7d`]="{ item: row }">
            {{ formatMeasure(row.rollingMean7d, specOf(row.metricKey)) }}
          </template>
          <template #[`item.slope7d`]="{ item: row }">
            {{ formatMeasure(row.slope7d, specOf(row.metricKey)) }}
          </template>
          <template #[`item.zscore28d`]="{ item: row }">
            {{ formatFloat(row.zscore28d) }}
          </template>
          <template #[`item.sampleSize`]="{ item: row }">
            {{ formatCount(row.sampleSize) }}
          </template>
          <template #[`item.status`]="{ item: row }">
            <v-chip size="small" variant="tonal" :color="statusColor(row.status)">
              {{ statusLabel(row.status) }}
            </v-chip>
          </template>
        </v-data-table>
      </div>
    </template>

    <template #qualitative>
      <div class="pa-4 d-flex flex-column ga-3">
        <!-- 全部快照都是 unavailable：多为该域尚未配置定性评估（judge），只给说明性空态 -->
        <v-alert
          v-if="qualitativeUnavailable"
          type="info"
          variant="tonal"
          :text="$t('page.feedbackLoop.notice.qualitativeUnavailable')"
        />
        <template v-else>
          <span v-if="qualitativeWindow" class="zk-hint">
            {{ $t("page.feedbackLoop.metricWindow", { window: qualitativeWindow }) }}
          </span>
          <v-data-table
            :headers="qualitativeHeaders"
            :items="qualitativeRollups"
            :loading="qualitativeLoading"
            :no-data-text="$t('page.feedbackLoop.notice.emptyQualitative')"
            item-value="id"
            class="zk-feedback-loop-table"
            density="compact"
            hide-default-footer
          >
            <template #[`item.title`]="{ item: row }">
              <div class="d-flex align-center ga-2">
                <span :title="row.metricKey">{{ row.title }}</span>
                <v-tooltip
                  v-if="specHintLines(specOf(row.metricKey), row.definition).length > 0"
                  location="top"
                  :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
                >
                  <template #activator="{ props: tipProps }">
                    <v-icon
                      v-bind="tipProps"
                      icon="mdi-information-outline"
                      size="x-small"
                      class="zk-spec-icon"
                    />
                  </template>
                  <div class="d-flex flex-column ga-1">
                    <span
                      v-for="line in specHintLines(specOf(row.metricKey), row.definition)"
                      :key="line.key"
                    >
                      {{
                        $t("page.feedbackLoop.hint.line", { label: line.label, value: line.value })
                      }}
                    </span>
                  </div>
                </v-tooltip>
              </div>
            </template>
            <template #[`item.value`]="{ item: row }">
              {{ formatMeasure(row.value, specOf(row.metricKey)) }}
            </template>
            <template #[`item.p10`]="{ item: row }">
              {{ formatMeasure(row.p10, specOf(row.metricKey)) }}
            </template>
            <template #[`item.p50`]="{ item: row }">
              {{ formatMeasure(row.p50, specOf(row.metricKey)) }}
            </template>
            <template #[`item.p90`]="{ item: row }">
              {{ formatMeasure(row.p90, specOf(row.metricKey)) }}
            </template>
            <template #[`item.numerator`]="{ item: row }">
              {{ formatCount(row.numerator) }}
            </template>
            <template #[`item.denominator`]="{ item: row }">
              {{ formatCount(row.denominator) }}
            </template>
            <template #[`item.sampleSize`]="{ item: row }">
              {{ formatCount(row.sampleSize) }}
            </template>
            <!-- 定性指标的 95% 置信区间：比率型按百分比、评分型按分值展示 -->
            <template #[`item.ci`]="{ item: row }">
              {{ formatConfidenceInterval(row) }}
            </template>
            <!-- 评审元信息：判定模型与提示词版本，随快照 detail 落库 -->
            <template #[`item.judge`]="{ item: row }">
              <div class="d-flex flex-column">
                <span>{{ textOrPlaceholder(detailText(row, "judgeModel")) }}</span>
                <span class="zk-hint">{{ textOrPlaceholder(detailText(row, "promptVersion")) }}</span>
              </div>
            </template>
            <template #[`item.status`]="{ item: row }">
              <v-chip size="small" variant="tonal" :color="statusColor(row.status)">
                {{ statusLabel(row.status) }}
              </v-chip>
            </template>
            <template #[`item.generatedAt`]="{ item: row }">
              {{ formatTime(row.generatedAt) }}
            </template>
          </v-data-table>
        </template>
      </div>
    </template>

    <template #feedback>
      <!-- 识别反馈复用全项目统一的列表组件：条件搜索框、查询 / 刷新按钮、分页与列设置与其它列表页一致；
           标题已由上方 tab 承担，不再重复渲染卡片标题；识别域过滤经 buildFilter 强制注入，
           双主体列与结论 / 来源等单元格按列名槽位渲染 -->
      <search-table
        :list-request="feedbackListRequest"
        :headers="feedbackHeaders"
        :filter-headers="feedbackFilterHeaders"
        :build-filter="feedbackBuildFilter"
        :project-fields="feedbackProjectFields"
        :default-order-by="feedbackDefaultOrderBy"
        :storage-key="feedbackStorageKey"
      >
        <!-- 双主体反查：候选项取自本域已有反馈涉及的主体，直接选取主体即可反查，
             不再要求手输标识；API 域两者是同一条元信息，只保留目标主体选取 -->
        <template #extra-filters>
          <div class="d-flex flex-wrap align-center ga-2 mt-2">
            <v-autocomplete
              v-if="domainKey !== 'api'"
              v-model="feedbackRelatedID"
              :items="feedbackRelatedOptions"
              :loading="feedbackSubjectsLoading"
              :label="$t('page.feedbackLoop.field.relatedSubject')"
              item-title="title"
              item-value="value"
              density="compact"
              hide-details
              clearable
              class="feedback-subject-picker"
            />
            <v-autocomplete
              v-model="feedbackTargetID"
              :items="feedbackTargetOptions"
              :loading="feedbackSubjectsLoading"
              :label="$t('page.feedbackLoop.field.targetSubject')"
              item-title="title"
              item-value="value"
              density="compact"
              hide-details
              clearable
              class="feedback-subject-picker"
            />
          </div>
        </template>
        <template #cell-verdict="{ item: row }">
          <v-chip :color="verdictColor(row.verdict)">
            <template #prepend>
              <v-icon :icon="verdictIcon(row.verdict)" size="x-small" />
            </template>
            {{ enumLabelOf(EnumClass.identificationVerdict, row.verdict) }}
          </v-chip>
        </template>
        <template #cell-source="{ item: row }">
          {{ enumLabelOf(EnumClass.identificationFeedbackSource, row.source) }}
        </template>
        <!-- 相关主体：识别结果所在的数据记录，可点击反查其详情 -->
        <template #cell-related="{ item: row }">
          <div class="d-flex flex-column">
            <span class="zk-hint">{{ subjectTitle(row, "related") }}</span>
            <span
              v-if="canOpenSubject(row, 'related')"
              class="font-mono zk-target-link"
              role="button"
              tabindex="0"
              :title="$t('page.feedbackLoop.notice.openRelated')"
              @click="openSubject(row, 'related')"
              @keydown.enter.prevent="openSubject(row, 'related')"
            >
              {{ row.relatedID }}
            </span>
            <span v-else class="font-mono">{{ textOrPlaceholder(row.relatedID) }}</span>
            <!-- 主体描述单行截断展示，悬浮时以 tooltip 展示全文（原生 title 在部分环境不显示） -->
            <v-tooltip
              :text="textOrPlaceholder(row.relatedRef)"
              location="top"
              :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
            >
              <template #activator="{ props: tooltipProps }">
                <span v-bind="tooltipProps" class="zk-cell-clamp">
                  {{ textOrPlaceholder(row.relatedRef) }}
                </span>
              </template>
            </v-tooltip>
          </div>
        </template>
        <!-- 目标主体：被评估的规则或元信息，可点击反查其详情弹窗 -->
        <template #cell-target="{ item: row }">
          <div class="d-flex flex-column">
            <span class="zk-hint">{{ subjectTitle(row, "target") }}</span>
            <span
              v-if="canOpenSubject(row, 'target')"
              class="font-mono zk-target-link"
              role="button"
              tabindex="0"
              :title="$t('page.feedbackLoop.notice.openTarget')"
              @click="openSubject(row, 'target')"
              @keydown.enter.prevent="openSubject(row, 'target')"
            >
              {{ row.targetID }}
            </span>
            <span v-else class="font-mono">{{ textOrPlaceholder(row.targetID) }}</span>
            <v-tooltip
              :text="textOrPlaceholder(row.targetRef)"
              location="top"
              :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
            >
              <template #activator="{ props: tooltipProps }">
                <span v-bind="tooltipProps" class="zk-cell-clamp">
                  {{ textOrPlaceholder(row.targetRef) }}
                </span>
              </template>
            </v-tooltip>
          </div>
        </template>
        <template #cell-contextProtocol="{ item: row }">
          <span class="font-mono">{{
            textOrPlaceholder(typeof row.context?.protocol === "string" ? row.context.protocol : "")
          }}</span>
        </template>
        <template #cell-reason="{ item: row }">
          <v-tooltip
            :text="textOrPlaceholder(row.reason)"
            location="top"
            :max-width="CLAMP_TOOLTIP_MAX_WIDTH"
          >
            <template #activator="{ props: tooltipProps }">
              <span v-bind="tooltipProps" class="zk-cell-clamp">
                {{ textOrPlaceholder(row.reason) }}
              </span>
            </template>
          </v-tooltip>
        </template>
        <template #cell-operator="{ item: row }">
          {{ textOrPlaceholder(row.operator) }}
        </template>
        <template #cell-createdAt="{ item: row }">
          {{ formatTime(row.createdAt) }}
        </template>
      </search-table>
    </template>
  </tab-view>

  <!-- 主体详情弹窗：五类主体都在当前页就地打开，不跳转对应列表页 -->
  <tag-event-record-detail-dialog v-model="recordDetailOpen" :recordID="recordDetailID" />
  <tag-event-rule-detail-dialog v-model="eventRuleDetailOpen" :rule-i-d="eventRuleDetailID" />
  <tag-rule-detail-dialog v-model="tagRuleDetailOpen" :rule-i-d="tagRuleDetailID" />
  <traffic-transport-detail-dialog
    v-model="transportDetailOpen"
    :type="transportDetailType"
    :transport-i-d="transportDetailID"
  />
  <api-meta-detail-dialog v-model="metaDetailOpen" :meta-i-d="metaDetailID" />
</template>

<script setup lang="ts" name="domain-dashboard">
// 第三方
import type { AxiosPromise } from "axios";
import { DateTime } from "luxon";
import numeral from "numeral";
import type { SortItem } from "vuetify/lib/components/VDataTable/composables/sort.mjs";

// 插件 / 工具
import { getResponse } from "@/apis/base";
import {
  feedbackLoopFeedbackListGet,
  feedbackLoopFeedbackSubjectsGet,
  metricsCatalogGet,
  metricsRollupListGet,
} from "@/apis/feedbackLoop";
import { metricSummaryGet } from "@/apis/metrics";
import { trafficTypeFromModelKey } from "@/apis/traffic";
import { permAllowed } from "@/navigation";
import { Perm } from "@/perms";
import { useAppStore } from "@/stores/app";
import { useUserStore } from "@/stores/user";
import { BackendDataType, SearchAction } from "@/types";
import { INVALID_PLACEHOLDER } from "@/utils/base";
import { EnumClass, enumKeyOf, enumLabelOf, enumOptionsOf, ensureEnum } from "@/utils/enums";
import { identificationDomainValue } from "@/utils/feedbackLoop";
import i18n, { localeDatetimeFormat, localeTimeFormat } from "@/utils/i18n";

// 类型
import type {
  FeedbackListIn,
  FeedbackOut,
  FeedbackSubjectOut,
  FormulaVariableOut,
  MetricCatalogItemOut,
  MetricCatalogOut,
  MetricRollupListOut,
  MetricRollupOut,
} from "@/apis/feedbackLoop";
import type { MetricSummaryItemOut, MetricSummaryOut } from "@/apis/metrics";
import type { TrafficType } from "@/apis/@types/traffic";
import type {
  FilterByItem,
  FilterByOption,
  SearchIn,
  TableHeader as ListTableHeader,
} from "@/components/@types/table";
import type { NavPerm } from "@/navigation";

const props = defineProps<{
  /** 识别域稳定键：与后端 identificationDomain 枚举的符号名一致 */
  domainKey: "tag" | "risk" | "api";
}>();

// 分页档位与后端 Pagination 的 oneof 约束（10 / 20 / 50 / 100）一致
const DEFAULT_PAGE_SIZE = 10;
// ROLLUP_PAGE_SIZE 单次读取的指标快照条数：取后端分页档位上限，前端再按最新窗口过滤，
// 保证同一窗口内的全部指标都能落在首批结果里
const ROLLUP_PAGE_SIZE = 100;
// CLAMP_TOOLTIP_MAX_WIDTH 单行截断单元格与口径气泡的悬浮层最大宽度（px）：
// 判定原因 / 证据 / 指标定义等文本较长，限宽后换行展示，避免悬浮层横跨整屏
const CLAMP_TOOLTIP_MAX_WIDTH = 420;

// FORMULA_SYMBOL_RE 提取符号公式中的变量与函数记号：与后端 registry 的校验正则保持一致，
// 允许字母、下划线与求和符号 Σ。
const FORMULA_SYMBOL_RE = /[A-Za-z_Σ][A-Za-z0-9_]*/g;

// TAB 四个分区的 tab key，同时作为 TabView 的具名插槽名
const TAB = {
  summary: "summary",
  trend: "trend",
  qualitative: "qualitative",
  feedback: "feedback",
} as const;

// METRIC_LAYER 指标分层取值：与后端 internal/domain/metrics 的 Layer 常量一致
const METRIC_LAYER = {
  base: "base",
  trend: "trend",
  qualitative: "qualitative",
} as const;

// METRIC_STAT 指标统计方式取值：与后端注册表的 Stat 常量一致，决定指标的展示形态
const METRIC_STAT = {
  counter: "counter",
  gauge: "gauge",
  ratio: "ratio",
  quantile: "quantile",
  distribution: "distribution",
  score: "score",
  index: "index",
} as const;

// DISTRIBUTION_STATS 分位 / 分布类统计方式：这类指标以 P10 / P50 / P90 与样本数展示
const DISTRIBUTION_STATS: string[] = [METRIC_STAT.quantile, METRIC_STAT.distribution];

// ROLLUP_STATUS 指标快照状态取值：与后端快照的 status 列一致
const ROLLUP_STATUS = {
  ok: "ok",
  insufficientData: "insufficient_data",
  unavailable: "unavailable",
} as const;

// THRESHOLD_SOURCE 判定阈值来源取值：与后端注册表的 ThresholdSource 常量一致
const THRESHOLD_SOURCE = {
  none: "none",
  systemParam: "system_param",
  userConfig: "user_config",
  statistical: "statistical",
} as const;

// METRIC_UNIT_RATIO 比例单位取值：与后端枚举类 metricUnit 的 ratio 取值一致，
// 该单位下的指标按百分数展示（数值本身仍是 0..1 的比率）
const METRIC_UNIT_RATIO = "ratio";

// STATUS_LABEL_KEYS / STATUS_COLORS 快照状态 → 文案键与语义色：状态一律以「chip + 文案」表达，
// 不只靠颜色；unavailable 不给色，表达「无值可解读」
const STATUS_LABEL_KEYS: Record<string, string> = {
  [ROLLUP_STATUS.ok]: "page.feedbackLoop.status.ok",
  [ROLLUP_STATUS.insufficientData]: "page.feedbackLoop.status.insufficientData",
  [ROLLUP_STATUS.unavailable]: "page.feedbackLoop.status.unavailable",
};
const STATUS_COLORS: Record<string, string | undefined> = {
  [ROLLUP_STATUS.ok]: "success",
  [ROLLUP_STATUS.insufficientData]: "warning",
  [ROLLUP_STATUS.unavailable]: undefined,
};

// THRESHOLD_LABEL_KEYS 阈值来源 → 文案键：来源语义由注册表声明，前端只负责本地化
const THRESHOLD_LABEL_KEYS: Record<string, string> = {
  [THRESHOLD_SOURCE.none]: "page.feedbackLoop.threshold.none",
  [THRESHOLD_SOURCE.systemParam]: "page.feedbackLoop.threshold.systemParam",
  [THRESHOLD_SOURCE.userConfig]: "page.feedbackLoop.threshold.userConfig",
  [THRESHOLD_SOURCE.statistical]: "page.feedbackLoop.threshold.statistical",
};

// 状态 → 图标 / 语义色：状态一律以「图标 + 文案」表达，不只靠颜色
const VERDICT_ICONS: Record<string, string> = {
  correct: "mdi-check-circle",
  wrong: "mdi-close-circle",
  missing: "mdi-alert-circle",
};
const VERDICT_COLORS: Record<string, string | undefined> = {
  correct: "success",
  wrong: "error",
  missing: "warning",
};

// TimeRangeOption 时间范围下拉项：seconds 为跨度，回退到后端的相对时间窗口
interface TimeRangeOption {
  value: number;
  title: string;
}

// TableHeader 表格列定义：只声明用到的字段，不引用 Vuetify 内部类型路径；
// width 为列宽基准（px），列宽不足时表格内部横向滚动，避免表头与数值被挤压
interface TableHeader {
  key: string;
  title: string;
  sortable: boolean;
  align?: "start" | "end";
  width?: number;
}

// BaseMetricRow L1 基础指标的一行：目录口径 + 该指标在所选时间范围聚合结果
interface BaseMetricRow {
  /** 指标键 */
  key: string;
  /** 指标展示名（取自后端目录，不在前端硬编码） */
  title: string;
  /** 目录口径：定义 / 公式 / 单位 / 阈值来源 / 样本门槛 */
  spec?: MetricCatalogItemOut;
  /** 计数与仪表类指标的窗口总量 */
  valueTotal?: number;
  /** 分位口径 P10 / P50 / P90 */
  p10?: number;
  p50?: number;
  p90?: number;
  /** 直方图样本数 */
  histogramCount?: number;
}

// SpecHintLine 口径气泡的一行：标签与取值分开，分隔符由文案键承载
interface SpecHintLine {
  key: string;
  label: string;
  value: string;
}

const appStore = useAppStore();
const userStore = useUserStore();

// domainValue 识别域存储取值：取值由后端枚举注册表下发，前端不维护取值副本
const domainValue = computed<string>(() => identificationDomainValue(props.domainKey));

// can 单点权限判定：与侧边栏导航共用同一 can(obj, act) 口径与 Perm 清单
const can = (perm: NavPerm): boolean => userStore.can(perm.obj, perm.act);

// 各分区读权限：授权快照未加载时 can() 恒为 false，据此不渲染入口也不发起请求
const canReadSummary = computed<boolean>(() => permAllowed(Perm.admin.metrics.summary, can));
const canReadCatalog = computed<boolean>(() => permAllowed(Perm.feedbackLoop.metrics.catalog, can));
const canReadRollups = computed<boolean>(() => permAllowed(Perm.feedbackLoop.metrics.rollups, can));
const canReadFeedback = computed<boolean>(() => permAllowed(Perm.feedbackLoop.feedback.list, can));

// tabs 分区 tab 只保留当前账号有读权限的项：无读权限的分区既不展示也不查询；
// L1 分区的指标清单来自目录接口，故目录与概览两个权限都需具备
const tabs = computed<Array<{ key: string; label: string }>>(() => {
  const t = i18n.global.t;
  const items = [
    {
      key: TAB.summary,
      label: t("page.feedbackLoop.section.summary"),
      readable: canReadSummary.value && canReadCatalog.value,
    },
    {
      key: TAB.trend,
      label: t("page.feedbackLoop.section.trend"),
      readable: canReadRollups.value,
    },
    {
      key: TAB.qualitative,
      label: t("page.feedbackLoop.section.qualitative"),
      readable: canReadRollups.value,
    },
    {
      key: TAB.feedback,
      label: t("page.feedbackLoop.section.feedback"),
      readable: canReadFeedback.value,
    },
  ];
  return items.filter((item) => item.readable).map(({ key, label }) => ({ key, label }));
});

// tab 当前激活分区：可用列表变化后（权限快照到达或权限被收回）落到首个可用分区
const tab = ref<string>("");
watch(
  tabs,
  (items) => {
    if (items.length > 0 && !items.some((item) => item.key === tab.value)) {
      tab.value = items[0].key;
    }
  },
  { immediate: true },
);

const refreshInterval = ref(30000);
const refreshing = ref(false);

// rangeSeconds 时间范围跨度（秒），驱动 L1 基础指标查询窗口
const rangeSeconds = ref<number>(3600);

const rangeOptions = computed<TimeRangeOption[]>(() => [
  { value: 3600, title: i18n.global.t("page.feedbackLoop.range.hour") },
  { value: 21600, title: i18n.global.t("page.feedbackLoop.range.sixHours") },
  { value: 86400, title: i18n.global.t("page.feedbackLoop.range.day") },
  { value: 604800, title: i18n.global.t("page.feedbackLoop.range.week") },
]);

// ---- 指标目录：指标标题 / 定义 / 公式 / 单位 / 阈值来源的唯一来源 ----
const catalogItems = ref<MetricCatalogItemOut[]>([]);
// catalogVariables 符号公式字典：公式中每个记号的本地化说明，由目录接口统一下发
const catalogVariables = ref<FormulaVariableOut[]>([]);

// catalogByKey 目录按指标键索引：徽标、表格与口径气泡都经此查口径，避免在页面里硬编码指标文案
const catalogByKey = computed<Record<string, MetricCatalogItemOut>>(() => {
  const map: Record<string, MetricCatalogItemOut> = {};
  for (const item of catalogItems.value) {
    map[item.key] = item;
  }
  return map;
});

// specOf 按指标键取目录口径；未登记（如目录未加载）时返回 undefined，由调用方回退展示
const specOf = (metricKey: string): MetricCatalogItemOut | undefined => catalogByKey.value[metricKey];

// ---- L1 基础指标 ----
const summaries = ref<MetricSummaryItemOut[]>([]);
const summaryLoading = ref(false);

// summaryItemOf 取某项指标在所选窗口内的聚合结果；窗口内无该指标时返回 undefined
const summaryItemOf = (metricKey: string): MetricSummaryItemOut | undefined =>
  summaries.value.find((item) => item.metricName === metricKey);

// isDistributionStat 指标是否以分位形态展示
const isDistributionStat = (spec?: MetricCatalogItemOut): boolean =>
  spec !== undefined && DISTRIBUTION_STATS.includes(spec.stat);

// baseMetrics 目录中 layer=base 且适用本域的指标，与窗口聚合结果按指标键对齐
const baseMetrics = computed<BaseMetricRow[]>(() =>
  catalogItems.value
    .filter((spec) => spec.layer === METRIC_LAYER.base)
    .map((spec) => {
      const summary = summaryItemOf(spec.key);
      return {
        key: spec.key,
        title: spec.title,
        spec,
        valueTotal: summary?.valueTotal,
        p10: summary?.p10,
        p50: summary?.p50,
        p90: summary?.p90,
        histogramCount: summary?.histogramCount,
      };
    }),
);

// counterMetrics 计数 / 仪表类指标：以卡片展示窗口内总量
const counterMetrics = computed<BaseMetricRow[]>(() =>
  baseMetrics.value.filter(
    (row) =>
      row.spec !== undefined &&
      !isDistributionStat(row.spec) &&
      (row.spec.stat === METRIC_STAT.counter || row.spec.stat === METRIC_STAT.gauge),
  ),
);

// distributionMetrics 分位 / 分布类指标：以表格展示 P10 / P50 / P90 与样本数
const distributionMetrics = computed<BaseMetricRow[]>(() =>
  baseMetrics.value.filter((row) => isDistributionStat(row.spec)),
);

// ---- L2 / L3 指标快照 ----
const trendItems = ref<MetricRollupOut[]>([]);
const trendLoading = ref(false);
const qualitativeItems = ref<MetricRollupOut[]>([]);
const qualitativeLoading = ref(false);

// windowMillis 窗口终点的时间戳：ISO 文本的小数位可能不同，比较前统一归一化
const windowMillis = (value: string): number => {
  const dt = DateTime.fromISO(value);
  return dt.isValid ? dt.toMillis() : 0;
};

// latestWindow 只保留最新窗口的快照：后端按窗口终点倒序返回，前端再按最新窗口收口，
// 避免把多个窗口的数据混在一页里做横向比较
const latestWindow = (items: MetricRollupOut[]): MetricRollupOut[] => {
  let newest = 0;
  for (const item of items) {
    newest = Math.max(newest, windowMillis(item.windowEnd));
  }
  if (newest === 0) {
    return [];
  }
  return items.filter((item) => windowMillis(item.windowEnd) === newest);
};

const trendRollups = computed<MetricRollupOut[]>(() => latestWindow(trendItems.value));
const qualitativeRollups = computed<MetricRollupOut[]>(() => latestWindow(qualitativeItems.value));

// qualitativeUnavailable 最新窗口全部不可用：多为该域尚未配置定性评估（judge），
// 此时只给说明性空态，不渲染一张全是 unavailable 的表格
const qualitativeUnavailable = computed<boolean>(
  () =>
    qualitativeRollups.value.length > 0 &&
    qualitativeRollups.value.every((item) => item.status === ROLLUP_STATUS.unavailable),
);

// windowLabelOf 最新窗口的展示文案：取该窗口首个快照的起止时间
const windowLabelOf = (items: MetricRollupOut[]): string =>
  items.length === 0 ? "" : formatWindow(items[0].windowStart, items[0].windowEnd);

const trendWindow = computed<string>(() => windowLabelOf(trendRollups.value));
const qualitativeWindow = computed<string>(() => windowLabelOf(qualitativeRollups.value));

// ---- 识别反馈 ----
// feedbackFilterHeaders 可筛选字段：结论与来源为枚举等值，操作人为字符串等值，
// 创建时间支持等值与区间；双主体反查由筛选区的选取控件承担，不再作为条件字段手输标识
const feedbackFilterHeaders = computed<Record<string, FilterByOption>>(() => {
  const t = i18n.global.t;
  return {
    verdict: {
      name: "verdict",
      title: t("page.feedbackLoop.field.verdict"),
      type: BackendDataType.ENUM,
      actions: [SearchAction.EQUAL],
      options: enumOptionsOf(EnumClass.identificationVerdict),
      enumType: EnumClass.identificationVerdict,
    },
    source: {
      name: "source",
      title: t("page.feedbackLoop.field.source"),
      type: BackendDataType.ENUM,
      actions: [SearchAction.EQUAL],
      options: enumOptionsOf(EnumClass.identificationFeedbackSource),
      enumType: EnumClass.identificationFeedbackSource,
    },
    operator: {
      name: "operator",
      title: t("page.feedbackLoop.field.operator"),
      type: BackendDataType.STRING,
      actions: [SearchAction.EQUAL],
    },
    createdAt: {
      name: "createdAt",
      title: t("page.feedbackLoop.field.createdAt"),
      type: BackendDataType.DATETIME,
      actions: [
        SearchAction.EQUAL,
        SearchAction.NOT_EQUAL,
        SearchAction.GREATER,
        SearchAction.GREATER_EQUAL,
        SearchAction.LESS,
        SearchAction.LESS_EQUAL,
      ],
    },
  };
});

// ---- 主体候选：直接从已有反馈涉及的主体中选取，避免手输标识 ----
const feedbackSubjects = ref<FeedbackSubjectOut[]>([]);
const feedbackSubjectsLoading = ref(false);
// feedbackRelatedID / feedbackTargetID 当前选中的主体标识：为空表示不按该主体过滤
const feedbackRelatedID = ref<string>("");
const feedbackTargetID = ref<string>("");

// feedbackSubjectOptions 把主体候选按分组映射为下拉项：标题用人可读描述，缺省回退标识
const feedbackSubjectOptions = (
  group: "related" | "target",
): Array<{
  value: string;
  title: string;
}> =>
  feedbackSubjects.value
    .filter((item) => item.group === group)
    .map((item) => ({ value: item.id, title: item.ref || item.id }));

const feedbackRelatedOptions = computed(() => feedbackSubjectOptions("related"));
const feedbackTargetOptions = computed(() => feedbackSubjectOptions("target"));

// loadFeedbackSubjects 读取本域主体候选：候选只来自已有反馈，没有反馈的主体不参与反查
const loadFeedbackSubjects = async (): Promise<void> => {
  if (!canReadFeedback.value) {
    feedbackSubjects.value = [];
    return;
  }
  feedbackSubjectsLoading.value = true;
  try {
    await getResponse<{ items?: FeedbackSubjectOut[] }>(
      feedbackLoopFeedbackSubjectsGet({ domain: domainValue.value }),
      async (rsp) => {
        feedbackSubjects.value = rsp.data?.items ?? [];
      },
      async (rsp) => notifyError(rsp.summary),
    );
  } finally {
    feedbackSubjectsLoading.value = false;
  }
};

// feedbackListRequest 反馈列表查询：分页 / 排序 / 过滤由搜索列表组件统一编排后透传；
// 字段投影留空表示不裁剪返回字段（双主体描述与上下文派生列都需要完整行数据）
const feedbackListRequest = (req: SearchIn): AxiosPromise =>
  feedbackLoopFeedbackListGet({
    page: req.page ?? 1,
    pageSize: req.pageSize ?? DEFAULT_PAGE_SIZE,
    filterBy: req.filterBy as FeedbackListIn["filterBy"],
  });

// feedbackProjectFields 不做字段投影：主体类型与描述、域内上下文均由整行数据派生
const feedbackProjectFields = (): string[] => [];

// feedbackBuildFilter 查询载荷过滤器：识别域与已选主体恒按等值下推，条件搜索框的其余条件原样保留
const feedbackBuildFilter = (
  filterBy: Record<string, FilterByItem>,
): Record<string, FilterByItem> => {
  const merged: Record<string, FilterByItem> = {
    ...filterBy,
    domain: { action: SearchAction.EQUAL, value: domainValue.value },
  };
  if (props.domainKey !== "api" && feedbackRelatedID.value) {
    merged.relatedID = { action: SearchAction.EQUAL, value: feedbackRelatedID.value };
  }
  if (feedbackTargetID.value) {
    merged.targetID = { action: SearchAction.EQUAL, value: feedbackTargetID.value };
  }
  return merged;
};

// feedbackDefaultOrderBy 默认排序：新建时间倒序，与后端缺省排序一致
const feedbackDefaultOrderBy: SortItem[] = [{ key: "createdAt", order: "desc" }];

// feedbackStorageKey 列显示配置按识别域分别保存，切换域时不互相覆盖
const feedbackStorageKey = computed<string>(() => `feedbackLoop:feedback:${props.domainKey}`);

// ---- 表头 ----
const summaryHeaders = computed<TableHeader[]>(() => {
  const t = i18n.global.t;
  return [
    {
      key: "title",
      title: t("page.feedbackLoop.field.metricName"),
      sortable: false,
      width: 300,
    },
    {
      key: "p10",
      title: t("page.feedbackLoop.field.p10"),
      sortable: false,
      align: "end",
      width: 110,
    },
    {
      key: "p50",
      title: t("page.feedbackLoop.field.p50"),
      sortable: false,
      align: "end",
      width: 110,
    },
    {
      key: "p90",
      title: t("page.feedbackLoop.field.p90"),
      sortable: false,
      align: "end",
      width: 110,
    },
    {
      key: "histogramCount",
      title: t("page.feedbackLoop.field.histogramCount"),
      sortable: false,
      align: "end",
      width: 110,
    },
  ];
});

const trendHeaders = computed<TableHeader[]>(() => {
  const t = i18n.global.t;
  return [
    {
      key: "title",
      title: t("page.feedbackLoop.field.metricName"),
      sortable: false,
      width: 280,
    },
    {
      key: "value",
      title: t("page.feedbackLoop.field.value"),
      sortable: false,
      align: "end",
      width: 110,
    },
    {
      key: "p10",
      title: t("page.feedbackLoop.field.p10"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "p50",
      title: t("page.feedbackLoop.field.p50"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "p90",
      title: t("page.feedbackLoop.field.p90"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "deltaRatio",
      title: t("page.feedbackLoop.field.delta"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "rollingMean7d",
      title: t("page.feedbackLoop.field.rollingMean"),
      sortable: false,
      align: "end",
      width: 120,
    },
    {
      key: "slope7d",
      title: t("page.feedbackLoop.field.slope"),
      sortable: false,
      align: "end",
      width: 110,
    },
    {
      key: "zscore28d",
      title: t("page.feedbackLoop.field.zscore"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "sampleSize",
      title: t("page.feedbackLoop.field.sampleSize"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "status",
      title: t("page.feedbackLoop.field.status"),
      sortable: false,
      width: 120,
    },
  ];
});

const qualitativeHeaders = computed<TableHeader[]>(() => {
  const t = i18n.global.t;
  return [
    {
      key: "title",
      title: t("page.feedbackLoop.field.metricName"),
      sortable: false,
      width: 280,
    },
    {
      key: "value",
      title: t("page.feedbackLoop.field.value"),
      sortable: false,
      align: "end",
      width: 110,
    },
    {
      key: "p10",
      title: t("page.feedbackLoop.field.p10"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "p50",
      title: t("page.feedbackLoop.field.p50"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "p90",
      title: t("page.feedbackLoop.field.p90"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "numerator",
      title: t("page.feedbackLoop.field.numerator"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "denominator",
      title: t("page.feedbackLoop.field.denominator"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "sampleSize",
      title: t("page.feedbackLoop.field.sampleSize"),
      sortable: false,
      align: "end",
      width: 100,
    },
    {
      key: "ci",
      title: t("page.feedbackLoop.field.ci"),
      sortable: false,
      align: "end",
      width: 170,
    },
    {
      key: "judge",
      title: t("page.feedbackLoop.field.judgeModel"),
      sortable: false,
      width: 180,
    },
    {
      key: "status",
      title: t("page.feedbackLoop.field.status"),
      sortable: false,
      width: 120,
    },
    {
      key: "generatedAt",
      title: t("page.feedbackLoop.field.generatedAt"),
      sortable: false,
      width: 160,
    },
  ];
});

// feedbackHeaders 识别反馈列：复用搜索列表组件，列类型交组件按后端数据类型渲染，
// 双主体 / 协议等派生列由同名 cell 槽位接管
const feedbackHeaders = computed<ListTableHeader[]>(() => {
  const t = i18n.global.t;
  // API 域的相关主体与目标主体是同一条元信息，只保留目标主体列，避免重复展示同一标识
  const subjectHeaders: ListTableHeader[] =
    props.domainKey === "api"
      ? [
          {
            key: "target",
            title: t("page.feedbackLoop.field.targetSubject"),
            type: BackendDataType.STRING,
            sortable: false,
          },
        ]
      : [
          {
            key: "related",
            title: t("page.feedbackLoop.field.relatedSubject"),
            type: BackendDataType.STRING,
            sortable: false,
          },
          {
            key: "target",
            title: t("page.feedbackLoop.field.targetSubject"),
            type: BackendDataType.STRING,
            sortable: false,
          },
        ];
  // 协议列只对 API 域有意义：协议由 API 域在反馈上下文里写入，标签 / 风险域的生成端
  // 不写该字段，展示空占位列没有信息量
  const contextHeaders: ListTableHeader[] =
    props.domainKey === "api"
      ? [
          {
            key: "contextProtocol",
            title: t("page.feedbackLoop.field.protocol"),
            type: BackendDataType.STRING,
            sortable: false,
          },
        ]
      : [];
  return [
    {
      key: "verdict",
      title: t("page.feedbackLoop.field.verdict"),
      type: BackendDataType.STRING,
      sortable: false,
    },
    {
      key: "source",
      title: t("page.feedbackLoop.field.source"),
      type: BackendDataType.STRING,
      sortable: false,
    },
    ...subjectHeaders,
    ...contextHeaders,
    {
      key: "reason",
      title: t("page.feedbackLoop.field.reason"),
      type: BackendDataType.STRING,
      sortable: false,
    },
    {
      key: "operator",
      title: t("page.feedbackLoop.field.operator"),
      type: BackendDataType.STRING,
      sortable: false,
    },
    {
      key: "createdAt",
      title: t("page.feedbackLoop.field.createdAt"),
      type: BackendDataType.DATETIME,
      sortable: true,
    },
  ];
});

// ---- 口径气泡 ----
// specHintLines 指标口径说明行：定义 + 公式 + 单位 + 阈值来源 + 样本门槛，
// 空值不占行；无任何可用信息时返回空数组，调用方据此不渲染口径入口
const specHintLines = (
  spec: MetricCatalogItemOut | undefined,
  definition = "",
): SpecHintLine[] => {
  const t = i18n.global.t;
  const lines: SpecHintLine[] = [];
  const text = spec?.definition || definition;
  if (text) {
    lines.push({ key: "definition", label: t("page.feedbackLoop.field.definition"), value: text });
  }
  if (spec?.formula) {
    lines.push({ key: "formula", label: t("page.feedbackLoop.field.formula"), value: spec.formula });
    // 公式记号说明：按公式中实际出现的记号补充字典释义，避免在气泡里展示整份字典
    const seen = new Set<string>();
    for (const symbol of spec.formula.match(FORMULA_SYMBOL_RE) ?? []) {
      if (seen.has(symbol)) {
        continue;
      }
      seen.add(symbol);
      const variable = catalogVariables.value.find((item) => item.symbol === symbol);
      if (variable) {
        lines.push({ key: `var:${symbol}`, label: symbol, value: variable.label });
      }
    }
  }
  if (spec?.unitLabel) {
    lines.push({ key: "unit", label: t("page.feedbackLoop.field.unit"), value: spec.unitLabel });
  }
  if (spec?.thresholdSource) {
    lines.push({
      key: "thresholdSource",
      label: t("page.feedbackLoop.field.thresholdSource"),
      value: thresholdLabel(spec.thresholdSource),
    });
  }
  if (spec && spec.sampleRequirement > 0) {
    lines.push({
      key: "sampleRequirement",
      label: t("page.feedbackLoop.field.sampleRequirement"),
      value: String(spec.sampleRequirement),
    });
  }
  return lines;
};

// thresholdLabel 阈值来源展示名：未登记的来源原样展示，便于发现注册表新增取值
const thresholdLabel = (source: string): string => {
  const key = THRESHOLD_LABEL_KEYS[source];
  return key ? i18n.global.t(key) : source;
};

// statusLabel 快照状态展示名：空值按无效值占位
const statusLabel = (status: string | undefined): string => {
  if (!status) {
    return INVALID_PLACEHOLDER;
  }
  const key = STATUS_LABEL_KEYS[status];
  return key ? i18n.global.t(key) : status;
};

const statusColor = (status: string | undefined): string | undefined =>
  status ? STATUS_COLORS[status] : undefined;

// ---- 格式化与取文案 ----
const formatCount = (value: number | null | undefined): string =>
  typeof value === "number" && Number.isFinite(value)
    ? numeral(value).format("0,0")
    : INVALID_PLACEHOLDER;

const formatFloat = (value: number | null | undefined): string =>
  typeof value === "number" && Number.isFinite(value)
    ? numeral(value).format("0.00")
    : INVALID_PLACEHOLDER;

// formatSignedRatio 环比等变化率：带正负号的百分比，保留一位小数
const formatSignedRatio = (value: number | null | undefined): string =>
  typeof value === "number" && Number.isFinite(value)
    ? numeral(value).format("+0.0%")
    : INVALID_PLACEHOLDER;

// usesPercent 该指标是否按百分比展示：比率统计方式或比例单位的指标统一按百分数展示
const usesPercent = (spec?: MetricCatalogItemOut): boolean =>
  spec?.stat === METRIC_STAT.ratio || spec?.unit === METRIC_UNIT_RATIO;

// formatMeasure 指标取值展示：按目录口径决定百分比或数值；空值一律按无效值占位，不显示 0
const formatMeasure = (value: number | null | undefined, spec?: MetricCatalogItemOut): string => {
  if (typeof value !== "number" || !Number.isFinite(value)) {
    return INVALID_PLACEHOLDER;
  }
  return usesPercent(spec) ? numeral(value).format("0.0%") : numeral(value).format("0.00");
};

// rollupDetail 定性快照 detail：后端可能返回对象或空值，统一收敛为只读对象
const rollupDetail = (row: MetricRollupOut): Record<string, unknown> =>
  row.detail && typeof row.detail === "object" ? (row.detail as Record<string, unknown>) : {};

// detailText 读取 detail 中的字符串字段（缺失或类型不符时返回空串）
const detailText = (row: MetricRollupOut, key: string): string => {
  const value = rollupDetail(row)[key];
  return typeof value === "string" ? value : "";
};

// detailNumber 读取 detail 中的数值字段（缺失或类型不符时返回 undefined）
const detailNumber = (row: MetricRollupOut, key: string): number | undefined => {
  const value = rollupDetail(row)[key];
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
};

// formatConfidenceInterval 95% 置信区间展示：缺失时按无效值占位，比率型按百分比、评分型按分值
const formatConfidenceInterval = (row: MetricRollupOut): string => {
  const low = detailNumber(row, "ciLow");
  const high = detailNumber(row, "ciHigh");
  if (low === undefined || high === undefined) {
    return INVALID_PLACEHOLDER;
  }
  const spec = specOf(row.metricKey);
  return `${formatMeasure(low, spec)} ~ ${formatMeasure(high, spec)}`;
};

// quantileText 分位取值展示：窗口无样本时分位无意义，按无效值占位
const quantileText = (value: number | undefined, row: BaseMetricRow): string =>
  row.histogramCount ? formatMeasure(value, row.spec) : INVALID_PLACEHOLDER;

// formatTime 时间展示：零值时间（从未发生）与空值按无效值占位
const formatTime = (value: string | null | undefined): string => {
  if (!value) {
    return INVALID_PLACEHOLDER;
  }
  const dt = DateTime.fromISO(value);
  return dt.isValid && dt.year > 1 ? localeDatetimeFormat(dt) : INVALID_PLACEHOLDER;
};

// formatWindow 聚合窗口展示：同一天只显示时分秒，跨天才保留完整日期，避免一列重复两个日期
const formatWindow = (start: string | null | undefined, end: string | null | undefined): string => {
  const startDT = start ? DateTime.fromISO(start) : null;
  const endDT = end ? DateTime.fromISO(end) : null;
  if (startDT?.isValid && endDT?.isValid && startDT.hasSame(endDT, "day")) {
    return `${localeTimeFormat(startDT)} — ${localeTimeFormat(endDT)}`;
  }
  return `${formatTime(start)} — ${formatTime(end)}`;
};

// textOrPlaceholder 文本字段展示：空串回退无效值占位
const textOrPlaceholder = (value: string | undefined): string =>
  value && value !== "" ? value : INVALID_PLACEHOLDER;

const verdictIcon = (verdict: string): string => VERDICT_ICONS[verdict] ?? "mdi-help-circle";
const verdictColor = (verdict: string): string | undefined => VERDICT_COLORS[verdict];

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
// loadCatalog 读取本域的指标目录：L1 指标清单与全部分区的口径说明都由目录驱动，
// 目录失败时各分区仍按快照自带的展示名 / 定义展示
const loadCatalog = async (): Promise<void> => {
  if (!canReadCatalog.value) {
    catalogItems.value = [];
    catalogVariables.value = [];
    return;
  }
  await getResponse<MetricCatalogOut>(
    metricsCatalogGet({ domain: domainValue.value }),
    async (rsp) => {
      catalogItems.value = rsp.data?.items ?? [];
      catalogVariables.value = rsp.data?.formulaVariables ?? [];
    },
    async (rsp) => notifyError(rsp.summary),
  );
};

const loadSummary = async (): Promise<void> => {
  if (!canReadSummary.value) {
    return;
  }
  summaryLoading.value = true;
  try {
    await getResponse<MetricSummaryOut>(
      metricSummaryGet({ ...metricWindow(), domain: domainValue.value }),
      async (rsp) => {
        // 异常响应可能缺少 data/items：回退空清单，避免整个分区因单次查询中断
        summaries.value = rsp.data?.items ?? [];
      },
      async (rsp) => notifyError(rsp.summary),
    );
  } finally {
    summaryLoading.value = false;
  }
};

// loadRollups 读取指定分层的指标快照：L2 / L3 恒取后端最新窗口，与时间范围选择无关
const loadRollups = async (layer: string): Promise<void> => {
  if (!canReadRollups.value) {
    return;
  }
  const isTrend = layer === METRIC_LAYER.trend;
  const loading = isTrend ? trendLoading : qualitativeLoading;
  loading.value = true;
  try {
    await getResponse<MetricRollupListOut>(
      metricsRollupListGet({
        page: 1,
        pageSize: ROLLUP_PAGE_SIZE,
        // 识别域与分层经搜索过滤条件下发（与全局列表搜索契约一致）
        filterBy: {
          domain: { action: SearchAction.EQUAL, value: domainValue.value },
          layer: { action: SearchAction.EQUAL, value: layer },
        },
      }),
      async (rsp) => {
        const items = rsp.data?.items ?? [];
        if (isTrend) {
          trendItems.value = items;
        } else {
          qualitativeItems.value = items;
        }
      },
      async (rsp) => notifyError(rsp.summary),
    );
  } finally {
    loading.value = false;
  }
};

// refreshAll 并行重载有权限的指标分区：L1 使用当前时间范围，L2 / L3 取最新窗口；
// 反馈列表由搜索列表组件自治，只经其自身的查询 / 刷新按钮重查，不参与此处的定时刷新
const refreshAll = async (showLoading = false): Promise<void> => {
  if (showLoading) {
    refreshing.value = true;
  }
  try {
    await Promise.all([
      loadSummary(),
      loadRollups(METRIC_LAYER.trend),
      loadRollups(METRIC_LAYER.qualitative),
    ]);
  } finally {
    refreshing.value = false;
  }
};

// SubjectGroup 主体分组：相关主体是数据记录，目标主体是规则或元信息
type SubjectGroup = "related" | "target";

// 主体标识是否可定位到具体记录：记录 / 规则的标识都是正整数，元信息标识为不透明字符串
const isRecordID = (value: string): boolean => /^[1-9]\d*$/.test(value);

// subjectKindLabel 主体类型展示名：按域给出主体语义名称，作为模型维度缺失时的回退
const subjectKindLabel = (group: SubjectGroup): string => {
  const t = i18n.global.t;
  const byDomain: Record<string, [string, string]> = {
    tag: [t("page.feedbackLoop.subject.transport"), t("page.feedbackLoop.subject.tagRule")],
    risk: [
      t("page.feedbackLoop.subject.tagEventRecord"),
      t("page.feedbackLoop.subject.tagEventRule"),
    ],
    api: [t("page.feedbackLoop.subject.apiMeta"), t("page.feedbackLoop.subject.apiMeta")],
  };
  const labels = byDomain[props.domainKey];
  return labels ? (group === "related" ? labels[0] : labels[1]) : "";
};

// FeedbackRow 反馈行：搜索列表组件按动态行结构透传单元格数据，
// 字段集合与反馈列表 Out 一致，收口后供主体反查辅助函数使用
type FeedbackRow = Record<string, unknown>;

const asFeedback = (row: FeedbackRow): FeedbackOut => row as unknown as FeedbackOut;

// subjectTitle 主体类型展示：域内主体语义名（标签规则 / 传输记录 / 元信息等）+ 模型名补充；
// 模型名与语义名相同时不重复展示（如标签域相关主体的模型名即「HTTP 传输」）；
// 模型标签随主体组取自各自的模型子集枚举类（相关主体 → identificationRelatedModel，
// 目标主体 → identificationTargetModel），未命中该类时只展示语义名，避免回退成完整类型键。
const subjectTitle = (raw: FeedbackRow, group: SubjectGroup): string => {
  const row = asFeedback(raw);
  const kind = subjectKindLabel(group);
  const model = group === "related" ? row.relatedModel : row.targetModel;
  const enumClass =
    group === "related"
      ? EnumClass.identificationRelatedModel
      : EnumClass.identificationTargetModel;
  const known = model !== "" && enumKeyOf(enumClass, model) !== undefined;
  const modelLabel = known ? enumLabelOf(enumClass, model) : "";
  return modelLabel !== "" && modelLabel !== kind ? `${kind}（${modelLabel}）` : kind;
};

// canOpenSubject 主体能否点击反查：标识形态可定位且当前账号具备落地页所需权限
const canOpenSubject = (raw: FeedbackRow, group: SubjectGroup): boolean => {
  const row = asFeedback(raw);
  const id = group === "related" ? row.relatedID : row.targetID;
  if (props.domainKey === "api") {
    return id !== "";
  }
  if (props.domainKey === "tag" && group === "related") {
    // 标签域相关主体是传输记录：标识为传输 UID（非数字），模型必须能映射到流量类型，
    // 历史数据缺失模型时不提供入口
    return id !== "" && trafficTypeFromModelKey(row.relatedModel) !== undefined;
  }
  // 风险域相关主体为事件记录、两域目标主体为规则：标识都是正整数
  return isRecordID(id);
};

// 主体详情弹窗状态：五类主体都在当前页就地打开，不跳转对应列表页
const recordDetailOpen = ref(false);
const recordDetailID = ref(0);
const eventRuleDetailOpen = ref(false);
const eventRuleDetailID = ref(0);
const tagRuleDetailOpen = ref(false);
const tagRuleDetailID = ref(0);
const transportDetailOpen = ref(false);
const transportDetailType = ref<TrafficType>("http-transport");
const transportDetailID = ref("");
const metaDetailOpen = ref(false);
const metaDetailID = ref("");

// openSubject 按主体类型就地打开只读详情弹窗，不离开反馈列表：
// 风险记录 → 事件记录详情、标签传输 → 传输详情、规则 → 对应规则详情、元信息 → 元信息详情
const openSubject = (raw: FeedbackRow, group: SubjectGroup): void => {
  const row = asFeedback(raw);
  if (!canOpenSubject(raw, group)) {
    notifyError(i18n.global.t("page.feedbackLoop.notice.missingSubject"));
    return;
  }
  const id = group === "related" ? row.relatedID : row.targetID;
  if (props.domainKey === "risk") {
    if (group === "related") {
      recordDetailID.value = Number(id);
      recordDetailOpen.value = true;
      return;
    }
    eventRuleDetailID.value = Number(id);
    eventRuleDetailOpen.value = true;
    return;
  }
  if (props.domainKey === "tag") {
    if (group === "related") {
      const trafficType = trafficTypeFromModelKey(row.relatedModel);
      if (!trafficType) {
        notifyError(i18n.global.t("page.feedbackLoop.notice.missingSubject"));
        return;
      }
      transportDetailType.value = trafficType;
      transportDetailID.value = id;
      transportDetailOpen.value = true;
      return;
    }
    tagRuleDetailID.value = Number(id);
    tagRuleDetailOpen.value = true;
    return;
  }
  // API 域：相关主体与目标主体是同一条元信息，统一打开元信息详情
  metaDetailID.value = id;
  metaDetailOpen.value = true;
};

// ---- 联动刷新 ----
// 时间范围变化：只有 L1 基础指标的查询窗口随之改变，L2 / L3 恒取后端最新窗口
watch(rangeSeconds, () => {
  void loadSummary();
});

// 挂载：先确保表格与状态展示所需的枚举已缓存，再并行拉取目录与有权限的分区
onMounted(async () => {
  await Promise.all([
    ensureEnum(EnumClass.identificationDomain),
    ensureEnum(EnumClass.identificationVerdict),
    ensureEnum(EnumClass.identificationFeedbackSource),
    ensureEnum(EnumClass.tagRuleModel),
    ensureEnum(EnumClass.identificationRelatedModel),
    ensureEnum(EnumClass.identificationTargetModel),
    loadFeedbackSubjects(),
    loadCatalog(),
  ]);
  await refreshAll();
});
</script>

<style scoped>
/* 时间范围下拉：固定宽度，避免在操作行中被 flex 拉伸成超宽控件 */
.range-select {
  width: 180px;
}

/* 主体选取控件：固定宽度，保证相关主体与目标主体两个下拉并排且宽度一致 */
.feedback-subject-picker {
  width: 320px;
}

/* 目标记录反查入口：以主色与悬停下划线表达可点击 */
.zk-target-link {
  color: rgb(var(--v-theme-primary));
  cursor: pointer;
}

.zk-target-link:hover {
  text-decoration: underline;
}

/* 表头不换行：列宽不足时改为表格内部横向滚动，避免中文表头逐字挤压 */
.zk-feedback-loop-table :deep(th) {
  white-space: nowrap;
}

/* 口径入口：以弱化的信息图标表达「可查看口径」，悬停展开定义 / 公式 / 单位 / 阈值来源 */
.zk-spec-icon {
  color: rgb(var(--v-theme-on-surface-variant));
  cursor: help;
}

/* 长文本单元格单行截断，完整内容经 title 提示或详情弹窗查看 */
.zk-cell-clamp {
  display: inline-block;
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}

/* 详情弹窗内的多行文本：保留换行并允许任意位置断词，避免长串撑破容器 */
.zk-pre-wrap {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
