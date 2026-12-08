<template>
  <!-- 与 AI 助手一致的右侧抽屉：临时导航抽屉 + 左缘拖拽调宽 + 统一头部 -->
  <v-navigation-drawer
    v-model="opened"
    location="right"
    temporary
    :width="drawerWidth"
    :class="{
      'api-node-detail-drawer': true,
      'api-node-detail-resizing': resizing,
    }"
  >
    <div class="api-node-detail d-flex flex-column h-100">
      <!-- 左缘拖拽手柄：向左拖动即增宽（抽屉贴右缘）；placement="outside" 时命中条越过边框 -->
      <resize-handle
        v-model="drawerWidth"
        side="left"
        placement="outside"
        :min="DRAWER_WIDTH_MIN"
        :max="maxDrawerWidth"
        @resize-start="resizing = true"
        @resize-end="resizing = false"
      />
      <!-- 头部：图标 + 标题 + 关闭，与 AI 助手抽屉保持同一视觉层级 -->
      <div class="d-flex align-center ga-2 pa-2">
        <v-icon icon="mdi-file-tree-outline" color="primary" />
        <span class="zk-section-title flex-grow-1 text-truncate">
          {{ $t("apiAggregation.detailTitle") }}
        </span>
        <v-btn
          variant="text"
          icon="mdi-close"
          :aria-label="$t('action.close')"
          @click="opened = false"
        />
      </div>
      <v-divider />

      <div v-if="node" class="api-node-detail-body pa-4">
        <!-- 节点键 + 当前节点 ID：ID 以可复制 chip 置于标题行右侧 -->
        <div class="d-flex align-center ga-2 mb-2">
          <div class="font-mono text-body-large text-break flex-grow-1">{{ displayKey }}</div>
          <hex-string-chip
            :value="node.id"
            size="x-small"
            :length="8"
            suffix="…"
            class="flex-shrink-0"
          />
        </div>
        <div class="d-flex flex-wrap align-center ga-2 mb-4">
          <v-chip size="small" variant="tonal" :color="typeColor">{{ typeLabel }}</v-chip>
          <v-chip
            v-if="!isFixedValueType(node.vType)"
            size="small"
            variant="outlined"
            :color="valueTypeMeta.color"
            class="font-mono"
          >
            {{ valueTypeMeta.label }}
          </v-chip>
          <!-- 方法节点与 API 元信息一一对应，提供跳转到元信息列表的入口 -->
          <v-btn
            v-if="isMethod"
            variant="tonal"
            size="small"
            prepend-icon="mdi-arrow-right"
            class="ms-auto"
            @click="onViewMeta"
          >
            {{ $t("apiAggregation.viewMeta") }}
          </v-btn>
        </div>
        <v-divider class="mb-2" />
        <div v-for="row in rows" :key="row.label" class="zk-kv-row">
          <span class="zk-kv-label d-inline-flex align-center ga-1">
            {{ row.label }}
            <metric-hint
              v-if="row.hint"
              :desc="row.hint.desc"
              :formula="row.hint.formula"
            />
          </span>
          <hex-string-chip
            v-if="row.copy"
            :value="row.value"
            size="x-small"
            :length="8"
            suffix="…"
          />
          <span v-else class="zk-kv-value">{{ row.value }}</span>
        </div>
        <api-tree-child-stats :node="node" />

        <!-- 方法节点的下级（状态码及其名称集合）归属同一条 API 元信息：
             不再作为树节点展示，统一收在明细栏内按「状态码 → 名称集合」分组展示 -->
        <template v-if="isMethod">
          <v-divider class="my-3" />
          <div class="zk-label-caps">{{ statusCodeLabel }}</div>
          <div v-if="statusLoading" class="d-flex justify-center py-4">
            <v-progress-circular indeterminate size="24" color="primary" />
          </div>
          <template v-else>
            <div v-if="statusError || statusGroups.length > 0" class="d-flex flex-column ga-4 mt-2">
              <v-alert v-if="statusError" type="error" variant="tonal" density="compact">
                {{ statusError }}
              </v-alert>
              <div v-if="statusGroups.length > 0" class="d-flex flex-column ga-2">
                <div
                  v-for="group in statusGroups"
                  :key="group.status.id"
                  class="zk-panel--subtle pa-3 d-flex flex-column ga-3"
                >
                  <!-- 状态码节点及其名称集合子节点：按节点展示完整信息，
                       子节点缩进并以 hairline 分隔，表达与状态码的从属关系 -->
                  <div
                    v-for="(item, index) in [group.status, ...group.nameSets]"
                    :key="item.id"
                    class="d-flex flex-column"
                    :class="{ 'ms-4 pt-3 zk-hairline-top': index > 0 }"
                  >
                    <div class="d-flex flex-wrap align-center ga-2">
                      <span class="font-mono text-body-medium text-break">{{
                        nodeDisplayKey(item.key)
                      }}</span>
                      <v-chip size="x-small" variant="tonal" :color="nodeTypeColor(item.nType)">
                        {{ nodeTypeLabel(item.nType) }}
                      </v-chip>
                      <v-chip
                        v-if="!isFixedValueType(item.vType)"
                        size="x-small"
                        variant="outlined"
                        :color="nodeVTypeMeta(item).color"
                        class="font-mono"
                      >
                        {{ nodeVTypeMeta(item).label }}
                      </v-chip>
                      <!-- 名称集合等非固定值节点的变体离散度随字段行一并展示 -->
                    </div>
                    <v-divider class="my-2" />
                    <div v-for="row in rowsOf(item, false)" :key="row.label" class="zk-kv-row">
                      <span class="zk-kv-label d-inline-flex align-center ga-1">
                        {{ row.label }}
                        <metric-hint
                          v-if="row.hint"
                          :desc="row.hint.desc"
                          :formula="row.hint.formula"
                        />
                      </span>
                      <span class="zk-kv-value">{{ row.value }}</span>
                    </div>
                    <api-tree-child-stats :node="item" />
                  </div>
                </div>
              </div>
            </div>
          </template>
        </template>
      </div>

      <v-alert v-else type="info" variant="tonal" class="ma-4">
        {{ $t("apiAggregation.treeEmpty") }}
      </v-alert>
    </div>
  </v-navigation-drawer>
