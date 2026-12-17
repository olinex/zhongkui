<template>
  <div class="api-tree-node">
    <div
      class="api-tree-row api-tree-row-link d-flex flex-wrap align-center ga-2 py-1"
      :style="rowStyle"
      @click="onRowClick"
    >
      <!-- 展开 / 收起：仅存在树内子节点时可点；方法节点的下级归属 API 元信息，
           统一收在明细栏展示，因此方法行按叶子节点处理，留同宽占位保持同级对齐 -->
      <v-btn
        v-if="node.childsCount > 0 && !isMethod"
        :icon="expandedIcon"
        variant="text"
        size="x-small"
        density="comfortable"
        :loading="isLoading(node.id)"
        @click.stop="onToggle"
      />
      <span v-else class="api-tree-placeholder" />

      <!-- 协议层节点（http1 / http2）只做分组：以分组图标与路径段节点区分，
           协议不属于 API 路径，也不对应任何流量记录 -->
      <v-icon
        v-if="isProtocol"
        icon="mdi-layers-outline"
        size="x-small"
        class="api-tree-group-icon text-on-surface-variant"
      />
      <span class="font-mono text-body-medium text-break">{{ displayKey }}</span>
      <v-chip size="x-small" variant="tonal" :color="typeColor">{{ typeLabel }}</v-chip>
      <v-chip
        v-if="showValueType"
        size="x-small"
        variant="outlined"
        :color="valueTypeMeta.color"
        class="font-mono"
      >
        {{ valueTypeMeta.label }}
      </v-chip>

      <!-- 非固定值节点展示自身变体离散度：变体数 / 命中次数，悬停给出解释与公式 -->
      <v-tooltip
        v-if="showValueType"
        location="top"
        :max-width="TOOLTIP_MAX_WIDTH"
      >
        <template #activator="{ props: dispersionProps }">
          <v-chip
            v-bind="dispersionProps"
            size="x-small"
            variant="text"
            class="api-tree-dispersion text-on-surface-variant"
            prepend-icon="mdi-shuffle-variant"
          >
            {{ variantDispersionPercent(node.variantDispersion) }}%
          </v-chip>
        </template>
        <metric-explain
          :desc="$t('apiAggregation.metrics.variantDispersion.desc')"
          :formula="$t('apiAggregation.metrics.variantDispersion.formula')"
        />
      </v-tooltip>

      <!-- 非方法节点展示直接子节点数量：悬停给出解释与公式 -->
      <v-tooltip
        v-if="!isMethod && node.childsCount > 0"
        location="top"
        :max-width="TOOLTIP_MAX_WIDTH"
      >
        <template #activator="{ props: countProps }">
          <v-chip
            v-bind="countProps"
            size="x-small"
            variant="text"
            class="api-tree-count text-on-surface-variant ms-auto"
            prepend-icon="mdi-file-tree-outline"
          >
            {{ node.childsCount }}
          </v-chip>
        </template>
        <metric-explain
          :desc="$t('apiAggregation.metrics.childsCount.desc')"
          :formula="$t('apiAggregation.metrics.childsCount.formula')"
        />
      </v-tooltip>

      <!-- 方法节点对应一条 API 元信息：紧跟类型标签展示不含端点的 API 路径标识，
           超长时省略、悬停查看完整值 -->
      <span
        v-if="isMethod"
        class="api-tree-api-path font-mono zk-text-micro text-on-surface-variant text-truncate"
        :title="apiIdentifier"
      >
        {{ apiIdentifier }}
      </span>

      <!-- 批量按层展开 / 收起：对当前子树整体多显示 / 少显示一层，避免逐行点开，
           方法节点的下级归属 API 元信息、由明细栏承载，不在树内批量处理 -->
      <div v-if="!isMethod && node.childsCount > 0" class="d-flex align-center">
        <v-btn
          icon="mdi-collapse-all-outline"
          variant="text"
          size="x-small"
          density="comfortable"
          class="text-on-surface-variant"
          :title="$t('apiAggregation.batchCollapse')"
          :aria-label="$t('apiAggregation.batchCollapse')"
          :disabled="!isExpanded(node.id)"
          @click.stop="collapseLayer(node)"
        />
        <v-btn
          icon="mdi-expand-all-outline"
          variant="text"
          size="x-small"
          density="comfortable"
          class="text-on-surface-variant"
          :title="$t('apiAggregation.batchExpand')"
          :aria-label="$t('apiAggregation.batchExpand')"
          @click.stop="expandLayer(node)"
        />
      </div>
    </div>

    <!-- 子节点加载失败：保留展开入口，用户可再次点击重试 -->
    <v-alert v-if="errorOf(node.id)" type="error" variant="tonal" density="compact" class="mx-4">
      {{ errorOf(node.id) }}
    </v-alert>

    <!-- 递归渲染子节点：数据与展开状态由 ApiTreePanel 统一持有，子层按 depth 缩进；
         方法节点的下级不在树内展开，明细由右侧栏承载 -->
    <api-tree-node
      v-for="child in expandedChildren"
      :key="child.id"
      :node="child"
      :depth="depth + 1"
      :api-path="childAPIPath"
      :children-of="childrenOf"
      :is-expanded="isExpanded"
      :is-loading="isLoading"
      :error-of="errorOf"
      :expand-layer="expandLayer"
      :collapse-layer="collapseLayer"
      @toggle="onToggleChild"
      @details="onDetailsChild"
    />
  </div>
