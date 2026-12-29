<template>
  <!-- HTTP / HTTP2 传输详情：流量审计行详情与反馈列表的主体反查共用同一实现，
       字段按 OPTIONS 自省的加密 / S3 语义渲染，标签行在操作列提供逐规则反馈入口 -->
  <model-detail-dialog
    v-model="open"
    :title="$t('title.trafficDetail')"
    :fields="fields"
    :plaintext-loading="plaintextLoading"
    @view-plaintext="viewPlaintextAction"
  >
    <!-- 标签字段：值列只展示标签本身；历史传输没有规则归属时就地提示需重新识别 -->
    <template #field-tags="{ field }">
      <div v-if="tagListOf(field).length" class="d-flex flex-wrap align-center ga-1">
        <v-chip v-for="tag in tagListOf(field)" :key="tag" size="small" variant="tonal">
          {{ tag }}
        </v-chip>
        <span v-if="canCreateFeedback && tagListOf(field).some(tagWithoutRule)" class="zk-hint">
          {{ $t("page.feedbackLoop.notice.tagRuleMissing") }}
        </span>
      </div>
      <adaptive-cell
        v-else
        :header="{ key: field.key, title: field.label, type: field.type }"
        :item="{ [field.key]: field.value }"
      />
    </template>
    <!-- 标签行的操作列：按「标签 × 产生该标签的规则」逐个提供准确 / 不准确标记入口 -->
    <template #field-tags-action="{ field }">
      <div
        v-if="canCreateFeedback && tagFeedbackTargets(field).length"
        class="d-flex flex-column align-start ga-1"
      >
        <v-btn
          v-for="target in tagFeedbackTargets(field)"
          :key="`${target.tag}-${target.rule.ruleID}`"
          size="small"
          variant="tonal"
          color="primary"
          :title="tagFeedbackTitle(target.rule)"
          @click="openTagFeedback(target.tag, target.rule)"
        >
          {{ tagFeedbackLabel(target.tag, target.rule) }}
        </v-btn>
      </div>
    </template>
  </model-detail-dialog>

  <!-- 明文查看对话框（共享组件：加密/S3 字段解密展示与下载） -->
  <plaintext-dialog ref="plaintextDialogRef" />

  <!-- 识别反馈对话框（共享组件：准确 / 不准确与原因在弹窗内选择并确认） -->
  <identification-feedback-dialog v-model="feedbackOpen" :anchor="feedbackAnchor" />
</template>

<script setup lang="ts" name="traffic-transport-detail-dialog">
import { getResponse } from "@/apis/base";
import { trafficModelKeyOf, trafficDetailGet, trafficListOptions } from "@/apis/traffic";

import type { DetailField } from "@/components/@types/detail";
import type { ApiMeta, MetaOut } from "@/components/@types/meta";
import type { TrafficType } from "@/apis/@types/traffic";
import type { TagRuleRef } from "@/apis/@types/traffic";
import type { IdentificationFeedbackAnchor } from "@/utils/feedbackLoop";

import { permAllowed } from "@/navigation";
import { Perm } from "@/perms";
import { useAppStore } from "@/stores/app";
import { useUserStore } from "@/stores/user";
import { BackendDataType } from "@/types";
import { EnumClass, ensureEnum, enumFieldTypeOfMeta } from "@/utils/enums";
import { feedbackSubjectRef, identificationDomainValue } from "@/utils/feedbackLoop";
import i18n from "@/utils/i18n";
import { linkSlotIndex, linkSlotName, linkTypeName } from "@/utils/link";
import {
  fieldKindSetsOfMeta,
  fieldMetaOfMeta,
  fieldRenderTypeOfMeta,
} from "@/utils/meta";
import { modelFieldTitle } from "@/utils/modelField";

const props = defineProps<{
  modelValue: boolean;
  // type 传输类型（http-transport / http2-transport 等），决定详情接口、模型字段标题与字段语义
  type: TrafficType;
  // transportID 传输标识（HTTP 为 UID，HTTP2 为流标识）
  transportID: string;
}>();

const emits = defineEmits<{
  "update:modelValue": [value: boolean];
}>();

const appStore = useAppStore();
const userStore = useUserStore();