</template>

<script setup lang="ts" name="api-tree-node-detail">
import { DateTime } from "luxon";

import type { ApiTreeChildrenOut, ApiTreeNode } from "@/apis/@types/traffic";
import { getResponse } from "@/apis/base";
import { apiTreeChildren } from "@/apis/traffic";
import {
  isFixedValueType,
  isMethodNodeType,
  isTerminalNodeType,
  nodeDisplayKey,
  nodeTypeColor,
  nodeTypeLabel,
  valueTypeMetaOf,
  variantDispersionPercent,
} from "@/utils/apitree";
import { EnumClass, enumLabelOf } from "@/utils/enums";
import i18n, { localeDatetimeFormat } from "@/utils/i18n";

const props = defineProps<{
  // modelValue 抽屉开关：由页面统一控制，保证整页只渲染一个明细栏
  modelValue: boolean;
  // node 当前查看的树节点；关闭后保留最后选中项，重新打开时避免内容闪空
  node: ApiTreeNode | null;
}>();

const emits = defineEmits<{
  "update:modelValue": [value: boolean];
  // viewMeta 跳转到 API 元信息列表：携带方法节点 ID，由页面切换 tab 并定位高亮
  viewMeta: [methodID: string];
}>();

const opened = computed<boolean>({
  get: () => props.modelValue,
  set: (value) => emits("update:modelValue", value),
});

// ---- 抽屉宽度 ----
// 默认按视口比例取宽并收敛到可读区间；用户可拖动左缘手柄手动调整，
// 手动值优先于视口比例值，视口收窄时同步收敛。
const DRAWER_WIDTH_RATIO = 0.32;
const DRAWER_WIDTH_MIN = 320;
const DRAWER_WIDTH_MAX_RATIO = 0.6;

const viewportWidth = ref<number>(window.innerWidth);
const manualWidth = ref<number | null>(null);
const resizing = ref(false);

// maxDrawerWidth 当前视口下允许的最大宽度：视口的 60%，且不低于最小宽度
const maxDrawerWidth = computed<number>(() =>
  Math.max(DRAWER_WIDTH_MIN, Math.round(viewportWidth.value * DRAWER_WIDTH_MAX_RATIO)),
);

// autoDrawerWidth 未手动设定时的宽度：按视口比例取宽并收敛到可读区间
const autoDrawerWidth = computed<number>(() =>
  Math.min(
    maxDrawerWidth.value,
    Math.max(DRAWER_WIDTH_MIN, Math.round(viewportWidth.value * DRAWER_WIDTH_RATIO)),
  ),
);

