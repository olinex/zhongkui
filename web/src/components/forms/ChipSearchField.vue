<template>
  <v-autocomplete
    :model-value="modelValue"
    :label="label"
    :items="items"
    :loading="loading"
    :item-title="itemTitle"
    :item-value="itemValue"
    :return-object="returnObject"
    :disabled="disabled"
    :multiple="multiple"
    :clearable="clearable"
    :closable-chip="clearable"
    chips
    @update:model-value="emits('update:modelValue', $event)"
    @update:focused="initAction"
    @update:search="searchAction"
    @blur="onBlur"
  >
    <template #chip="{ props: chipProps, item }">
      <slot name="chip" :props="chipProps" :item="item" />
    </template>
    <template #item="{ props: itemProps, item }">
      <slot name="item" :props="itemProps" :item="item" />
    </template>
  </v-autocomplete>
</template>

<script setup lang="ts" name="chip-search-field">
import type { SearchAction } from "@/types";
import type { SearchIn, SearchOut } from "../@types/table";
import type { AxiosPromise } from "axios";
import { getResponse } from "@/apis/base";
import { useAppStore } from "@/stores/app";
import { debounce } from "vuetify/lib/util/helpers.mjs";
import type { PropType } from "vue";

const appStore = useAppStore();
const loading = ref(false);
// 服务端返回的条目为动态结构。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const items = ref([] as Array<Record<string, any>>);
// searchTerm 是最近一次输入的关键词：多选时 modelValue 为数组，不能再用它当关键词，
// 关键词统一由 update:search 维护；失焦后清空，使下次展开重新列出全部候选。
const searchTerm = ref("");

const initAction = async () => {
  if (props.init && items.value.length === 0) {
    searchAction.immediate();
  }
};

// onBlur 取消挂起的检索并清空关键词，避免选择结果回写的关键词在下次展开时过滤候选。
const onBlur = () => {
  searchAction.clear();
  searchTerm.value = "";
};

const searchAction = debounce(async (term?: unknown) => {
  if (typeof term === "string") {
    searchTerm.value = term.trim();
  }
  loading.value = true;
  items.value = [];
  // 服务端返回的条目为动态结构。
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  getResponse<SearchOut<Record<string, any>>>(
    props.searchRequest({
      page: 1,
      pageSize: 100,
      orderBy: [{ name: props.orderByField, order: 1 }],
      // 关键词检索：候选列由页面声明，逐列携带其动作，服务端按白名单校验后生成单个 OR 组并与固定条件 AND
      keyword: {
        // 搜索关键字去除首尾空白，避免误输入空白导致查询无结果；单选沿用已选项文本作为缺省关键词
        value:
          searchTerm.value ||
          (typeof props.modelValue === "string" ? props.modelValue.trim() : ""),
        fields: Object.entries(props.searchHeaders).map(([name, action]) => ({ name, action })),
      },
    }),
    async (rsp) => {
      items.value = rsp.data.items;
      loading.value = false;
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
      loading.value = false;
    },
  );
}, 3000);

const props = defineProps({
  modelValue: {
    type: [String, Number, Boolean, Array, null],
    required: false,
    default: undefined,
  },
  orderByField: {
    type: String,
    default: "id",
  },
  searchHeaders: {
    type: Object as PropType<Record<string, SearchAction>>,
    required: true,
  },
  searchRequest: {
    type: Function as PropType<(req: SearchIn) => AxiosPromise>,
    required: true,
  },
  label: {
    type: String,
    required: true,
  },
  itemTitle: {
    type: String,
    default: "name",
  },
  itemValue: {
    type: String,
    default: "id",
  },
  multiple: {
    type: Boolean,
    default: false,
  },
  returnObject: {
    type: Boolean,
    default: false,
  },
  disabled: {
    type: Boolean,
    default: false,
  },
  clearable: {
    type: Boolean,
    default: false,
  },
  init: {
    type: Boolean,
    default: false,
  },
});

const emits = defineEmits(["update:modelValue"]);
</script>
