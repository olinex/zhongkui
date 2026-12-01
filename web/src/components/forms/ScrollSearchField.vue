<template>
  <v-text-field
    :model-value="modelValue"
    :label="$t(`model.__base.field.searchSelected`)"
    prepend-inner-icon="mdi-magnify"
    hide-details
    single-line
    rounded
    @update:model-value="emits('update:modelValue', $event)"
  >
    <template #append-inner>
      <v-menu
        v-model="open"
        location="bottom end"
        transition="scale-transition"
        :close-on-content-click="false"
      >
        <template #activator="{ props: activatorProps }">
          <v-icon v-bind="activatorProps" color="primary" @click="more">mdi-more</v-icon>
        </template>
        <v-card class="candidate-menu">
          <!-- 下拉内搜索框：只负责过滤候选项（服务端按 searchHeaders 查询），
               与外部搜索框（过滤已选项）职责分离，避免改这里却影响已选列表 -->
          <v-card-text class="pb-0">
            <div class="d-flex align-center ga-2">
              <!-- 搜索范围：默认「全字段」彼此 OR 匹配，也可只查指定字段；
                   只有一个可搜索字段时不提供「全字段」并禁用选择器，直接说明该字段可搜 -->
              <v-select
                v-if="fieldNames.length > 0"
                v-model="fieldModel"
                :items="fieldOptions"
                :disabled="!hasFieldChoice"
                class="search-field-select"
                density="compact"
                hide-details
                single-line
              />
              <!-- 手动发起查询：输入过程中不发请求，点右侧图标或回车才按关键字重查候选 -->
              <v-text-field
                v-model="keyword"
                class="flex-grow-1"
                :label="$t(`model.__base.field.searchCandidates`)"
                density="compact"
                hide-details
                single-line
                clearable
                @keydown.enter.prevent="reload"
              >
                <template #append-inner>
                  <v-icon
                    color="primary"
                    :title="$t(`model.__base.field.searchCandidates`)"
                    :aria-label="$t(`model.__base.field.searchCandidates`)"
                    role="button"
                    @click="reload"
                    >mdi-magnify</v-icon
                  >
                </template>
              </v-text-field>
            </div>
          </v-card-text>
          <v-card-text>
            <!-- 自有滚动容器：仅在真正滚动到底时按下拉加载下一页，避免无限触发请求 -->
            <div ref="scrollEl" class="pt-0 scroll-list">
              <slot name="items" :items="items" :close="() => (open = false)" />
              <div ref="sentinelEl" class="d-flex align-center justify-center pa-2">
                <span v-if="loading" class="text-body-medium on-surface-variant">{{
                  $t("summary.dataLoading")
                }}</span>
                <span
                  v-else-if="!hasMore && items.length > 0"
                  class="text-body-medium on-surface-variant"
                  >{{ $t("summary.endOfData") }}</span
                >
              </div>
            </div>
          </v-card-text>
        </v-card>
      </v-menu>
    </template>
  </v-text-field>
</template>

<script setup lang="ts" name="scroll-search-field">
import { getResponse } from "@/apis/base";
import { SearchAction } from "@/types";
import type { AxiosPromise } from "axios";
import type { PropType } from "vue";
import type { SearchIn, SearchOut } from "../@types/table";
import { useAppStore } from "@/stores/app";
import i18n from "@/utils/i18n";

const appStore = useAppStore();
const open = ref(false);
const page = ref(1);
const scrollEl = ref<HTMLElement | null>(null);
const sentinelEl = ref<HTMLElement | null>(null);
const loading = ref(false);
const hasMore = ref(true);
// 候选关键字：仅用于下拉内搜索框，与外部搜索框（v-model 的 modelValue，过滤已选项）互不影响
// 搜索框开启 clearable，点击清除时 Vuetify 会把值置为 null，故类型允许空值。
const keyword = ref<string | null>("");
// 搜索范围：空字符串表示全部可搜索字段（彼此 OR），否则只查指定字段
const searchField = ref("");
// 服务端返回的条目为动态结构。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const items = ref([] as Array<Record<string, any>>);

let observer: IntersectionObserver | null = null;

// 关键字代次：关键字变化后重查第一页，旧请求的响应据此丢弃，
// 避免把上一次查询的条目混入当前候选列表
let generation = 0;

// 可搜索字段列表
const fieldNames = computed(() => Object.keys(props.searchHeaders));

// 是否可选字段：只有一个可搜索字段时不可选，仅展示该字段
const hasFieldChoice = computed(() => fieldNames.value.length > 1);

// 字段选择器模型：多字段时空串表示全字段；单字段时固定落到该字段
const fieldModel = computed<string>({
  get: () => (hasFieldChoice.value ? searchField.value : (fieldNames.value[0] ?? "")),
  set: (value) => {
    searchField.value = value ?? "";
  },
});

