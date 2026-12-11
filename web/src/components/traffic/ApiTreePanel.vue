<template>
  <div class="api-tree-panel py-2">
    <div v-if="rootLoading" class="d-flex justify-center pa-8">
      <v-progress-circular indeterminate color="primary" />
    </div>

    <v-alert v-else-if="rootError" type="error" variant="tonal" class="mx-4">
      <div class="d-flex flex-wrap align-center justify-space-between ga-2">
        <span>{{ rootError }}</span>
        <v-btn prepend-icon="mdi-refresh" variant="text" size="small" @click="refresh">
          {{ $t("apiAggregation.treeRefresh") }}
        </v-btn>
      </div>
    </v-alert>

    <v-alert v-else-if="rootNodes.length === 0" type="info" variant="tonal" class="mx-4">
      {{ $t("apiAggregation.treeEmpty") }}
    </v-alert>

    <div v-else class="api-tree">
      <api-tree-node
        v-for="node in rootNodes"
        :key="node.id"
        :node="node"
        :depth="0"
        :api-path="''"
        :children-of="childrenOf"
        :is-expanded="isExpanded"
        :is-loading="isLoading"
        :error-of="errorOf"
        :expand-layer="expandLayer"
        :collapse-layer="collapseLayer"
        @toggle="toggleNode"
        @details="onDetails"
      />
    </div>
  </div>
</template>

<script setup lang="ts" name="api-tree-panel">
import type { ErrorResponse } from "@/apis/@types/base";
import type { ApiTreeChildrenOut, ApiTreeNode } from "@/apis/@types/traffic";
import { apiTreeChildren } from "@/apis/traffic";
import { getResponse } from "@/apis/base";
import { useAppStore } from "@/stores/app";
import { isMethodNodeType } from "@/utils/apitree";
import { EnumClass, ensureEnum } from "@/utils/enums";
import i18n from "@/utils/i18n";

// PRELOAD_MIN 预加载下限：一次首层加载或手动展开后，若本次新增的可见节点不足该值，
// 则自动按广度优先继续加载后代并展开，避免深而窄的树需要用户逐层反复点击
const PRELOAD_MIN = 10;
// MAX_PRELOAD_NODES 单次操作的自动加载节点数上限：达到后停止，剩余节点保留手动展开入口
const MAX_PRELOAD_NODES = 32;
// MAX_PRELOAD_DEPTH 单次操作的自动加载相对层数上限（相对触发节点，不按树的绝对深度）
const MAX_PRELOAD_DEPTH = 5;
// MAX_BATCH_LOAD 单次批量展开最多发起的子节点请求数：批量展开按层串行请求，
// 宽而深的子树可能触发大量请求，达到上限即停止并提示，剩余层级仍可手动展开
const MAX_BATCH_LOAD = 64;

// ROOT_KEY 首层（当前租户端点层）在缓存中的键：接口以缺省 parentID 表示首层
const ROOT_KEY = "";

// PreloadItem 预加载队列元素：node 为待加载后代的父节点，level 为其相对层数
interface PreloadItem {
  node: ApiTreeNode;
  level: number;
}

const appStore = useAppStore();

const emits = defineEmits<{
  // details 查看节点明细：由页面统一渲染页面内右侧明细栏
  details: [node: ApiTreeNode];
}>();

// onDetails 向上转发节点明细事件，由页面在页面容器内打开右侧明细栏
const onDetails = (node: ApiTreeNode): void => {
  emits("details", node);
};

// 已加载节点缓存：key 为父节点 ID（首层用 ROOT_KEY），已加载过的节点不重复请求
const cache = ref(new Map<string, ApiTreeNode[]>());
// expanded 已展开节点 ID 集合
const expanded = ref(new Set<string>());
// loading 正在请求子节点的节点 ID 集合
const loading = ref(new Set<string>());
// errors 子节点加载失败的节点 → 错误文案（保留展开入口供用户重试）
const errors = ref(new Map<string, string>());
// rootLoading 首层加载态；rootError 首层加载失败文案
const rootLoading = ref(false);
const rootError = ref("");

// rootNodes 首层节点：直接读缓存，随缓存写入自动刷新
const rootNodes = computed<ApiTreeNode[]>(() => cache.value.get(ROOT_KEY) ?? []);

// childrenOf / isExpanded / isLoading / errorOf 树状态读取入口：逐层透传给递归节点组件，
// 树状态只由本面板持有，避免每个节点各自维护缓存与展开态
const childrenOf = (id: string): ApiTreeNode[] | undefined => cache.value.get(id);
const isExpanded = (id: string): boolean => expanded.value.has(id);
const isLoading = (id: string): boolean => loading.value.has(id);
const errorOf = (id: string): string => errors.value.get(id) ?? "";