// drawerWidth 抽屉实际宽度：手动值优先；写入时落到手动值上（手柄组件已按 min/max 收敛）
const drawerWidth = computed<number>({
  get: () =>
    Math.min(
      maxDrawerWidth.value,
      Math.max(DRAWER_WIDTH_MIN, Math.round(manualWidth.value ?? autoDrawerWidth.value)),
    ),
  set: (value) => {
    manualWidth.value = value;
  },
});

const onViewportResize = (): void => {
  viewportWidth.value = window.innerWidth;
};

onMounted(() => {
  window.addEventListener("resize", onViewportResize);
});

onBeforeUnmount(() => {
  window.removeEventListener("resize", onViewportResize);
});

const displayKey = computed<string>(() => (props.node ? nodeDisplayKey(props.node.key) : ""));
const typeLabel = computed<string>(() => (props.node ? nodeTypeLabel(props.node.nType) : ""));
const typeColor = computed<string>(() => (props.node ? nodeTypeColor(props.node.nType) : "grey"));
const valueTypeMeta = computed(() =>
  props.node ? valueTypeMetaOf(props.node.vType) : { label: "", color: "grey" },
);
// statusCodeLabel 状态码分组标题：文案取自后端枚举类 apiNodeType 的符号名 statusCode，
// 与树内节点 chip 同源，前端不再保留节点类型文案
const statusCodeLabel = computed<string>(() => enumLabelOf(EnumClass.apiNodeType, "statusCode"));

// formatTime 时间字段统一按当前语言格式化为可读文本。
// Go 零值时间（0001-01-01）表示快照中缺失该时间，回退短横线，避免展示无意义日期。
const formatTime = (value: string): string => {
  const dt = DateTime.fromISO(value);
  return dt.isValid && dt.year > 1 ? localeDatetimeFormat(dt) : "-";
};

// rows 明细行：只读字段列表；copy 为 true 的值以可复制 chip 展示，
// hint 为统计指标的解释入口（通俗解释 + 计算公式）
interface DetailRow {
  label: string;
  value: string;
  copy?: boolean;
  hint?: { desc: string; formula: string };
}

// hintOf 取某指标的说明文案：解释与公式成对声明在 apiAggregation.metrics 下
const hintOf = (key: string): { desc: string; formula: string } => ({
  desc: i18n.global.t(`apiAggregation.metrics.${key}.desc`),
  formula: i18n.global.t(`apiAggregation.metrics.${key}.formula`),
});

// rowsOf 节点明细行：只读字段列表，ID 等长文本使用等宽字体并允许换行复制。
// withRelations 为 false 时省略父节点 ID：下级节点的父节点已在明细栏内展示。
// 节点自身 ID 已作为可复制 chip 放在标题行右侧，不再重复出现在明细行中。
const rowsOf = (node: ApiTreeNode, withRelations = true): DetailRow[] => {
  const rows: DetailRow[] = [
    {
      label: i18n.global.t("apiAggregation.nodeHits"),
      value: String(node.hits),
      hint: hintOf("hits"),
    },
  ];
  // 非固定值节点补充自身变体离散度：固定值节点取值恒定，没有该指标
  if (!isFixedValueType(node.vType)) {
    rows.push({
      label: i18n.global.t("apiAggregation.detailVariantDispersion"),
      value: `${variantDispersionPercent(node.variantDispersion)}%`,
      hint: hintOf("variantDispersion"),
    });
  }
  rows.push(
    {
      label: i18n.global.t("apiAggregation.nodeLastHit"),
      value: formatTime(node.lastHitTime),
    },
    {
      label: i18n.global.t("apiAggregation.nodeCreateTime"),
      value: formatTime(node.createTime),
    },
    {
      label: i18n.global.t("apiAggregation.nodeDepth"),
      value: String(node.depth),
    },
  );
  // 名称集合节点处于树最底层，结构上不可能有子节点，直接子节点数恒为 0，不展示该行
  if (!isTerminalNodeType(node.nType)) {
    rows.push({
      label: i18n.global.t("apiAggregation.detailChildsCount"),
      value: String(node.childsCount),
      hint: hintOf("childsCount"),
    });
  }
  if (withRelations) {
    rows.push({
      label: i18n.global.t("apiAggregation.detailParentID"),
      value: node.parent,
      copy: true,
    });
  }
  return rows;
};

// rows 选中节点的明细行
const rows = computed<DetailRow[]>(() => (props.node ? rowsOf(props.node) : []));

