<template>
  <!-- 标签规则只读详情：反馈列表按目标主体反查时就地打开，不跳转规则页；
       展示规则基础信息与 Rego 源码，避免在反馈页出现可编辑表单 -->
  <app-dialog
    :model-value="modelValue"
    :title="$t('model.tagRule.name')"
    icon="mdi-tag-outline"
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
            <td>{{ field.display }}</td>
          </tr>
        </tbody>
      </v-table>
      <template v-if="rego !== ''">
        <div class="text-body-medium font-weight-medium mt-4 mb-2">
          {{ $t("model.tagRule.field.rego") }}
        </div>
        <pre class="rego-block">{{ rego }}</pre>
      </template>
    </template>
  </app-dialog>
</template>

<script setup lang="ts" name="tag-rule-detail-dialog">
import { DateTime } from "luxon";

import { getResponse } from "@/apis/base";
import { tagRuleDetailGet } from "@/apis/tagEvent";

import { useAppStore } from "@/stores/app";
import { EnumClass, enumLabelOf } from "@/utils/enums";
import i18n, { localeDatetimeFormat } from "@/utils/i18n";

const props = defineProps<{
  modelValue: boolean;
  // ruleID 标签规则标识；打开时按该标识拉取规则详情
  ruleID: number;
}>();

const emits = defineEmits<{
  "update:modelValue": [value: boolean];
}>();

const appStore = useAppStore();

const onUpdate = (value: boolean): void => {
  emits("update:modelValue", value);
};

// rule 规则详情原始出参；只读取展示所需字段，未知字段不渲染
const rule = ref<Record<string, unknown> | null>(null);
const loading = ref(true);
const errorText = ref("");

const rego = computed<string>((): string => {
  const value = rule.value?.rego;
  return typeof value === "string" ? value : "";
});

// formatDatetime 可空时间字段格式化；空值展示 null 占位
const formatDatetime = (value: unknown): string => {
  if (typeof value !== "string" || value === "") {
    return i18n.global.t("model.__base.value.null");
  }
  return localeDatetimeFormat(DateTime.fromISO(value));
};

// fields 只读展示项：名称 / 目标模型 / 描述 / 启用 / 版本号 / 版本数量 / 创建与更新时间
const fields = computed<Array<{ key: string; label: string; display: string }>>(() => {
  const item = rule.value;
  if (!item) {
    return [];
  }
  const label = (key: string): string => i18n.global.t(`model.tagRule.field.${key}`);
  return [
    { key: "name", label: label("name"), display: String(item.name ?? "") },
    {
      key: "model",
      label: label("model"),
      display: enumLabelOf(EnumClass.tagRuleModel, String(item.model ?? "")),
    },
    { key: "description", label: label("description"), display: String(item.description ?? "") },
    {
      key: "enabled",
      label: label("enabled"),
      display: i18n.global.t(item.enabled ? "model.__base.value.yes" : "model.__base.value.no"),
    },
    { key: "version", label: label("version"), display: String(item.version ?? "") },
    {
      key: "versionCount",
      label: label("versionCount"),
      display: String(item.versionCount ?? ""),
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
      tagRuleDetailGet(id),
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

/* Rego 源码块：等宽字体、限高滚动，长规则不撑破弹窗 */
.rego-block {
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