// 搜索字段选项：多字段时首项为全字段（OR 匹配），单字段时只保留该字段本身；
// 字段标题优先取调用方下发的列标题，缺省回退为字段名
const fieldOptions = computed((): Array<{ title: string; value: string }> => {
  const fields = fieldNames.value.map((field) => ({
    title: props.fieldLabels[field] ?? field,
    value: field,
  }));
  if (!hasFieldChoice.value) {
    return fields;
  }
  return [{ title: i18n.global.t("model.__base.field.searchAllFields"), value: "" }, ...fields];
});

// reload 以当前候选关键字从第一页重新查询；递增代次使在途请求的响应失效。
// 仅由下拉内的搜索按钮 / 回车手动触发，输入过程中不自动发请求。
const reload = () => {
  generation++;
  page.value = 1;
  items.value = [];
  hasMore.value = true;
  loading.value = false;
  // 关键字变化后回到列表顶部，避免仍停留在上一批结果的滚动位置
  if (scrollEl.value) {
    scrollEl.value.scrollTop = 0;
  }
  loadMore();
};

const more = () => {
  page.value = 1;
  items.value = [];
  // 重置 hasMore：否则首次加载拉满后 hasMore 变 false，再次打开因守卫直接返回而无数据
  hasMore.value = true;
  // 上次打开遗留的在途请求不得把旧候选追加进本次列表
  generation++;
  open.value = true;
  setupScroll();
};

// 首屏加载 + 兜底：菜单打开时初始化一次
watch(open, (val) => {
  if (val) setupScroll();
});

// 切换搜索字段后按当前关键字重查；关键字为空时重查结果与当前列表等价，无需请求
watch(searchField, () => {
  if ((keyword.value ?? "").trim() !== "") {
    reload();
  }
});

// 仅在哨兵进入滚动容器可视区时加载下一页
const loadMore = () => {
  if (loading.value || !hasMore.value) {
    return;
  }
  const gen = generation;
  loading.value = true;
  // 服务端返回的条目为动态结构。
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  getResponse<SearchOut<Record<string, any>>>(
    props.searchRequest({
      page: page.value,
      pageSize: props.pageSize,
      orderBy: [{ name: props.orderByField, order: 1 }],
      // 关键词检索：全字段时下发全部可搜索列，指定字段时只下发该字段；
      // 每个条件携带该列声明的动作，服务端按白名单校验后生成单个 OR 组并与固定条件 AND
      keyword: {
        // 关键字去除首尾空白（清空后为 null），避免误输入空白导致查询无结果
        value: (keyword.value ?? "").trim(),
        fields: (fieldModel.value === "" ? fieldNames.value : [fieldModel.value]).map((name) => ({
          name,
          action: props.searchHeaders[name],
        })),
      },
    }),
    async (rsp) => {
      // 关键字已变化（代次推进）：丢弃过期响应，交由新请求填充列表
      if (gen !== generation) {
        return;
      }
      loading.value = false;
      if (rsp.data.items.length === 0) {
        hasMore.value = false;
        return;
      }
      items.value = items.value.concat(rsp.data.items);
      page.value++;
      if (items.value.length >= rsp.data.total) {
        hasMore.value = false;
      }
    },
    async (rsp) => {
      if (gen !== generation) {
        return;
      }
      loading.value = false;
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

// 重建观察器：以滚动容器为 root，哨兵相交即触发加载
const setupScroll = () => {
  observer?.disconnect();
  observer = null;
  if (!open.value) {
    return;
  }
  nextTick(() => {
    if (!scrollEl.value || !sentinelEl.value) {
      return;
    }
    observer = new IntersectionObserver(
      (entries) => {
        if (entries[0].isIntersecting) {
          loadMore();
        }
      },
      { root: scrollEl.value, rootMargin: "100px" },
    );
    observer.observe(sentinelEl.value);
    loadMore();
  });
};

const props = defineProps({
  modelValue: {
    type: String,
    required: true,
  },
  orderByField: {
    type: String,
    default: "id",
  },
  pageSize: {
    type: Number,
    default: 10,
  },
  searchHeaders: {
    type: Object as PropType<Record<string, SearchAction>>,
    required: true,
  },
  // 可搜索字段的展示标题：用于字段选择器，缺省回退为字段名
  fieldLabels: {
    type: Object as PropType<Record<string, string>>,
    default: () => ({}),
  },
  searchRequest: {
    type: Function as PropType<(req: SearchIn) => AxiosPromise>,
    required: true,
  },
});

const emits = defineEmits(["update:modelValue"]);
</script>

<style scoped>
/* 候选下拉卡片：给出最小宽度，保证顶部搜索框与候选条目的可读宽度 */
.candidate-menu {
  min-width: 260px;
}

/* 搜索字段选择器：固定较窄宽度，把主要空间留给关键字输入框 */
.search-field-select {
  flex: 0 0 120px;
  max-width: 120px;
}

/* 下拉候选列表滚动容器：限制最大高度，超出内部滚动（IntersectionObserver 以此容器为 root） */
.scroll-list {
  max-height: var(--zk-dropdown-max-height);
  overflow-y: auto;
}
</style>
