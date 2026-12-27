<template>
  <div v-if="result !== null || loading" class="rego-dry-run-panel zk-editor">
    <div v-if="loading" class="dry-run-body">
      <v-progress-linear indeterminate color="primary" class="mt-1" />
    </div>
    <div v-else class="dry-run-body">
      <!-- 整体错误 -->
      <v-alert v-if="result?.error" type="error" :text="result.error" class="mb-2" />
      <!-- 身份规则：展示提取到的标识值；未提取到时提示按匿名处理 -->
      <div v-if="isIdentityRule" class="result-block">
        <div class="result-label zk-label-caps">{{ $t("title.dryRunIdentity") }}</div>
        <div v-if="identityValue" class="d-flex flex-wrap">
          <v-chip color="primary" class="me-1 my-1">{{ identityValue }}</v-chip>
        </div>
        <v-alert v-else type="info" :text="$t('summary.noIdentityExtracted')" />
      </div>
      <!-- 标签结果：全部规则命中的标签汇总；未命中任何标签时提示 -->
      <div v-else class="result-block">
        <div class="result-label zk-label-caps">{{ $t("title.dryRunTags") }}</div>
        <div v-if="tagList.length" class="d-flex flex-wrap">
          <v-chip v-for="tag in tagList" :key="tag" color="primary" class="me-1 my-1">
            {{ tag }}
          </v-chip>
        </div>
        <v-alert v-else type="info" :text="$t('summary.noTagMatched')" />
      </div>
      <!-- 规则明细：每条规则的状态、耗时与命中的标签 / 提取到的标识值 -->
      <div v-if="ruleEntries.length" class="result-block">
        <div class="result-label zk-label-caps">{{ $t("title.dryRunRules") }}</div>
        <v-expansion-panels>
          <v-expansion-panel v-for="[name, rule] in ruleEntries" :key="name">
            <expansion-panel-title
              :icon="rule.error ? 'mdi-close-circle-outline' : 'mdi-check-circle-outline'"
              :color="rule.error ? 'error' : 'success'"
              :title="name"
              :subtitle="ruleSubtitle(rule)"
            >
              <template #actions>
                <span class="rule-duration zk-hint">
                  <v-icon size="x-small" class="me-1">mdi-timer-outline</v-icon>
                  {{ localDurationFormat(rule.duration) }}
                </span>
              </template>
            </expansion-panel-title>
            <v-expansion-panel-text>
              <v-alert v-if="rule.error" type="error" :text="rule.error" class="mb-2" />
              <div v-if="isIdentityRule && rule.identity" class="d-flex flex-wrap">
                <v-chip class="me-1 my-1">{{ rule.identity }}</v-chip>
              </div>
              <div v-else-if="!isIdentityRule && rule.tags?.length" class="d-flex flex-wrap">
                <v-chip v-for="tag in rule.tags" :key="tag" class="me-1 my-1">
                  {{ tag }}
                </v-chip>
              </div>
            </v-expansion-panel-text>
          </v-expansion-panel>
        </v-expansion-panels>
      </div>
    </div>
  </div>

  <!-- input 文档查看对话框：与标签规则样例详情一致，按字段表格展示，
       加密/S3 字段提供明文查看 -->
  <model-detail-dialog
    v-model="inputDialog"
    :title="$t('model.tagRuleSample.field.input')"
    :fields="detailFields"
    :plaintext-loading="plaintextLoading"
    @view-plaintext="viewPlaintextAction"
  />
  <plaintext-dialog ref="plaintextDialogRef" />
</template>

<script setup lang="ts" name="rego-dry-run-panel">
import { tagRuleDryRun } from "@/apis/tagEvent";
import {
  trafficCryptoKeysOf,
  trafficFieldTypesOf,
  trafficS3KeysOf,
  trafficTypeFromModelKey,
} from "@/apis/traffic";
import { getResponse } from "@/apis/base";
import type { DetailField } from "@/components/@types/detail";
import type { TagRuleKind } from "@/apis/@types/admin";
import { useAppStore } from "@/stores/app";
import { BackendDataType } from "@/types";
import i18n, { localDurationFormat } from "@/utils/i18n";
import { modelFieldTitle, modelTypeKeyToI18nKey } from "@/utils/modelField";
import type { TagRuleDryRunOut, TagRuleDryRunRuleOut } from "@/pages/[language]/tag-event/@types";

const props = defineProps<{
  /** 打标的流量模型注册名 */
  model: string;
  /** 规则类别（tagRuleKind 取值）：身份规则展示提取到的标识值，标签规则展示标签集合 */
  kind?: string;
  /** 规则体 rego 源码 */
  rego: string;
  /** rego 编辑器中选中样例的 input 文档，与编辑器保持同步 */
  sampleInput?: Record<string, unknown> | null;
}>();

const appStore = useAppStore();

const inputData = ref<Record<string, unknown>>({});
const loading = ref(false);
const result = ref<TagRuleDryRunOut | null>(null);

const inputDialog = ref(false);
const plaintextDialogRef = useTemplateRef("plaintextDialogRef");
const plaintextLoading = ref("");
// 加密 / S3 字段集合与字段渲染类型：全部来自流量列表 OPTIONS 自省，随模型切换加载
const cryptoKeys = ref(new Set<string>());
const s3Keys = ref(new Set<string>());
const fieldTypes = ref<Record<string, BackendDataType>>({});

