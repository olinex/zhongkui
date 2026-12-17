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
            :options-request="apiMetaListOptionsWithProtocol"
            :default-order-by="defaultOrderBy"
            :highlight-row="isHighlightRow"
            :actions="metaRowActions"
            :project-fields="metaProjectFields"
            :perms="{ actions: { feedback: Perm.feedbackLoop.feedback.create } }"
            model-name="apiMeta"
            storage-key="traffic:api-meta"
          >
            <!-- 协议列：http1 / http2 的文案由后端 apiProtocol 枚举类下发，
                 同一 api + method 的双协议元信息因此可直接区分，不做合并 -->
            <template #cell-protocol="{ value }">
              <v-chip
                size="x-small"
                variant="tonal"
                :color="protocolColor(value)"
                class="font-mono"
              >
                {{ protocolLabel(value) }}
              </v-chip>
            </template>
          </search-table>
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

      <!-- 识别反馈：行操作「反馈」打开共享弹窗，锚点为该行 API 元信息 -->
      <identification-feedback-dialog v-model="feedbackOpen" :anchor="feedbackAnchor" />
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
import type { MetaOut } from "@/components/@types/meta";
import type { ItemActions } from "@/components/@types/table";
import type { FilterItem } from "@/components/forms/ExpressionField.vue";
import { Perm } from "@/perms";
import { BackendDataType, SearchAction } from "@/types";
import { EnumClass, enumLabelOf, enumOptionsOf, ensureEnum } from "@/utils/enums";
import i18n from "@/utils/i18n";
import { feedbackSubjectRef, identificationDomainValue } from "@/utils/feedbackLoop";
import type { IdentificationFeedbackAnchor } from "@/utils/feedbackLoop";

const route = useRoute();
const router = useRouter();

// tagStatsOpen / tagStatsMeta 标签统计弹窗状态：按行打开，一次只统计一条元信息
const tagStatsOpen = ref(false);
const tagStatsMeta = ref<ApiMetaItem | null>(null);

// tagStatsSubtitle 标签统计弹窗副标题：请求方法 + API 路径模板，明确当前统计对象
const tagStatsSubtitle = computed<string>(() =>
  tagStatsMeta.value ? `${tagStatsMeta.value.method} ${tagStatsMeta.value.api}` : "",
);

// apiMetaTagStatsRequest 标签统计请求：以当前行的元信息 ID 与协议补全统计对象，
// 时间范围 / 聚焦标签 / 词云 TopN 由通用标签统计弹窗给出。
// 统计范围由协议推导（协议与目标模型一一映射）：传 http2 即统计 h2 模型，h1 不做额外限定
const apiMetaTagStatsRequest = (query: TagStatsQuery): AxiosPromise =>
  apiMetaTagStats({
    id: tagStatsMeta.value?.id ?? "",
    protocol: tagStatsMeta.value?.protocol,
    ...query,
  });

// PROTOCOL_COLORS 协议展示色：h1 / h2 以不同色区分同一 api + method 的两行元信息
const PROTOCOL_COLORS: Record<string, string> = {
  http1: "blue-grey",
  http2: "purple",
};

// protocolLabel 协议展示文案：经 apiProtocol 枚举解析（枚举未命中时回退原始取值，不出现空白）
const protocolLabel = (value: unknown): string =>
  enumLabelOf(EnumClass.apiProtocol, String(value ?? ""));

// protocolColor 协议展示色：未知取值回退中性灰
const protocolColor = (value: unknown): string => PROTOCOL_COLORS[String(value ?? "")] ?? "grey";

// protocolOptions 协议筛选项：title 取枚举 label（已按当前语言翻译），
// value 为后端接受的协议取值，随查询载荷写入 filterBy.protocol
const protocolOptions = computed(() => enumOptionsOf(EnumClass.apiProtocol));

// apiMetaListOptionsWithProtocol API 元信息列表元信息包装：后端把 protocol 声明为
// 带 oneof=http1 http2 校验的字符串筛选字段（OPTIONS 不下发可选项），此处提升为枚举下拉，
// 用户只能在 http1 / http2 之间选择，避免手输非法协议值被后端拒绝（400）。
// 其余字段元信息保持后端下发原样，不做改写
const apiMetaListOptionsWithProtocol = async (): Promise<AxiosPromise> => {
  // 先确保协议枚举已按当前语言缓存，enumOptionsOf 才能立即返回完整选项
  await ensureEnum(EnumClass.apiProtocol);
  const rsp = await apiMetaListOptions();
  const options = rsp.data?.data as MetaOut | undefined;
  const protocolField = options?.filterBy.find((item) => item.name === "protocol");
  if (protocolField) {
    protocolField.type = BackendDataType.ENUM;
    protocolField.options = protocolOptions.value;
  }
  return rsp;
};

// 协议列文案与协议筛选项均经枚举注册表解析，页面挂载时预取（缓存到达后自动刷新）；
// 识别域枚举供反馈弹窗展示识别域与构造锚点，一并预取
onMounted(async () => {
  await Promise.all([
    ensureEnum(EnumClass.apiProtocol),
    ensureEnum(EnumClass.identificationDomain),
  ]);
});

// metaProjectFields 字段投影：在可见列基础上始终携带 protocol 与 method / api——协议决定行操作
// 「查看 HTTP 传输」的目标视图与标签统计的模型范围，method + api + 协议共同构成识别反馈的锚点，
// 隐藏这些列时仍需取到对应字段
const metaProjectFields = (visible: string[]): string[] => [
  "id",
  "protocol",
  "method",
  "api",
  ...visible,
];

// feedbackOpen / feedbackAnchor 识别反馈弹窗状态：按行打开，一次只评估一条元信息
const feedbackOpen = ref(false);
const feedbackAnchor = ref<IdentificationFeedbackAnchor | null>(null);

// metaFeedbackAnchor 元信息反馈锚点：相关主体与目标主体都是该元信息（元信息 ID 定位，
// 描述为「方法 + API（协议）」），context 携带协议供后端按协议核对；元信息不按模型区分，故不填模型
const metaFeedbackAnchor = (item: Record<string, unknown>): IdentificationFeedbackAnchor => {
  const ref = feedbackSubjectRef(
    `${String(item.method ?? "")} ${String(item.api ?? "")}（${protocolLabel(item.protocol)}）`,
  );
  return {
    domain: identificationDomainValue("api"),
    relatedID: String(item.id),
    relatedRef: ref,
    targetID: String(item.id),
    targetRef: ref,
    context: { protocol: String(item.protocol ?? "") },
  };
};

// metaRowActions API 元信息行操作：
// 「查看 HTTP 传输」按元信息所属协议分派到对应流量视图（h2 → 明文 HTTP/2 传输列表，
// h1 → HTTP 传输列表），两侧列表均支持 api / method 等值筛选，故以同一组条件精确定位传输记录；
// 「标签统计」打开词云 + 时序热力图弹窗，按当前行的时间窗口内标签命中统计；
// 「反馈」打开共享弹窗，准确 / 不准确与原因在弹窗内选择并确认
const metaRowActions = (item: Record<string, unknown>): ItemActions => ({
  viewTransports: () => {
    void router.push({
      name: "Traffic List",
      params: {
        ...route.params,
        type: item.protocol === "http2" ? "http2-transport" : "http-transport",
      },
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
  feedback: () => {
    feedbackAnchor.value = metaFeedbackAnchor(item);
    feedbackOpen.value = true;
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