const notifyError = (text: string): void => {
  appStore.notify({
    text,
    timeout: 3000,
    color: "error",
  });
};

// notifyWarning 批量操作的提示：非错误场景（如达到加载上限）不使用错误色
const notifyWarning = (text: string): void => {
  appStore.notify({
    text,
    timeout: 4000,
    color: "warning",
  });
};

// onRequestFailed 接口返回失败：提示后端摘要，缺省回退通用失败文案
const onRequestFailed = async (rsp: ErrorResponse): Promise<void> => {
  notifyError(rsp.summary || i18n.global.t("apiAggregation.treeLoadFailed"));
};

// onRequestAborted 请求未发出 / 无响应：统一提示加载失败
const onRequestAborted = async (): Promise<void> => {
  notifyError(i18n.global.t("apiAggregation.treeLoadFailed"));
};

// fetchChildren 请求某节点的直接子节点：parentID 缺省表示首层（当前租户端点层）；
// 失败时提示错误并返回 null，由调用方决定是否保留重试入口
const fetchChildren = async (parentID?: string): Promise<ApiTreeNode[] | null> => {
  let nodes: ApiTreeNode[] | null = null;
  await getResponse<ApiTreeChildrenOut>(
    apiTreeChildren(parentID ? { parentID } : {}),
    async (rsp) => {
      nodes = rsp.data.children ?? [];
    },
    onRequestFailed,
    onRequestAborted,
    onRequestAborted,
  );
  return nodes;
};

// loadChildren 读取某节点的直接子节点：命中缓存直接返回，未命中才请求并写入缓存；
// 请求失败时记录该节点的错误文案并返回 null，由调用方决定是否跳过该分支
const loadChildren = async (parent: ApiTreeNode): Promise<ApiTreeNode[] | null> => {
  const cached = cache.value.get(parent.id);
  if (cached) {
    return cached;
  }
  loading.value.add(parent.id);
  const nodes = await fetchChildren(parent.id);
  loading.value.delete(parent.id);
  if (nodes === null) {
    errors.value.set(parent.id, i18n.global.t("apiAggregation.treeLoadFailed"));
    return null;
  }
  errors.value.delete(parent.id);
  cache.value.set(parent.id, nodes);
  return nodes;
};

// enqueueExpandable 把仍有树内子节点且尚未缓存的节点按相对层数入队，供广度优先预加载。
// 方法节点的下级归属 API 元信息、改由右侧明细栏按需展示，不参与树内预加载
const enqueueExpandable = (nodes: ApiTreeNode[], level: number, queue: PreloadItem[]): void => {
  for (const node of nodes) {
    if (
      node.childsCount > 0 &&
      !isMethodNodeType(node.nType) &&
      !cache.value.has(node.id)
    ) {
      queue.push({ node, level });
    }
  }
};

// preload 预加载：从已加载的直接子节点出发按广度优先补齐可见节点。
// 直接子节点已满足下限时只加载该层；否则逐层加载后代并自动展开，直到新增可见节点数达到
// PRELOAD_MIN、没有可加载后代、自动加载节点数达到 MAX_PRELOAD_NODES 或相对层数达到
// MAX_PRELOAD_DEPTH。请求顺序 await，避免并发风暴；单次响应可能超出预算，超出后立即停止。
const preload = async (directChildren: ApiTreeNode[]): Promise<void> => {
  if (directChildren.length >= PRELOAD_MIN) {
    return;
  }
  // visible 本次新增可见节点数（直接子节点 + 自动展开加载出的后代）
  let visible = directChildren.length;
  // autoLoaded 本次已自动加载（展开）的节点数
  let autoLoaded = 0;
  const queue: PreloadItem[] = [];
  enqueueExpandable(directChildren, 1, queue);
  while (queue.length > 0) {
    if (visible >= PRELOAD_MIN || autoLoaded >= MAX_PRELOAD_NODES) {
      return;
    }
    const current = queue.shift();
    if (!current || current.level > MAX_PRELOAD_DEPTH || cache.value.has(current.node.id)) {
      continue;
    }
    loading.value.add(current.node.id);
    const nodes = await fetchChildren(current.node.id);
    loading.value.delete(current.node.id);
    if (nodes === null) {
      // 预加载阶段任一请求失败即停止整棵树的预加载：该节点保留手动展开入口，不阻断其它节点
      errors.value.set(current.node.id, i18n.global.t("apiAggregation.treeLoadFailed"));
      return;
    }
    cache.value.set(current.node.id, nodes);
    expanded.value.add(current.node.id);
    autoLoaded += 1;
    visible += nodes.length;
    enqueueExpandable(nodes, current.level + 1, queue);
  }
};

