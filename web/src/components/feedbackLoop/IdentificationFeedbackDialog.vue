<template>
  <app-dialog
    :model-value="modelValue"
    :title="$t('page.feedbackLoop.feedbackDialog.title')"
    icon="mdi-feedback-outline"
    size="sm"
    persistent
    @update:model-value="onUpdate"
  >
    <div class="d-flex flex-column ga-4">
      <!-- 锚点区块：说明本次反馈评估的是哪一次识别结果；目标主体存在多个候选时
           （如同一传输上有多个标签、各自对应不同标签规则）在此切换，其余内容只读 -->
      <div class="zk-panel--subtle pa-3 d-flex flex-column ga-3">
        <div class="d-flex flex-column ga-1">
          <span class="zk-label-caps">{{ $t("page.feedbackLoop.feedbackDialog.domain") }}</span>
          <span>{{ domainLabel }}</span>
        </div>
        <!-- 相关主体：识别结果所在的数据记录（传输 / 标签事件记录 / API 元信息） -->
        <div class="d-flex flex-column ga-1">
          <span class="zk-label-caps">{{ $t("page.feedbackLoop.feedbackDialog.related") }}</span>
          <span class="feedback-subject">{{ anchor?.relatedRef }}</span>
          <span class="font-mono zk-hint">{{ anchor?.relatedID }}</span>
        </div>
        <!-- 目标主体：被评估的规则或元信息；候选多于一个时改为下拉选择 -->
        <div class="d-flex flex-column ga-1">
          <span class="zk-label-caps">{{ $t("page.feedbackLoop.feedbackDialog.target") }}</span>
          <v-select
            v-if="targetSelectable"
            v-model="targetKey"
            :items="targetItems"
            item-title="title"
            item-value="key"
            density="compact"
            hide-details
          />
          <template v-else>
            <span class="feedback-subject">{{ anchor?.targetRef }}</span>
          </template>
          <span class="font-mono zk-hint">{{ selectedTarget?.targetID }}</span>
        </div>
      </div>

      <!-- 复核结论：准确 / 不准确二选一，须经确认才提交，避免点一下就直接落库 -->
      <div class="d-flex flex-column ga-2">
        <span class="zk-label-caps">{{ $t("page.feedbackLoop.feedbackDialog.verdict") }}</span>
        <div class="d-flex flex-wrap ga-2">
          <v-chip
            v-for="option in verdictOptions"
            :key="option.key"
            :color="verdictKey === option.key ? 'primary' : undefined"
            :variant="verdictKey === option.key ? 'flat' : 'tonal'"
            @click="verdictKey = option.key"
          >
            <template v-if="verdictKey === option.key" #prepend>
              <v-icon icon="mdi-check" size="x-small" />
            </template>
            {{ option.title }}
          </v-chip>
        </div>
      </div>

      <!-- 原因模板：仅不准确时展示，点击把文案追加到下方输入框，允许继续手工修改 -->
      <div v-if="verdictKey === 'wrong'" class="d-flex flex-column ga-2">
        <span class="zk-label-caps">{{ $t("page.feedbackLoop.feedbackReason.title") }}</span>
        <div class="d-flex flex-wrap ga-2">
          <v-chip
            v-for="item in reasonTemplates"
            :key="item.key"
            :color="appliedKeys.has(item.key) ? 'primary' : undefined"
            :variant="appliedKeys.has(item.key) ? 'flat' : 'tonal'"
            @click="appendReason(item.label)"
          >
            <template v-if="appliedKeys.has(item.key)" #prepend>
              <v-icon icon="mdi-check" size="x-small" />
            </template>
            {{ item.label }}
          </v-chip>
        </div>
      </div>

      <!-- 原因说明：提交时读取此处文本，不准确时不允许为空 -->
      <v-textarea
        v-model="reasonInput"
        :label="$t('page.feedbackLoop.feedbackReason.content')"
        :error-messages="reasonError"
        density="compact"
        rows="2"
        auto-grow
        hide-details="auto"
        @update:model-value="reasonError = ''"
      />
    </div>

    <template #footer>
      <v-btn variant="text" @click="onUpdate(false)">{{ $t("action.cancel") }}</v-btn>
      <v-btn v-request="submit" color="primary">{{ $t("action.confirm") }}</v-btn>
    </template>
  </app-dialog>
</template>

