<template>
  <!-- API 元信息只读详情：反馈列表反查与 API 聚合页共用；
       数据经既有列表接口按元信息 ID 等值过滤获取，不新增独立详情接口 -->
  <app-dialog
    :model-value="modelValue"
    :title="$t('model.apiMeta.name')"
    icon="mdi-api"
    size="md"
    @update:model-value="onUpdate"
  >
    <v-skeleton-loader v-if="loading" type="article" min-height="180" />
    <v-alert v-else-if="errorText" type="error" :text="errorText" />
    <v-table v-else-if="meta" density="compact">
      <tbody>
        <tr v-for="field in fields" :key="field.key">
          <td class="field-label-col text-no-wrap font-weight-medium">{{ field.label }}</td>
          <td>{{ field.display }}</td>
        </tr>
      </tbody>
    </v-table>
  </app-dialog>
</template>

<script setup lang="ts" name="api-meta-detail-dialog">
import { DateTime } from "luxon";

import { getResponse } from "@/apis/base";
import { apiMetaListGet } from "@/apis/traffic";

import type { ApiMetaItem } from "@/apis/@types/traffic";

import { useAppStore } from "@/stores/app";
import { SearchAction } from "@/types";
import { EnumClass, enumLabelOf } from "@/utils/enums";
import i18n, { localeDatetimeFormat } from "@/utils/i18n";

const props = defineProps<{
  modelValue: boolean;
  // metaID 元信息标识；打开时按该标识等值过滤列表接口取唯一一条
  metaID: string;
}>();

const emits = defineEmits<{
  "update:modelValue": [value: boolean];
}>();

const appStore = useAppStore();

const onUpdate = (value: boolean): void => {
  emits("update:modelValue", value);
};

const meta = ref<ApiMetaItem | null>(null);
const loading = ref(true);
const errorText = ref("");

// 打开且携带标识时拉取元信息；切换目标时重新请求，未命中时不展示空表
watch(
  () => [props.modelValue, props.metaID] as const,
  ([open, id]) => {
    if (!open) {
      return;
    }
    if (id.trim() === "") {
      loading.value = false;
      errorText.value = i18n.global.t("notice.missingParam");
      return;
    }
    loading.value = true;
    errorText.value = "";
    meta.value = null;
    void getResponse<{ total: number; items: ApiMetaItem[] }>(
      apiMetaListGet({
        page: 1,
        // pageSize 只接受后端分页白名单（10 / 20 / 50 / 100），按标识等值过滤后取首条
        pageSize: 10,
        filterBy: { id: { action: SearchAction.EQUAL, value: id } },
      }),
      async (rsp) => {
        const item = rsp.data?.items?.[0];
        if (!item) {
          errorText.value = i18n.global.t("page.feedbackLoop.notice.missingSubject");
        }
        meta.value = item ?? null;
        loading.value = false;
      },
      async (rsp) => {
        loading.value = false;
        errorText.value = rsp.summary ?? "";
        appStore.notify({ text: rsp.summary, timeout: 3000, color: "error" });
      },
    );
  },
  { immediate: true },
);

// formatDatetime 可空时间字段格式化；空值展示 null 占位
const formatDatetime = (value: string | null | undefined): string => {
  if (!value) {
    return i18n.global.t("model.__base.value.null");
  }
  return localeDatetimeFormat(DateTime.fromISO(value));
};

// protocolLabel 协议展示文案：经 apiProtocol 枚举解析，未命中时回退原始取值
const protocolLabel = (value: unknown): string =>
  enumLabelOf(EnumClass.apiProtocol, String(value ?? ""));

// fields 只读展示项：方法 / 路径 / 协议 / 命中 / 状态码 / 批次 / 首次识别 / 最近命中
const fields = computed<Array<{ key: string; label: string; display: string }>>(() => {
  const item = meta.value;
  if (!item) {
    return [];
  }
  const label = (key: string): string => i18n.global.t(`model.apiMeta.field.${key}`);
  const statusCodes = Array.isArray(item.statusCodes) ? item.statusCodes.join(", ") : "";
  return [
    { key: "method", label: label("method"), display: item.method },
    { key: "api", label: label("api"), display: item.api },
    { key: "protocol", label: label("protocol"), display: protocolLabel(item.protocol) },
    { key: "hits", label: label("hits"), display: String(item.hits) },
    { key: "statusCodes", label: label("statusCodes"), display: statusCodes },
    { key: "batch", label: label("batch"), display: String(item.batch) },
    { key: "createTime", label: label("createTime"), display: formatDatetime(item.createTime) },
    {
      key: "lastHitTime",
      label: label("lastHitTime"),
      display: formatDatetime(item.lastHitTime),
    },
  ];
});
</script>

<style scoped>
/* 字段名列宽提示：固定标签列宽度，值列自适应占满剩余空间 */
.field-label-col {
  width: 160px;
}
</style>
