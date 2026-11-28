<template>
  <!-- 列表启用态开关单元格：即时写入 + 乐观更新 + 按行 pending。
       展示态经 modelValue 传入（父级用 v-model 绑定行字段），写入经 request(next) 发起；
       请求期间仅该行显示 loading 并禁用，失败时回退到原状态并提示，成功后无需整表刷新。
       size 写 Vuetify 档位名 small（即「sm」档，无 sm 字面值；全站已完成同值登记，
       此处显式声明以固定列表开关档位）。 -->
  <v-switch
    :model-value="modelValue"
    size="small"
    color="primary"
    hide-details
    :loading="pending"
    :disabled="pending || disabled"
    @update:model-value="onToggle"
  />
</template>

<script setup lang="ts" name="enabled-switch-cell">
import type { PropType } from "vue";
import type { AxiosPromise } from "axios";
import type { BatchFailureReasonOut, BatchResultOut } from "@/apis/@types/admin";
import { getResponse } from "@/apis/base";
import { useAppStore } from "@/stores/app";

const props = defineProps({
  modelValue: {
    type: Boolean,
    required: true,
  },
  // 写入请求：入参为开关目标态；允许返回 Promise（如先取详情再以整表单更新的复合请求）
  request: {
    type: Function as PropType<(next: boolean) => AxiosPromise>,
    required: true,
  },
  disabled: {
    type: Boolean,
    default: false,
  },
});

const emits = defineEmits<{ "update:modelValue": [boolean] }>();

const appStore = useAppStore();
// 该行写入进行中标记：只作用于本行实例，不影响其他行与整表
const pending = ref(false);

// batchFailureOf 取批量结果中的首条失败原因：行的启停与批量动作共用同一动作接口，
// 后端以 HTTP 200 + {succeeded, failed} 表达逐条结果，故不能只凭响应码判为成功
// （否则写失败的行会被当作成功、UI 保持乐观态，刷新后又回到原状）。
// 非批量接口（响应无 failed 数组）返回 undefined；failed 须为数组，避免把同名数值统计字段误判为失败明细。
const batchFailureOf = (data: unknown): BatchFailureReasonOut | undefined => {
  const result = data as BatchResultOut | undefined;
  return Array.isArray(result?.failed) && result.failed.length > 0
    ? result.failed[0].reason
    : undefined;
};

// failureText 给出可展示的失败原因：详情更具体时优先用它，缺失则回退到错误码摘要
const failureText = (reason: BatchFailureReasonOut): string =>
  typeof reason.details === "string" && reason.details ? reason.details : reason.summary;

const onToggle = async (next: boolean | null): Promise<void> => {
  const target = next === true;
  if (target === props.modelValue) {
    return;
  }
  const previous = props.modelValue;
  // 乐观更新：先落 UI，失败时回退
  emits("update:modelValue", target);
  pending.value = true;
  try {
    await getResponse<BatchResultOut | undefined>(
      props.request(target),
      async (rsp) => {
        const failure = batchFailureOf(rsp.data);
        // 后端已受理但本行写入失败：回退乐观更新并展示该条失败原因
        if (failure) {
          emits("update:modelValue", previous);
          appStore.notify({
            text: failureText(failure),
            timeout: 3000,
            color: "error",
          });
          return;
        }
        appStore.notify({
          text: rsp.summary,
          timeout: 3000,
          color: "success",
        });
      },
      async (rsp) => {
        emits("update:modelValue", previous);
        appStore.notify({
          text: rsp.summary,
          timeout: 3000,
          color: "error",
        });
      },
    );
  } finally {
    pending.value = false;
  }
};
</script>