<script setup lang="ts" name="identification-feedback-dialog">
import { getSimpleResponse } from "@/apis/base";
import { feedbackLoopFeedbackCreate } from "@/apis/feedbackLoop";
import { useAppStore } from "@/stores/app";
import { EnumClass, enumKeyOf, enumLabelOf, ensureEnum } from "@/utils/enums";
import i18n from "@/utils/i18n";
import { identificationVerdictValue } from "@/utils/feedbackLoop";

// 类型
import type {
  IdentificationFeedbackAnchor,
  IdentificationFeedbackTargetOption,
} from "@/utils/feedbackLoop";

// ReasonDomainKey 原因选项集所属的识别域符号名（与后端 identificationDomain 枚举键一致）
type ReasonDomainKey = "tag" | "risk" | "api";

// REASON_KEYS_BY_DOMAIN 各识别域的不准确原因模板键：文案取自
// page.feedbackLoop.feedbackReason.option.<domain>.<key>，点击后追加进原因输入框
const REASON_KEYS_BY_DOMAIN: Record<ReasonDomainKey, readonly string[]> = {
  risk: ["falseAlarm", "tooBroad", "threshold", "duplicate", "display"],
  api: ["pathTemplate", "overMerged", "overSplit", "scannerNoise"],
  tag: ["mislabeled", "semantics", "missing", "duplicate"],
};

// REASON_MAX_LENGTH reason 长度上限，与后端 FeedbackCreateIn 的 binding max=512 一致
const REASON_MAX_LENGTH = 512;

const props = defineProps<{
  /** 对话框当前是否打开（v-model）。 */
  modelValue: boolean;
  /** 被评估的识别结果锚点：为空时不展示内容也不可提交。 */
  anchor: IdentificationFeedbackAnchor | null;
}>();

// 对话框开关状态变更事件。
const emits = defineEmits<{
  "update:modelValue": [value: boolean];
}>();

const appStore = useAppStore();

// 复核结论与原因输入：每次打开复位，避免串联上一次的反馈内容
const verdictKey = ref<"correct" | "wrong">("correct");
const reasonInput = ref("");
const reasonError = ref("");

// ---- 目标主体选择：同一相关主体有多个可反馈对象时（如同一传输的多个标签）由用户切换 ----
// targetKey 当前选中的目标主体键：取值见 targetOptionKey，仅在候选多于一个时使用
const targetKey = ref("");

// targetOptionKey 候选主体的稳定键：同一规则对不同标签各成候选，需带上标签区分
const targetOptionKey = (targetID: string, tag: unknown): string =>
  `${String(tag ?? "")}|${targetID}`;

// targetItems 目标主体下拉项：标题在规则描述后补标签名，便于区分同名规则或同名标签
const targetItems = computed(() => {
  const options = props.anchor?.targetOptions ?? [];
  return options.map((option) => {
    const tag = String(option.context?.tag ?? "");
    return {
      key: targetOptionKey(option.targetID, tag),
      title: tag === "" ? option.targetRef : `${option.targetRef} · 标签「${tag}」`,
      option,
    };
  });
});

// targetSelectable 是否需要让用户选择目标主体：只有一个候选时按锚点直接展示，不引入多余交互
const targetSelectable = computed<boolean>(() => targetItems.value.length > 1);

// selectedTarget 本次提交的目标主体：可切换时取选中项，否则回退锚点自身
const selectedTarget = computed<IdentificationFeedbackTargetOption | null>(() => {
  if (targetSelectable.value) {
    return targetItems.value.find((item) => item.key === targetKey.value)?.option ?? null;
  }
  const anchor = props.anchor;
  if (!anchor) {
    return null;
  }
  return {
    targetID: anchor.targetID,
    targetRef: anchor.targetRef,
    context: anchor.context,
  };
});

// verdictOptions 复核结论选项：默认准确，须在弹窗内确认后提交
const verdictOptions = computed<Array<{ key: "correct" | "wrong"; title: string }>>(() => [
  { key: "correct", title: i18n.global.t("page.feedbackLoop.feedbackDialog.verdictCorrect") },
  { key: "wrong", title: i18n.global.t("page.feedbackLoop.feedbackDialog.verdictWrong") },
]);

// domainLabel 识别域展示名：取值由后端枚举注册表下发，缓存未到达时回退原始取值
const domainLabel = computed<string>(() =>
  enumLabelOf(EnumClass.identificationDomain, props.anchor?.domain),
);

