<template>
  <main-layout current-nav="traffic">
    <template #body>
      <tab-view
        v-model="activeTab"
        :items="[
          { key: 'meta', label: $t('model.apiMeta.name') },
          { key: 'tree', label: $t('model.apiNode.name') },
        ]"
      >
        <!-- 汇总作为 tab 容器的 header 与列表共享同一卡片表面，避免两卡片之间露出页面底色 -->
        <template #header>
          <api-aggregation-summary-cards />
        </template>

        <!-- API 元信息：只读列表，不提供创建 / 行操作入口；
             从方法节点明细栏跳转后，本表按 id 精确过滤并高亮对应行 -->
        <template #meta>
          <search-table
            ref="metaTableRef"
            :list-request="apiMetaListGet"
            :options-request="apiMetaListOptions"
            :default-order-by="defaultOrderBy"
            :highlight-row="isHighlightRow"
            :actions="metaRowActions"
            model-name="apiMeta"
            storage-key="traffic:api-meta"
          />
        </template>

        <template #tree>
          <!-- 首次切到树 tab 后才挂载：未进入该 tab 不发起树的请求；
               挂载后保持存活，来回切 tab 不重复加载 -->
          <api-tree-panel v-if="treeMounted" @details="showNodeDetail" />
        </template>
      </tab-view>

      <!-- 节点明细：组件内部传送到应用最外层，固定于视口右侧；
           方法节点可由明细栏跳转到 API 元信息列表 -->
      <api-tree-node-detail v-model="detailOpen" :node="detailNode" @view-meta="locateMeta" />

      <!-- 标签统计详情：词云 + 时序热力图，按行统计单条 API 元信息 -->
      <api-meta-tag-stats-dialog
        v-model="tagStatsOpen"
        :title="$t('apiAggregation.tagStats.title')"
        :subtitle="tagStatsSubtitle"
        :stats-request="apiMetaTagStatsRequest"
      />
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Traffic Api Aggregation
meta:
  title: title.apiAggregation
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts">
import type { AxiosPromise } from "axios";
import type { SortItem } from "vuetify/lib/components/VDataTable/composables/sort.mjs";

import { apiMetaListGet, apiMetaListOptions, apiMetaTagStats } from "@/apis/traffic";
import type { ApiMetaItem, ApiTreeNode, TagStatsQuery } from "@/apis/@types/traffic";
import type { ItemActions } from "@/components/@types/table";
import type { FilterItem } from "@/components/forms/ExpressionField.vue";
import { SearchAction } from "@/types";
import i18n from "@/utils/i18n";

const route = useRoute();
const router = useRouter();

// tagStatsOpen / tagStatsMeta 标签统计弹窗状态：按行打开，一次只统计一条元信息
const tagStatsOpen = ref(false);
const tagStatsMeta = ref<ApiMetaItem | null>(null);

// tagStatsSubtitle 标签统计弹窗副标题：请求方法 + API 路径模板，明确当前统计对象
const tagStatsSubtitle = computed<string>(() =>
  tagStatsMeta.value ? `${tagStatsMeta.value.method} ${tagStatsMeta.value.api}` : "",
);

// apiMetaTagStatsRequest 标签统计请求：以当前行的元信息 ID 补全统计对象，
// 时间范围 / 聚焦标签 / 词云 TopN 由通用标签统计弹窗给出
const apiMetaTagStatsRequest = (query: TagStatsQuery): AxiosPromise =>
  apiMetaTagStats({ id: tagStatsMeta.value?.id ?? "", ...query });

// metaRowActions API 元信息行操作：
// 「查看 HTTP 传输」跳转到 HTTP 传输列表，以 API 路径模板 + 请求方法作为初始筛选条件；
// 「标签统计」打开词云 + 时序热力图弹窗，按当前行的时间窗口内标签命中统计
const metaRowActions = (item: Record<string, unknown>): ItemActions => ({
  viewTransports: () => {
    void router.push({
      name: "Traffic List",
      params: { ...route.params, type: "http-transport" },
      query: {
        api: String(item.api ?? ""),
        method: String(item.method ?? ""),
      },
    });
  },
  tagStats: () => {
    tagStatsMeta.value = item as unknown as ApiMetaItem;
    tagStatsOpen.value = true;
  },
});

// 两个内容区由 tab 分页栏切换，默认停在 API 元信息
const activeTab = ref("meta");

// treeMounted 树面板是否已挂载：首次切到树 tab 后置位，避免进入页面即发起树的请求
const treeMounted = ref(false);

// detailOpen / detailNode 节点明细侧边栏状态：整页共用一个右栏
const detailOpen = ref(false);
const detailNode = ref<ApiTreeNode | null>(null);

// showNodeDetail 点击树行：记录节点并打开页面内右侧明细栏
const showNodeDetail = (node: ApiTreeNode): void => {
  detailNode.value = node;
  detailOpen.value = true;
};

watch(activeTab, (value) => {
  // 切换 tab 时关闭明细栏，避免侧栏停留在另一 tab 的内容之上
  detailOpen.value = false;
  if (value === "tree") {
    treeMounted.value = true;
  }
});

// 默认排序：最近命中的 API 置顶
const defaultOrderBy: SortItem[] = [{ key: "lastHitTime", order: "desc" }];

// MetaTableExposed 元信息表格对外暴露的最小能力：定位某条记录时改写筛选并重新查询
interface MetaTableExposed {
  filterBy: FilterItem[];
  query: () => Promise<void>;
}

const metaTableRef = useTemplateRef<MetaTableExposed>("metaTableRef");

// highlightID 当前高亮的元信息 ID：与树节点对应的 API 元信息行 ID 一致
const highlightID = ref("");

// isHighlightRow 行高亮判定：仅当存在高亮目标且行 ID 命中时高亮
const isHighlightRow = (item: Record<string, unknown>): boolean => {
  return highlightID.value !== "" && item.id === highlightID.value;
};

// locateMeta 明细栏跳转：切到元信息 tab，按方法节点 ID（即元信息 ID）过滤并高亮对应行。
// 先清空既有筛选条件再注入 id 等值条件，确保目标记录必在结果中（高亮行不会被其它条件过滤掉）
const locateMeta = async (methodID: string): Promise<void> => {
  highlightID.value = methodID;
  activeTab.value = "meta";
  await nextTick();
  const table = metaTableRef.value;
  if (!table) {
    return;
  }
  table.filterBy = [
    {
      field: { value: "id", title: i18n.global.t("model.apiMeta.field.id") },
      action: { value: SearchAction.EQUAL, title: i18n.global.t("option.search.eq") },
      value: { value: methodID, title: methodID },
    },
  ];
  await table.query();
};
</script>