// loadRoot 加载首层并按预加载规则自动展开
const loadRoot = async (): Promise<void> => {
  rootLoading.value = true;
  rootError.value = "";
  const nodes = await fetchChildren();
  rootLoading.value = false;
  if (nodes === null) {
    rootError.value = i18n.global.t("apiAggregation.treeLoadFailed");
    return;
  }
  cache.value.set(ROOT_KEY, nodes);
  await preload(nodes);
};

// refresh 刷新：清空缓存与展开 / 加载 / 错误状态后重新加载首层
const refresh = async (): Promise<void> => {
  cache.value.clear();
  expanded.value.clear();
  loading.value.clear();
  errors.value.clear();
  await loadRoot();
};

// toggleNode 展开 / 收起节点：展开时按需请求子节点（命中缓存则直接展开），
// 加载完成后对该节点执行预加载；方法节点不在树内展开，其下级由明细栏展示
const toggleNode = async (node: ApiTreeNode): Promise<void> => {
  const id = node.id;
  if (expanded.value.has(id)) {
    expanded.value.delete(id);
    return;
  }
  if (cache.value.has(id)) {
    expanded.value.add(id);
    return;
  }
  const nodes = await loadChildren(node);
  if (nodes === null) {
    return;
  }
  expanded.value.add(id);
  await preload(nodes);
};

// VisibleNode 子树中当前已显示的节点及其相对层数（节点自身为 0）
interface VisibleNode {
  node: ApiTreeNode;
  level: number;
}

// collectVisible 按当前展开状态收集子树中已显示的节点：
// 只有展开节点的子节点才会显示，未加载的节点不可能处于展开态，无需遍历
const collectVisible = (node: ApiTreeNode): VisibleNode[] => {
  const visible: VisibleNode[] = [{ node, level: 0 }];
  for (let i = 0; i < visible.length; i += 1) {
    const current = visible[i];
    if (!expanded.value.has(current.node.id)) {
      continue;
    }
    for (const child of cache.value.get(current.node.id) ?? []) {
      visible.push({ node: child, level: current.level + 1 });
    }
  }
  return visible;
};

// expandLayer 把子树整体再展开一层：对当前已显示且仍有下级的节点统一加载并展开，
// 一次点击只多显示一层，避免逐行点开；方法节点的下级归属元信息，不在树内展开。
// 单个节点加载失败只记录错误并跳过，不中断整批；达到 MAX_BATCH_LOAD 次请求即停止并提示
const expandLayer = async (node: ApiTreeNode): Promise<void> => {
  const targets = collectVisible(node).filter(
    (item) =>
      item.node.childsCount > 0 &&
      !isMethodNodeType(item.node.nType) &&
      !expanded.value.has(item.node.id),
  );
  let loads = 0;
  for (const target of targets) {
    const cached = cache.value.get(target.node.id);
    const children = cached ?? (await loadChildren(target.node));
    if (children === null) {
      continue;
    }
    expanded.value.add(target.node.id);
    if (!cached && ++loads >= MAX_BATCH_LOAD) {
      notifyWarning(i18n.global.t("apiAggregation.batchLimitReached", { limit: MAX_BATCH_LOAD }));
      return;
    }
  }
};

// collapseLayer 收起子树最外一层：折叠相对层数最深一层节点的父节点，
// 使可见层数整体减少一层；节点自身未展开时没有可收起的层级
const collapseLayer = (node: ApiTreeNode): void => {
  const visible = collectVisible(node);
  const maxLevel = visible.reduce((max, item) => Math.max(max, item.level), 0);
  if (maxLevel === 0) {
    return;
  }
  for (const item of visible) {
    if (item.level === maxLevel - 1 && expanded.value.has(item.node.id)) {
      expanded.value.delete(item.node.id);
    }
  }
};

// 租户切换后树内容整体失效：清空缓存并按首层重新加载
watch(
  () => appStore.tenant,
  async () => {
    await refresh();
  },
);

onMounted(async () => {
  // 节点类型 / 值类型的文案与数值取值空间均由后端枚举类下发：先预取两个枚举类，
  // 避免首帧按原始数值渲染 chip，同时保证结构性判断能解析出「方法节点」等符号名对应的数值
  await Promise.all([ensureEnum(EnumClass.apiNodeType), ensureEnum(EnumClass.apiValueType)]);
  await loadRoot();
});
</script>
