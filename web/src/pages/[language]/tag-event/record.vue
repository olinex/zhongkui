<template>
  <main-layout current-nav="tag-event">
    <template #body>
      <search-table
        :list-request="tagEventRecordListGet"
        :options-request="tagEventRecordListOptions"
        :actions="getActions"
        :perms="{ actions: { feedback: Perm.feedbackLoop.feedback.create } }"
        :row-click="openDetail"
        :project-fields="projectFields"
        model-name="tagEventRecord"
      >
        <!-- 状态列：按事件状态着色（告警=error / 抑制=warning / 待处理与关闭=默认） -->
        <template #cell-status="{ item }">
          <v-chip :color="statusColor(item.status)">
            {{ enumLabelOf(EnumClass.tagAlertStatus, item.status) }}
          </v-chip>
        </template>
      </search-table>

      <!-- 记录详情对话框（只读）；与流量审计等列表一致，通过 row 点击/操作按钮打开 -->
      <tag-event-record-detail-dialog v-model="detailDialog" :recordID="detailID" />

      <!-- 识别反馈弹窗：锚点由行操作写入，准确 / 不准确在弹窗内选择并确认 -->
      <identification-feedback-dialog v-model="feedbackOpen" :anchor="feedbackAnchor" />
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Tag Event Record List
meta:
  title: title.tagEvent.record
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="tag-event-record">
import { tagEventRecordListGet, tagEventRecordListOptions } from "@/apis/tagEvent";
import { Perm } from "@/perms";
import { useAppStore } from "@/stores/app";
import { EnumClass, enumLabelOf, ensureEnum } from "@/utils/enums";
import { feedbackSubjectRef, identificationDomainValue } from "@/utils/feedbackLoop";
import i18n from "@/utils/i18n";

// 类型
import type { ItemActions } from "@/components/@types/table";
import type { IdentificationFeedbackAnchor } from "@/utils/feedbackLoop";

const appStore = useAppStore();

// 详情对话框可见性与当前查看的记录 ID
const detailDialog = ref(false);
const detailID = ref(0);

// 路由用于接收反馈闭环的「目标记录」反查跳转
const route = useRoute();
const router = useRouter();

// 识别反馈弹窗的开关与锚点：锚点按被点击的那一行构造，保证反馈归属该条记录
const feedbackOpen = ref(false);
const feedbackAnchor = ref<IdentificationFeedbackAnchor | null>(null);

// projectFields 字段投影：行操作依赖字段恒定投影（id 定位详情，ruleID / ruleName / detectedAt
// 供构造识别反馈锚点），避免用户隐藏对应列后行操作失效
const projectFields = (visible: string[]): string[] => [
  "id",
  "ruleID",
  "ruleName",
  "detectedAt",
  ...visible,
];

// ---- 行操作：查看详情、识别反馈（只读页面，点击打开展示在对话框而非独立路由页）----
const getActions = (): ItemActions => {
  return {
    viewDetail: (
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      item: Record<string, any>,
    ) => openDetail(item),
    feedback: (
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      item: Record<string, any>,
    ) => openFeedback(item),
  };
};

// feedbackAnchorOf 按记录构造识别反馈锚点：相关主体为该事件记录（模型由后端按标签事件记录模型补全），
// 目标主体为记录所属的标签事件规则；域内上下文不适用于该域，故不设置
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const feedbackAnchorOf = (item: Record<string, any>): IdentificationFeedbackAnchor => ({
  domain: identificationDomainValue("risk"),
  relatedID: String(item.id),
  relatedRef: feedbackSubjectRef(`规则「${item.ruleName}」事件 #${item.id}`),
  targetID: item.ruleID ? String(item.ruleID) : "",
  targetRef: feedbackSubjectRef(`规则「${item.ruleName}」`),
});

// openFeedback 打开识别反馈弹窗：暂存本行锚点，准确 / 不准确与原因由弹窗采集后提交。
// 记录未关联标签事件规则时无法定位目标主体，明确提示而不打开空弹窗
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const openFeedback = (item: Record<string, any>): void => {
  const anchor = feedbackAnchorOf(item);
  if (anchor.targetID === "") {
    appStore.notify({
      text: i18n.global.t("page.feedbackLoop.notice.missingTargetRule"),
      timeout: 3000,
      color: "error",
    });
    return;
  }
  feedbackAnchor.value = anchor;
  feedbackOpen.value = true;
};

// openDetailFromQuery 接收反馈闭环反查跳转（?detail=<记录ID>）：直接打开对应记录详情，
// 打开后移除该参数，避免刷新或返回时重复弹窗
const openDetailFromQuery = async (): Promise<void> => {
  const raw = route.query.detail;
  const value = Array.isArray(raw) ? raw[0] : raw;
  const id = Number(value);
  if (!Number.isInteger(id) || id <= 0) {
    return;
  }
  detailID.value = id;
  detailDialog.value = true;
  const query = { ...route.query };
  delete query.detail;
  await router.replace({ query });
};

// 枚举缓存：锚点的识别域取值、命中明细的模型键（加密/S3 字段识别）均由后端枚举注册表下发，
// 挂载时一并预取，避免首次点击时取值为空
onMounted(async () => {
  await Promise.all([
    ensureEnum(EnumClass.identificationDomain),
    ensureEnum(EnumClass.tagRuleModel),
  ]);
  await openDetailFromQuery();
});

watch(
  () => route.query.detail,
  () => void openDetailFromQuery(),
);

// 状态列 chip 颜色映射：告警=error / 抑制=warning / 待处理与关闭=默认
const statusColor = (status: string | undefined): string | undefined => {
  switch (status) {
    case "alerting":
      return "error";
    case "suppressed":
      return "warning";
    default:
      return undefined;
  }
};

// 打开详情对话框：记录 ID 由行数据提供
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const openDetail = (item: Record<string, any>): void => {
  detailID.value = Number(item.id);
  detailDialog.value = true;
};
</script>