// nodeVTypeMeta 节点数据类型标签与展示色：列表内下级节点共用
const nodeVTypeMeta = (node: ApiTreeNode): { label: string; color: string } =>
  valueTypeMetaOf(node.vType);

// isMethod 当前查看的是否为方法节点：方法节点的下级归属同一条 API 元信息，
// 不再作为树节点展示，统一收在本栏内展示
const isMethod = computed<boolean>(() => (props.node ? isMethodNodeType(props.node.nType) : false));

// onViewMeta 跳转到 API 元信息列表：上抛方法节点 ID，由页面切换 tab 并定位高亮
const onViewMeta = (): void => {
  if (props.node) {
    emits("viewMeta", props.node.id);
  }
};

// MethodStatusGroup 方法节点下的一个状态码及其名称集合子节点（查询参数 / 请求头 / 响应头）
interface MethodStatusGroup {
  status: ApiTreeNode;
  nameSets: ApiTreeNode[];
}

const statusGroups = ref<MethodStatusGroup[]>([]);
const statusLoading = ref(false);
const statusError = ref("");

// fetchChildren 请求某节点的直接子节点；失败时返回 null，由调用方统一记录提示
const fetchChildren = async (parentID: string): Promise<ApiTreeNode[] | null> => {
  let nodes: ApiTreeNode[] | null = null;
  await getResponse<ApiTreeChildrenOut>(apiTreeChildren({ parentID }), async (rsp) => {
    nodes = rsp.data.children ?? [];
  });
  return nodes;
};

// loadSeq 加载序号：快速切换节点或开关时，只有最后一次加载允许写入结果
let loadSeq = 0;

// loadMethodStatuses 按「状态码 → 名称集合」两级加载方法节点的下级节点
const loadMethodStatuses = async (method: ApiTreeNode): Promise<void> => {
  const seq = ++loadSeq;
  statusGroups.value = [];
  statusError.value = "";
  statusLoading.value = true;
  const statusNodes = await fetchChildren(method.id);
  if (seq !== loadSeq) {
    return;
  }
  if (statusNodes === null) {
    statusError.value = i18n.global.t("apiAggregation.treeLoadFailed");
    statusLoading.value = false;
    return;
  }
  const groups: MethodStatusGroup[] = [];
  for (const status of statusNodes) {
    const nameSets = status.childsCount > 0 ? await fetchChildren(status.id) : [];
    if (seq !== loadSeq) {
      return;
    }
    if (nameSets === null) {
      statusError.value = i18n.global.t("apiAggregation.treeLoadFailed");
    }
    groups.push({ status, nameSets: nameSets ?? [] });
  }
  statusGroups.value = groups;
  statusLoading.value = false;
};

// 打开明细栏且查看方法节点时加载下级；关闭或切换到其它节点时清理，避免展示过期内容
watch(
  [() => props.modelValue, () => props.node],
  ([opened, node]) => {
    if (!opened || !node || !isMethodNodeType(node.nType)) {
      loadSeq += 1;
      statusGroups.value = [];
      statusError.value = "";
      statusLoading.value = false;
      return;
    }
    void loadMethodStatuses(node);
  },
  { immediate: true },
);
</script>

<style scoped>
/* 抽屉内容可能挂在很高的树页面容器内，默认 absolute 会随页面滚动、内容停在页面顶部；
   固定到视口并顶到页面顶部，保证无论树展开多少、页面滚到哪里，明细内容都直接可见 */
.api-node-detail-drawer {
  position: fixed !important;
  top: 0 !important;
  height: 100dvh !important;
  z-index: 2001 !important;
}

/* 抽屉内容容器撑满可用高度，并作为左缘拖拽手柄的定位基准 */
.api-node-detail {
  position: relative;
  min-height: 0;
}

/* 明细正文独立滚动：方法节点展开的下级节点较多时，标题栏保持固定 */
.api-node-detail-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
}

/* 拖拽期间关闭抽屉 width 过渡，避免拖动跟手性变差 */
.api-node-detail-resizing {
  transition: none;
}

/* 左缘拖拽手柄按 placement="outside" 贴到抽屉外侧，需放开内容区横向裁剪 */
/* stylelint-disable selector-class-pattern -- Vuetify 内部 BEM 元素名 */
:deep(.v-navigation-drawer__content) {
  overflow: visible;
}
/* stylelint-enable selector-class-pattern */
</style>