</template>

<script setup lang="ts" name="api-tree-node">
import type { ApiTreeNode } from "@/apis/@types/traffic";
import {
  isEndpointNodeType,
  isFixedValueType,
  isMethodNodeType,
  isProtocolNodeType,
  isSegmentNodeType,
  nodeDisplayKey,
  nodeTypeColor,
  nodeTypeLabel,
  valueTypeMetaOf,
  variantDispersionPercent,
} from "@/utils/apitree";

const props = defineProps<{
  node: ApiTreeNode;
  depth: number;
  // apiPath 祖先累加出的 API 路径（不含端点，路径段逐级追加）：
  // 方法节点据此展示路径标识，其余节点用于向下传递
  apiPath: string;
  // 以下读取入口由 ApiTreePanel 统一提供：缓存 / 展开 / 加载 / 错误状态只在一处持有，
  // 递归逐层透传，避免每个节点各自维护一份状态
  childrenOf: (id: string) => ApiTreeNode[] | undefined;
  isExpanded: (id: string) => boolean;
  isLoading: (id: string) => boolean;
  errorOf: (id: string) => string;
  // expandLayer / collapseLayer 批量按层展开 / 收起：加载与展开状态由 ApiTreePanel 统一执行
  expandLayer: (node: ApiTreeNode) => void;
  collapseLayer: (node: ApiTreeNode) => void;
}>();

const emits = defineEmits<{
  toggle: [node: ApiTreeNode];
  details: [node: ApiTreeNode];
}>();

// TOOLTIP_MAX_WIDTH 指标说明悬浮层的最大宽度：需容纳解释与公式两行且不遮挡树内容
const TOOLTIP_MAX_WIDTH = 300;

// isMethod 当前节点是否为方法节点：方法节点与元信息行一一对应。
const isMethod = computed<boolean>(() => isMethodNodeType(props.node.nType));

// isProtocol 当前节点是否为协议层节点：协议层是 API 身份的分组层，
// 展示上与路径段节点区分，且不参与 API 路径累加
const isProtocol = computed<boolean>(() => isProtocolNodeType(props.node.nType));

// displayKey 节点展示键：内置集合节点翻译为可读名称，其余节点直接展示 key
const displayKey = computed<string>(() => nodeDisplayKey(props.node.key));