const open = computed({
  get: () => props.modelValue,
  set: (value: boolean) => emits("update:modelValue", value),
});

// item 详情接口返回的全字段行；字段列表全部由它派生
const item = ref<Record<string, unknown> | null>(null);
// listMeta 列表字段元信息：加密 / S3 语义与字段类型都取自它，避免前端维护字段清单
const listMeta = ref<ApiMeta | undefined>(undefined);
const cryptoKeys = ref(new Set<string>());
const s3Keys = ref(new Set<string>());
const optionsLoadedFor = ref<string>("");

const plaintextDialogRef = useTemplateRef("plaintextDialogRef");
const plaintextLoading = ref("");

const feedbackOpen = ref(false);
const feedbackAnchor = ref<IdentificationFeedbackAnchor | null>(null);

// typeKey 路由类型 → 翻译键类型段（http-transport → httpTransport）
const typeKey = computed(() => props.type.replace(/-(\w)/g, (_, c: string) => c.toUpperCase()));

// isHTTPTransport 是否为带标签的 HTTP 传输（h1 / h2）
const isHTTPTransport = computed(
  () => props.type === "http-transport" || props.type === "http2-transport",
);

// canCreateFeedback 反馈创建权限：未加载授权快照时判定为 false，据此不渲染反馈入口
const canCreateFeedback = computed<boolean>(() =>
  permAllowed(Perm.feedbackLoop.feedback.create, (perm) => userStore.can(perm.obj, perm.act)),
);

// detailFieldTitle 详情字段标签：链路槽位按当前行 linkType 解释含义，其余沿用模型字段翻译
const detailFieldTitle = (key: string, data: Record<string, unknown>): string => {
  const slot = linkSlotIndex(key);
  return slot ? linkSlotName(data.linkType, slot) : modelFieldTitle(typeKey.value, key);
};

// fieldTypeOf 字段展示类型：取自 OPTIONS 自省的字段元信息，缺失时按字符串兜底
const fieldTypeOf = (key: string): BackendDataType =>
  fieldRenderTypeOfMeta(fieldMetaOfMeta(listMeta.value, key));

// META_KEYS 置顶展示的公共审计字段，顺序固定，避免详情逐行找关键信息
const META_KEYS = [
  "tenant",
  "timestamp",
  "createdAt",
  "sessionID",
  "tcpStreamID",
  "capture",
  "version",
  "traceID",
];

// buildField 单个字段映射为详情字段：加密 / S3 字段保留密文与对象键，交操作列解密查看
const buildField = (key: string, value: unknown, data: Record<string, unknown>): DetailField => {
  const label = detailFieldTitle(key, data);
  const type = fieldTypeOf(key);
  const enumType = enumFieldTypeOfMeta(listMeta.value, key);
  if (key === "linkType") {
    return {
      key,
      label,
      display: "",
      kind: "plain" as const,
      length: 0,
      value: linkTypeName(value),
      type: BackendDataType.STRING,
    };
  }
  if (cryptoKeys.value.has(key)) {
    return { key, label, display: "", kind: "crypto" as const, length: 0, value, type };
  }
  if (s3Keys.value.has(key)) {
    return {
      key,
      label,
      display: String(value),
      kind: "s3" as const,
      // 长度字段与其它 S3 消费方一致取 <key>Length，缺失会被误判为无明文内容
      length: Number(data[`${key}Length`] ?? 0),
      value,
      type,
    };
  }
  return { key, label, display: "", kind: "plain" as const, length: 0, value, type, enumType };
};

// tcpHandshakeField 构造 TCP 握手样本标注行：区分「无握手样本」与「有样本但指纹库未命中」，
// 有指纹结果时不展示标注（原始布尔字段隐藏）。
const tcpHandshakeField = (data: Record<string, unknown>): DetailField | null => {
  if (!isHTTPTransport.value) {
    return null;
  }
  const hasSample = data.fpTcpHandshakeCaptured === true;
  const hasFingerprint = Boolean(data.fpTcpClientSig) || Boolean(data.fpTcpServerSig);
  let note = "";
  if (!hasSample) {
    note = i18n.global.t("model.__base.value.noHandshakeSample");
  } else if (!hasFingerprint) {
    note = i18n.global.t("model.__base.value.fingerprintMiss");
  }
  if (note === "") {
    return null;
  }
  return {
    key: "__tcpHandshake",
    label: i18n.global.t("model.__base.field.fpTcpHandshakeCaptured"),
    display: "",
    kind: "plain",
    length: 0,
    value: note,
    type: BackendDataType.STRING,
  };
};