watch(
  () => trafficTypeFromModelKey(props.model),
  async (trafficType) => {
    if (!trafficType) {
      cryptoKeys.value = new Set<string>();
      s3Keys.value = new Set<string>();
      fieldTypes.value = {};
      return;
    }
    const [crypto, s3, types] = await Promise.all([
      trafficCryptoKeysOf(trafficType),
      trafficS3KeysOf(trafficType),
      trafficFieldTypesOf(trafficType),
    ]);
    cryptoKeys.value = crypto;
    s3Keys.value = s3;
    fieldTypes.value = types;
  },
  { immediate: true },
);

// 与 rego 编辑器联动：编辑器内选中的样例 input 同步到此处，作为试运行输入。
watch(
  () => props.sampleInput,
  (val) => {
    inputData.value = val ?? {};
  },
  { immediate: true },
);

const tagList = computed<string[]>(() => result.value?.tags ?? []);
const identityValue = computed<string>(() => result.value?.identity ?? "");
// isIdentityRule 身份提取规则（client_identity / user_identity）：结果展示提取到的标识值
const isIdentityRule = computed<boolean>(
  () => props.kind === "client_identity" || props.kind === "user_identity",
);
const ruleEntries = computed<[string, TagRuleDryRunRuleOut][]>(() =>
  Object.entries(result.value?.rules ?? {}),
);

// ruleSubtitle 单条规则的副标题：身份规则展示提取到的标识值，标签规则展示命中标签数
const ruleSubtitle = (rule: TagRuleDryRunRuleOut): string => {
  if (rule.error) {
    return i18n.global.t("title.dryRunRuleFailed");
  }
  if (isIdentityRule.value) {
    return i18n.global.t("title.dryRunRuleIdentity", {
      value: rule.identity || i18n.global.t("summary.noIdentityExtracted"),
    });
  }
  return i18n.global.t("title.dryRunRuleTags", { count: rule.tags?.length ?? 0 });
};

// detailFields 试运行 input 字段：遍历 input 文档按模型类型翻译字段名；
// 加密/S3 字段经 OPTIONS 自省 kind 识别后提供明文查看，其余字段按自省类型由
// AdaptiveCell 以列表页方式渲染
const detailFields = computed<DetailField[]>(() => {
  const modelKey = modelTypeKeyToI18nKey(props.model);
  return Object.entries(inputData.value).map(([key, value]) => {
    const label = modelFieldTitle(modelKey, key);
    // 字段渲染类型来自 OPTIONS 自省，未知字段回退字符串
    const fieldType = fieldTypes.value[key] ?? BackendDataType.STRING;
    if (cryptoKeys.value.has(key) && typeof value === "string" && value !== "") {
      return {
        key,
        label,
        display: "",
        kind: "crypto" as const,
        length: 0,
        value,
        type: fieldType,
      };
    }
    if (s3Keys.value.has(key) && typeof value === "string" && value !== "") {
      return {
        key,
        label,
        display: value,
        kind: "s3" as const,
        length: Number(inputData.value[`${key}Length`] ?? 0),
        value,
        type: fieldType,
      };
    }
    return { key, label, display: "", kind: "plain" as const, length: 0, value, type: fieldType };
  });
});

// viewPlaintextAction 明文查看统一入口：model 参数用流量类型名（与后端权限点
// plaintext:{crypto|s3}:{model}:{field} 对应），loading 反馈给详情行按钮
const viewPlaintextAction = async (field: DetailField): Promise<void> => {
  const trafficType = trafficTypeFromModelKey(props.model);
  if (!trafficType) {
    return;
  }
  plaintextLoading.value = field.key;
  try {
    await plaintextDialogRef.value?.open(field, trafficType, field.label);
  } finally {
    plaintextLoading.value = "";
  }
};

// run 触发试运行：提交当前 rego 与 input，回填标签与规则明细结果。
const run = async (): Promise<void> => {
  result.value = null;
  loading.value = true;
  try {
    await getResponse<TagRuleDryRunOut>(
      tagRuleDryRun({
        // 草稿阶段 name 可为空（后端以占位名兜底）
        name: undefined,
        model: props.model,
        kind: props.kind as TagRuleKind | undefined,
        rego: props.rego,
        input: inputData.value,
      }),
      async (rsp) => {
        result.value = rsp.data;
      },
      async (rsp) => {
        appStore.notify({
          text: rsp.summary,
          timeout: 3000,
          color: "error",
        });
      },
    );
  } finally {
    loading.value = false;
  }
};

// 供父级调用：运行按钮（与校验按钮同行）与 input 查看按钮（样例选择框 suffix）
// 都位于本组件之外，通过 expose 暴露方法给 dialog 内的按钮绑定。
const openInput = (): void => {
  inputDialog.value = true;
};

defineExpose({ run, loading, openInput });
</script>

<style scoped>
/* 结果面板外壳（描边 / 圆角 / surface 背景）与三个编辑器一致，走全局 .zk-editor；
   展开面板的标题与内容内边距一律走 Vuetify 默认，此处只保留布局定位 */
.rego-dry-run-panel {
  margin-top: var(--zk-space-2);
}

.dry-run-body {
  padding: var(--zk-space-3);
}

/* 结果分区：标签汇总 / 规则明细，用标题分隔并明确各元素含义 */
.result-block {
  margin-top: var(--zk-space-2);
}

.result-label {
  margin-bottom: var(--zk-space-1);
}

.rule-duration {
  display: inline-flex;
  align-items: center;
}
</style>