// reasonDomain 锚点所属识别域的符号名：原因模板据此切换，未命中时不提供预设项
const reasonDomain = computed<string>(
  () => enumKeyOf(EnumClass.identificationDomain, props.anchor?.domain) ?? "",
);

// isReasonDomain 判定符号名是否属于已声明模板集的识别域
const isReasonDomain = (value: string): value is ReasonDomainKey =>
  value === "tag" || value === "risk" || value === "api";

// reasonTemplates 当前识别域的原因模板：key 用于标记已填入，label 为实际写入输入框的文案
const reasonTemplates = computed<Array<{ key: string; label: string }>>(() => {
  if (!isReasonDomain(reasonDomain.value)) {
    return [];
  }
  return REASON_KEYS_BY_DOMAIN[reasonDomain.value].map((key) => ({
    key,
    label: i18n.global.t(`page.feedbackLoop.feedbackReason.option.${reasonDomain.value}.${key}`),
  }));
});

// appliedKeys 已出现在输入框中的原因模板键：据此标记已填入，避免重复追加
const appliedKeys = computed<Set<string>>(() => {
  const applied = new Set<string>();
  for (const item of reasonTemplates.value) {
    if (reasonInput.value.includes(item.label)) {
      applied.add(item.key);
    }
  }
  return applied;
});

// appendReason 把模板文案追加到原因输入框末尾：已包含则跳过，非空时以「；」分隔
const appendReason = (label: string): void => {
  const current = reasonInput.value.trim();
  if (current.includes(label)) {
    return;
  }
  reasonInput.value = current === "" ? label : `${current}；${label}`;
  reasonError.value = "";
};

// onUpdate 将开关状态透传给父组件
const onUpdate = (value: boolean): void => {
  emits("update:modelValue", value);
};

// submit 提交识别反馈：原因取输入框原文，不准确时不允许为空；失败保留内容供调整后重试
const submit = async (): Promise<void> => {
  const anchor = props.anchor;
  if (!anchor) {
    return;
  }
  const target = selectedTarget.value;
  if (!target) {
    return;
  }
  const reason = reasonInput.value.trim().slice(0, REASON_MAX_LENGTH);
  if (verdictKey.value === "wrong" && reason === "") {
    reasonError.value = i18n.global.t("page.feedbackLoop.feedbackReason.contentRequired");
    return;
  }
  // 判定取值来自后端枚举注册表，缓存未到达时无法解析，按未知错误提示且不提交
  const verdict = identificationVerdictValue(verdictKey.value);
  if (verdict === "") {
    appStore.notify({ text: i18n.global.t("summary.unknownError"), timeout: 3000, color: "error" });
    return;
  }
  await getSimpleResponse(
    feedbackLoopFeedbackCreate({
      domain: anchor.domain,
      relatedModel: anchor.relatedModel,
      relatedID: anchor.relatedID,
      relatedRef: anchor.relatedRef,
      targetID: target.targetID,
      targetRef: target.targetRef,
      context: target.context,
      verdict,
      reason,
    }),
    async (rsp) => {
      appStore.notify({ text: rsp.summary, timeout: 3000, color: "success" });
      onUpdate(false);
    },
    async (rsp) => {
      appStore.notify({ text: rsp.summary, timeout: 3000, color: "error" });
    },
  );
};

// 打开弹窗：复位结论与原因输入并确保识别域 / 判定枚举已缓存，保证展示文案与提交取值可用
watch(
  () => props.modelValue,
  async (open) => {
    if (!open) {
      return;
    }
    verdictKey.value = "correct";
    reasonInput.value = "";
    reasonError.value = "";
    // 目标主体复位到锚点指向的候选（多候选时下拉默认选中本次点击的那一条）
    targetKey.value = targetOptionKey(
      props.anchor?.targetID ?? "",
      props.anchor?.context?.tag ?? "",
    );
    await Promise.all([
      ensureEnum(EnumClass.identificationDomain),
      ensureEnum(EnumClass.identificationVerdict),
    ]);
  },
);
</script>

<style scoped>
/* 主体描述可能是不含空格的长路径：允许任意位置断词，避免撑破窄弹窗 */
.feedback-subject {
  overflow-wrap: anywhere;
}
</style>