// fields 详情字段列表：置顶审计字段在前，其余按接口返回顺序平铺；tagRules 随标签反馈入口展示
const fields = computed<DetailField[]>(() => {
  const data = item.value;
  if (!data) {
    return [];
  }
  const hidden = new Set(["tagRules", "fpTcpHandshakeCaptured"]);
  const entries = Object.entries(data).filter(([, value]) => {
    return value !== null && value !== undefined && value !== "";
  });
  const meta = META_KEYS.map((key) => [key, data[key]] as [string, unknown]).filter(
    ([, value]) => value !== null && value !== undefined && value !== "",
  );
  const rest = entries.filter(([key]) => !META_KEYS.includes(key) && !hidden.has(key));
  const handshake = tcpHandshakeField(data);
  const metaFields = meta.map(([key, value]) => buildField(key, value, data));
  const restFields = rest.map(([key, value]) => buildField(key, value, data));
  return handshake ? [...metaFields, handshake, ...restFields] : [...metaFields, ...restFields];
});

// ---- 标签：归属读取与反馈入口 ----
// tagListOf 标签字段的文本列表：仅 HTTP 传输按单个标签逐行渲染，其余情况返回空由 AdaptiveCell 兜底
const tagListOf = (field: DetailField): string[] => {
  if (!isHTTPTransport.value) {
    return [];
  }
  const value = field.value;
  return Array.isArray(value) ? value.map(String) : [];
};

// tagRulesOf 某个标签的规则归属：取自详情接口的 tagRules（标签 → 规则），
// 历史传输没有归属时返回空数组，据此不渲染反馈入口
const tagRulesOf = (tag: string): TagRuleRef[] =>
  ((item.value?.tagRules as TagRuleRef[] | undefined) ?? []).filter((rule) => rule.tag === tag);

// tagWithoutRule 标签是否缺少规则归属：历史传输据此提示需重新识别后才能反馈
const tagWithoutRule = (tag: string): boolean => tagRulesOf(tag).length === 0;

// tagFeedbackTargets 字段内全部「标签 × 规则」组合：操作列据此逐个渲染反馈入口
const tagFeedbackTargets = (field: DetailField): Array<{ tag: string; rule: TagRuleRef }> =>
  tagListOf(field).flatMap((tag) => tagRulesOf(tag).map((rule) => ({ tag, rule })));

// tagFeedbackCandidates 当前传输上全部「标签 × 规则」组合：反馈弹窗据此提供目标主体切换
const tagFeedbackCandidates = computed<Array<{ tag: string; rule: TagRuleRef }>>(() => {
  const tags = item.value?.tags;
  const list = Array.isArray(tags) ? tags.map(String) : [];
  return list.flatMap((tag) => tagRulesOf(tag).map((rule) => ({ tag, rule })));
});

// tagRuleLabel 规则入口文案：优先展示规则名，规则已删除时回退标识，保证入口仍可区分
const tagRuleLabel = (rule: TagRuleRef): string =>
  rule.ruleName !== "" ? rule.ruleName : `#${rule.ruleID}`;

// tagFeedbackLabel 反馈入口文案：规则名与标签同名时不再重复展示标签（标签已由值列展示），
// 改用通用动作文案；规则名不同时仍展示规则名，使同一标签的多条规则入口可区分
const tagFeedbackLabel = (tag: string, rule: TagRuleRef): string => {
  const label = tagRuleLabel(rule);
  return label === tag ? i18n.global.t("page.feedbackLoop.action.tagFeedback") : label;
};

// tagFeedbackTitle 反馈入口提示：完整说明本次反馈评估的是哪条规则
const tagFeedbackTitle = (rule: TagRuleRef): string =>
  i18n.global.t("page.feedbackLoop.notice.feedbackForRule", { rule: tagRuleLabel(rule) });

