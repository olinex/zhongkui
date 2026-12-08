<template>
  <main-layout current-nav="traffic">
    <template #body>
      <!-- 汇总作为 tab 容器的 header 与列表共享同一卡片表面，避免两卡片之间露出页面底色 -->
      <tab-view v-model="activeTab" :items="tabs">
        <template #header>
          <fingerprint-summary-cards />
        </template>

        <!-- 客户端 / 服务端两个 tab 共用同一列表接口，仅以 filterBy.dimension 注入各自维度；
             首次切到该 tab 后才挂载列表，未进入的 tab 不发起请求，挂载后保持存活 -->
        <template #client>
          <search-table
            v-if="mountedTabs.client"
            ref="clientTableRef"
            :list-request="clientListRequest"
            :options-request="dimensionListOptions"
            :default-order-by="defaultOrderBy"
            :project-fields="projectFields"
            :actions="clientRowActions"
            model-name="fingerprintSignature"
            storage-key="traffic:fingerprint-client"
          />
        </template>

        <template #server>
          <search-table
            v-if="mountedTabs.server"
            ref="serverTableRef"
            :list-request="serverListRequest"
            :options-request="dimensionListOptions"
            :default-order-by="defaultOrderBy"
            :project-fields="projectFields"
            :actions="serverRowActions"
            model-name="fingerprintSignature"
            storage-key="traffic:fingerprint-server"
          />
        </template>
      </tab-view>

      <!-- 标签统计：词云 + 命中趋势热力图，按当前行签名与所属 tab 维度统计 -->
      <api-meta-tag-stats-dialog
        v-model="tagStatsOpen"
        :title="$t('fingerprint.tagStats.title')"
        :subtitle="tagStatsSignature"
        :stats-request="tagStatsRequest"
        :empty-text="$t('fingerprint.tagStats.empty')"
      />
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Traffic Fingerprint
meta:
  title: title.fingerprint
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="traffic-fingerprint">
import type { AxiosPromise } from "axios";
import type { SortItem } from "vuetify/lib/components/VDataTable/composables/sort.mjs";

import { dimensionListGet, dimensionListOptions, fingerprintTagStats } from "@/apis/traffic";
import type { FingerprintDimension, TagStatsQuery } from "@/apis/@types/traffic";
import type { ItemActions, SearchIn } from "@/components/@types/table";
import { useAppStore } from "@/stores/app";
import i18n from "@/utils/i18n";
import { HTTP_TRANSPORT_MODEL_KEY } from "@/utils/rego";

// FingerprintTab 两个 tab 的标识：客户端 / 服务端指纹签名
type FingerprintTab = "client" | "server";

// DIMENSION_OF_TAB tab → 后端维度取值：两个 tab 共用同一列表接口，仅靠该字段区分
const DIMENSION_OF_TAB: Record<FingerprintTab, FingerprintDimension> = {
  client: "fpTcpClientSig",
  server: "fpTcpServerSig",
};

const appStore = useAppStore();

// 两个内容区由 tab 分页栏切换，默认停在客户端指纹签名
const activeTab = ref<string>("client");

// isFingerprintTab 判断 tab 分页键是否属于两个已知维度
const isFingerprintTab = (value: string): value is FingerprintTab =>
  value === "client" || value === "server";

// mountedTabs 各 tab 是否已首次激活：未激活的 tab 不渲染列表，避免进入页面即发起两次请求；
// 激活后保持挂载，往返切 tab 不重复加载
const mountedTabs = ref<Record<FingerprintTab, boolean>>({ client: true, server: false });

watch(activeTab, (tab) => {
  if (isFingerprintTab(tab)) {
    mountedTabs.value[tab] = true;
  }
});

// tabs 两个 tab 的标签（文案随语言切换）
const tabs = computed(() => [
  { key: "client", label: i18n.global.t("fingerprint.tab.client") },
  { key: "server", label: i18n.global.t("fingerprint.tab.server") },
]);

// 默认排序：命中次数倒序，最活跃的签名置顶
const defaultOrderBy: SortItem[] = [{ key: "hits", order: "desc" }];

// projectFields 字段投影：列表仅返回可见列 + 行操作依赖的维度值字段（该列被隐藏时行操作仍可用）
const projectFields = (visible: string[]): string[] => ["item", ...visible];

// listRequestOf 列表请求包装：维度与模型都是接口的必选过滤字段，在统一查询载荷的
// filterBy 中以等值条件注入（与页面上的其它筛选条件保持 AND）
const listRequestOf =
  (dimension: FingerprintDimension) =>
  (req: SearchIn): AxiosPromise =>
    dimensionListGet({
      ...req,
      filterBy: {
        ...req.filterBy,
        dimension: { action: "eq", value: dimension },
        model: { action: "eq", value: HTTP_TRANSPORT_MODEL_KEY },
      },
    });

// clientListRequest / serverListRequest 两个 tab 的列表请求，仅维度取值不同
const clientListRequest = listRequestOf(DIMENSION_OF_TAB.client);
const serverListRequest = listRequestOf(DIMENSION_OF_TAB.server);

// ---- 行操作：仅「标签统计」（只读页面，不提供创建 / 编辑 / 删除入口）----
const tagStatsOpen = ref(false);
// tagStatsTab 当前统计行所属 tab（决定 dimension）
const tagStatsTab = ref<FingerprintTab>("client");
// tagStatsSignature 当前统计的指纹签名串，同时作为弹窗副标题
const tagStatsSignature = ref("");

// openTagStats 按行打开标签统计弹窗：维度来自所属 tab，统计对象为当前行签名
const openTagStats = (tab: FingerprintTab, item: Record<string, unknown>): void => {
  tagStatsTab.value = tab;
  tagStatsSignature.value = String(item.item ?? "");
  tagStatsOpen.value = true;
};

// rowActionsOf 行操作构造器：行操作集合按 tab 固定，避免模板内每次渲染重建函数
const rowActionsOf =
  (tab: FingerprintTab) =>
  (item: Record<string, unknown>): ItemActions => ({
    tagStats: () => openTagStats(tab, item),
  });

const clientRowActions = rowActionsOf("client");
const serverRowActions = rowActionsOf("server");

// tagStatsRequest 标签统计请求：维度 + 签名串确定统计对象，时间范围 / 聚焦标签 / TopN 由弹窗给出
const tagStatsRequest = (query: TagStatsQuery): AxiosPromise =>
  fingerprintTagStats({
    dimension: DIMENSION_OF_TAB[tagStatsTab.value],
    item: tagStatsSignature.value,
    ...query,
  });

// FingerprintTableExposed 列表对外暴露的最小能力：租户切换后按新租户重新查询
interface FingerprintTableExposed {
  query: () => Promise<void>;
}

const clientTableRef = useTemplateRef<FingerprintTableExposed>("clientTableRef");
const serverTableRef = useTemplateRef<FingerprintTableExposed>("serverTableRef");

// 租户由全局按钮统一切换：两侧列表按新租户重新查询（汇总卡片在自身组件内监听租户变化）
watch(
  () => appStore.tenant,
  async () => {
    await Promise.all([clientTableRef.value?.query(), serverTableRef.value?.query()]);
  },
);
</script>
