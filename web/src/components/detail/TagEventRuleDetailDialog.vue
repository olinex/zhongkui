<template>
  <!-- 标签事件规则只读详情：反馈列表按目标主体反查时就地打开，不跳转规则页；
       基础信息以表格展示，条件集合与通知配置以 JSON 文本只读呈现 -->
  <app-dialog
    :model-value="modelValue"
    :title="$t('model.tagEventRule.name')"
    icon="mdi-bell-ring-outline"
    size="md"
    @update:model-value="onUpdate"
  >
    <v-skeleton-loader v-if="loading" type="article" min-height="180" />
    <v-alert v-else-if="errorText" type="error" :text="errorText" />
    <template v-else-if="rule">
      <v-table density="compact">
        <tbody>
          <tr v-for="field in fields" :key="field.key">
            <td class="field-label-col text-no-wrap font-weight-medium">{{ field.label }}</td>
            <td class="detail-value">{{ field.display }}</td>
          </tr>
        </tbody>
      </v-table>
      <template v-if="conditionsText !== ''">
        <div class="text-body-medium font-weight-medium mt-4 mb-2">
          {{ $t("model.tagEventRule.field.conditions") }}
        </div>
        <pre class="code-block">{{ conditionsText }}</pre>
      </template>
    </template>
  </app-dialog>
</template>

<script setup lang="ts" name="tag-event-rule-detail-dialog">
import { DateTime } from "luxon";

import { getResponse } from "@/apis/base";
import { tagEventRuleDetailGet } from "@/apis/tagEvent";

import { useAppStore } from "@/stores/app";
import i18n, { localeDatetimeFormat } from "@/utils/i18n";

const props = defineProps<{
  modelValue: boolean;
  // ruleID 标签事件规则标识；打开时按该标识拉取规则详情
  ruleID: number;
}>();

const emits = defineEmits<{
  "update:modelValue": [value: boolean];
}>();

const appStore = useAppStore();

const onUpdate = (value: boolean): void => {
  emits("update:modelValue", value);
};

const rule = ref<Record<string, unknown> | null>(null);
const loading = ref(true);
const errorText = ref("");

// valueText 嵌套配置的统一文本化：对象 / 数组转缩进 JSON，空值留空
const valueText = (value: unknown): string => {
  if (value === null || value === undefined || value === "") {
    return "";
  }
  if (typeof value === "object") {
    return JSON.stringify(value, null, 2);
  }
  if (typeof value === "boolean") {
    return i18n.global.t(value ? "model.__base.value.yes" : "model.__base.value.no");
  }
  return String(value);
};

const conditionsText = computed<string>(() => valueText(rule.value?.conditions));

// formatDatetime 可空时间字段格式化；空值展示 null 占位
const formatDatetime = (value: unknown): string => {
  if (typeof value !== "string" || value === "") {
    return i18n.global.t("model.__base.value.null");
  }
  return localeDatetimeFormat(DateTime.fromISO(value));
};

// fields 只读展示项：名称 / 描述 / 全部条件满足 / 启用 / 版本 / 抑制窗口 / 通知方式 / 时间
const fields = computed<Array<{ key: string; label: string; display: string }>>(() => {
  const item = rule.value;
  if (!item) {
    return [];
  }
  const label = (key: string): string => i18n.global.t(`model.tagEventRule.field.${key}`);
  return [
    { key: "name", label: label("name"), display: String(item.name ?? "") },
    { key: "description", label: label("description"), display: String(item.description ?? "") },
    { key: "matchAll", label: label("matchAll"), display: valueText(item.matchAll) },
    { key: "enabled", label: label("enabled"), display: valueText(item.enabled) },
    { key: "version", label: label("version"), display: String(item.version ?? "") },
    {
      key: "versionCount",
      label: label("versionCount"),
      display: String(item.versionCount ?? ""),
    },
    {
      key: "suppressWindow",
      label: label("suppressWindow"),
      display: String(item.suppressWindow ?? ""),
    },
    {
      key: "notification",
      label: label("notification"),
      display: valueText(item.notification) || i18n.global.t("model.__base.value.null"),
    },
    { key: "createdAt", label: label("createdAt"), display: formatDatetime(item.createdAt) },
    { key: "updatedAt", label: label("updatedAt"), display: formatDatetime(item.updatedAt) },
  ];
});

// 打开且携带标识时拉取规则详情；未命中时明确提示，不展示空白详情
watch(
  () => [props.modelValue, props.ruleID] as const,
  ([visible, id]) => {
    if (!visible) {
      return;
    }
    if (!Number.isInteger(id) || id <= 0) {
      loading.value = false;
      errorText.value = i18n.global.t("page.feedbackLoop.notice.missingSubject");
      return;
    }
    loading.value = true;
    errorText.value = "";
    rule.value = null;
    void getResponse<Record<string, unknown>>(
      tagEventRuleDetailGet(id),
      async (rsp) => {
        rule.value = rsp.data ?? null;
        loading.value = false;
        if (!rule.value) {
          errorText.value = i18n.global.t("page.feedbackLoop.notice.missingSubject");
        }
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
</script>

<style scoped>
/* 字段名列宽提示：固定标签列宽度，值列自适应占满剩余空间 */
.field-label-col {
  width: 160px;
}

/* 详情值单元格：通知配置等长 JSON 允许换行，避免撑破弹窗 */
.detail-value {
  word-break: break-all;
  white-space: pre-wrap;
}

/* 条件集合 JSON 块：等宽字体、限高滚动 */
.code-block {
  max-height: 320px;
  overflow: auto;
  padding: 12px;
  border-radius: 4px;
  background: rgba(var(--v-theme-surface-variant), 0.5);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