// tagAnchor 构造单个标签 × 单条规则的反馈锚点：相关主体为当前传输记录，
// 目标主体为产生该标签的标签规则；同一传输上的其它标签 / 规则作为可切换候选
const tagAnchor = (tag: string, rule: TagRuleRef): IdentificationFeedbackAnchor | null => {
  const data = item.value;
  const modelKey = trafficModelKeyOf(props.type);
  if (!data || !modelKey) {
    return null;
  }
  const method = String(data.method ?? "");
  const api = String(data.api ?? "");
  const subject = [method, api].filter((part) => part !== "").join(" ");
  const transportID = String(data.id ?? "");
  const targetRef = (candidate: TagRuleRef): string =>
    feedbackSubjectRef(
      candidate.ruleName !== ""
        ? `标签规则「${candidate.ruleName}」`
        : `标签规则 #${candidate.ruleID}`,
    );
  return {
    domain: identificationDomainValue("tag"),
    relatedModel: modelKey,
    relatedID: transportID,
    relatedRef: feedbackSubjectRef(
      subject !== "" ? `${subject} · 传输 ${transportID}` : `传输 ${transportID}`,
    ),
    targetID: String(rule.ruleID),
    targetRef: targetRef(rule),
    context: { tag },
    targetOptions: tagFeedbackCandidates.value.map((candidate) => ({
      targetID: String(candidate.rule.ruleID),
      targetRef: targetRef(candidate.rule),
      context: { tag: candidate.tag },
    })),
  };
};

// openTagFeedback 打开识别反馈弹窗：暂存该标签 × 规则的锚点，结论与原因由弹窗采集后提交
const openTagFeedback = (tag: string, rule: TagRuleRef): void => {
  feedbackAnchor.value = tagAnchor(tag, rule);
  feedbackOpen.value = true;
};

// ---- 明文查看 ----
// viewPlaintextAction 统一入口：构造 DetailField 后交共享明文对话框解密展示，
// loading 反馈给详情行按钮以标记正在加载的字段
const viewPlaintextAction = async (field: DetailField): Promise<void> => {
  plaintextLoading.value = field.key;
  try {
    await plaintextDialogRef.value?.open(field, props.type, field.label);
  } finally {
    plaintextLoading.value = "";
  }
};

// loadOptions 读取列表字段元信息（加密 / S3 语义与字段类型）：同一类型只拉取一次
const loadOptions = async (): Promise<void> => {
  if (optionsLoadedFor.value === props.type) {
    return;
  }
  await getResponse<MetaOut>(
    trafficListOptions(props.type),
    async (rsp) => {
      listMeta.value = rsp.data.meta;
      const kindSets = fieldKindSetsOfMeta(rsp.data.meta);
      cryptoKeys.value = kindSets.crypto ?? new Set<string>();
      s3Keys.value = kindSets.s3 ?? new Set<string>();
      optionsLoadedFor.value = props.type;
    },
    async (rsp) => appStore.notify({ text: rsp.summary, timeout: 3000, color: "error" }),
  );
};

// notifyMissingSubject 主体标识无法定位到记录时的统一提示，并关闭弹窗避免空白详情
const notifyMissingSubject = (): void => {
  appStore.notify({
    text: i18n.global.t("page.feedbackLoop.notice.missingSubject"),
    timeout: 3000,
    color: "error",
  });
  open.value = false;
};

// 打开且携带标识时拉取详情；配置元信息与识别域枚举一并预取，保证字段语义与反馈锚点可用
watch(
  () => [props.modelValue, props.transportID, props.type] as const,
  async ([visible, id, type]) => {
    if (!visible) {
      return;
    }
    if (String(id).trim() === "") {
      notifyMissingSubject();
      return;
    }
    item.value = null;
    await Promise.all([
      ensureEnum(EnumClass.identificationDomain),
      ensureEnum(EnumClass.tagRuleModel),
      ensureEnum(EnumClass.deviceCategory),
      loadOptions(),
    ]);
    await getResponse<Record<string, unknown>>(
      trafficDetailGet(type, { id: String(id) }),
      async (rsp) => {
        item.value = rsp.data ?? null;
        if (!item.value) {
          notifyMissingSubject();
        }
      },
      async (rsp) => {
        appStore.notify({ text: rsp.summary, timeout: 3000, color: "error" });
        open.value = false;
      },
    );
  },
  { immediate: true },
);
</script>