// typeLabel / typeColor 节点类型文案与展示色
const typeLabel = computed<string>(() => nodeTypeLabel(props.node.nType));
const typeColor = computed<string>(() => nodeTypeColor(props.node.nType));

// valueTypeMeta 数据类型标签与展示色
const valueTypeMeta = computed(() => valueTypeMetaOf(props.node.vType));

// showValueType 固定值类型（fix）的 key 即字面值，数据类型 chip 无额外信息量，省略展示
const showValueType = computed<boolean>(() => !isFixedValueType(props.node.vType));

// apiSegmentLabel 路径段在 API 标识中的展示：固定段取原始值，动态段取值类型标签（与后端 matchLabel 一致）
const apiSegmentLabel = computed<string>(() =>
  isFixedValueType(props.node.vType) ? props.node.key : valueTypeMetaOf(props.node.vType).label,
);

// childAPIPath 传给子节点的 API 路径（不含端点）：端点为起点，路径段逐级追加；
// 协议层节点只是分组，协议不属于 API 路径，原样透传
const childAPIPath = computed<string>(() => {
  if (isProtocol.value) {
    return props.apiPath;
  }
  if (isEndpointNodeType(props.node.nType)) {
    return "";
  }
  if (isSegmentNodeType(props.node.nType)) {
    return props.apiPath ? `${props.apiPath}/${apiSegmentLabel.value}` : apiSegmentLabel.value;
  }
  return props.apiPath;
});

// apiIdentifier 方法节点对应的 API 路径标识（不含端点）：方法自身不计入路径，
// 前后补斜杠与元信息的路径部分一致（如 /api/v1/traffic/ipv4-tcp/list/）
const apiIdentifier = computed<string>(() => {
  if (!isMethod.value) {
    return "";
  }
  return props.apiPath ? `/${props.apiPath}/` : "/";
});

const expandedIcon = computed<string>(() =>
  props.isExpanded(props.node.id) ? "mdi-chevron-down" : "mdi-chevron-right",
);

// rowStyle 层级缩进：每层 24px，基线留 16px 与面板内边距对齐；
// 右侧同样留 16px，使行尾数量徽标与左侧展开按钮的边距对称
const rowStyle = computed<Record<string, string>>(() => ({
  paddingLeft: `${props.depth * 24 + 16}px`,
  paddingRight: "16px",
}));

// expandedChildren 展开态下的已缓存子节点；未展开或尚未加载时为空
const expandedChildren = computed<ApiTreeNode[]>(() => {
  if (!props.isExpanded(props.node.id)) {
    return [];
  }
  return props.childrenOf(props.node.id) ?? [];
});

const onToggle = (): void => {
  emits("toggle", props.node);
};

const onToggleChild = (node: ApiTreeNode): void => {
  emits("toggle", node);
};

// onRowClick 行点击：打开右侧节点明细栏
const onRowClick = (): void => {
  emits("details", props.node);
};

const onDetailsChild = (node: ApiTreeNode): void => {
  emits("details", node);
};
</script>

<style scoped>
/* 占位与展开按钮同宽，保证无子节点时 key 与父层级对齐 */
.api-tree-placeholder {
  display: inline-block;
  flex: 0 0 28px;
  width: 28px;
}

/* API 标识：限制在行内宽度，超长时省略，完整值经 title 提示 */
.api-tree-api-path {
  max-width: 100%;
  min-width: 0;
}

/* 直接子节点数量徽标：等宽数字，保证同级行的数量列对齐 */
.api-tree-count {
  font-variant-numeric: tabular-nums;
}

/* 变体离散度：等宽数字，百分比在各级行对齐 */
.api-tree-dispersion {
  font-variant-numeric: tabular-nums;
}

/* 可打开的明细行：整行可点击并以 pointer 提示，hover 时叠加浅色背景 */
.api-tree-row-link {
  cursor: pointer;
  border-radius: var(--zk-radius-sm);
}

.api-tree-row-link:hover {
  background-color: rgb(var(--v-theme-primary), 0.08);
}
</style>
