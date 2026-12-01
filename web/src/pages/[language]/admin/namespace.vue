<template>
  <main-layout current-nav="admin">
    <template #body>
      <search-table
        ref="searchTableRef"
        :list-request="namespaceListGet"
        :options-request="namespaceListOptions"
        :actions="getActions"
        :batch-actions="getBatchActions"
        :create="openCreateDialogAction"
        :perms="{
          create: Perm.admin.namespace.create,
          delete: Perm.admin.namespace.remove,
          actions: {
            activate: Perm.admin.namespace.status,
            deactivate: Perm.admin.namespace.status,
          },
        }"
        :project-fields="projectFields"
        model-name="namespace"
      >
        <!-- 状态列：暂停在鉴权前拒绝该租户的全部请求（数据保留、可随时恢复），
             故以 chip 明示当前状态，而不是让用户从行操作反推；文案取枚举注册表 -->
        <template #cell-status="{ item }">
          <v-chip size="small" :color="item.status === 'active' ? 'success' : 'warning'">
            {{ enumLabelOf(EnumClass.namespaceStatus, item.status) }}
          </v-chip>
        </template>
      </search-table>
      <confirm-dialog
        ref="confirmDialogRef"
        :title="$t(`model.namespace.name`)"
        prepend-icon="mdi-group"
        @confirm="itemDeleteAction"
      >
        <template #body="{ proxy }">
          <confirm-alert
            v-if="batchState"
            :action="$t('action.delete')"
            :text="$t('notice.batchConfirm', { count: batchState?.items.length ?? 0 })"
          />
          <confirm-alert
            v-else
            :action="$t('action.delete')"
            :text="
              $t(`notice.deleteConfirm`, {
                category: $t(`model.namespace.name`),
                key: proxy.name,
              })
            "
          />
        </template>
      </confirm-dialog>
      <!-- 生命周期确认：暂停会让该租户的全部接口在鉴权前被拒绝，影响面与删除同级，故同样二次确认 -->
      <confirm-dialog
        ref="statusDialogRef"
        :title="$t(`model.namespace.name`)"
        prepend-icon="mdi-pause-circle-outline"
        @confirm="statusChangeAction"
      >
        <template #body="{ proxy }">
          <confirm-alert
            :action="$t(statusTarget?.next === 'suspended' ? 'action.deactivate' : 'action.activate')"
            :text="$t('notice.namespaceStatusConfirm', { key: proxy.name })"
          />
        </template>
      </confirm-dialog>
      <temp-editable-dialog
        ref="createDialogRef"
        :title="$t(`model.namespace.name`)"
        :confirm-disabled="!createForm.meta.value.dirty || !createForm.meta.value.valid"
        force-editable
        prepend-icon="mdi-group"
        @confirm="createAction"
      >
        <template #body>
          <v-form>
            <v-row density="compact">
              <v-col cols="12">
                <v-text-field
                  v-model="createName"
                  v-bind="createNameProps"
                  :label="$t('model.namespace.field.name')"
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <v-textarea
                  v-model="createDescription"
                  v-bind="createDescriptionProps"
                  :label="$t('model.namespace.field.description')"
                  rows="3"
                />
              </v-col>
            </v-row>
            <!-- 开通即赋权：创建者会被自动加入本租户的 tenant-admin；此处可选再生成一条邀请码，
                 便于把首个管理员凭据直接转达出去 -->
            <v-row density="compact">
              <v-col cols="12">
                <v-checkbox
                  v-model="createInvite"
                  density="compact"
                  hide-details
                  :label="$t('model.namespace.field.invite')"
                />
              </v-col>
            </v-row>
          </v-form>
        </template>
      </temp-editable-dialog>
      <!-- 邀请码一次性展示：签发响应是唯一来源，关闭后不可再查 -->
      <v-dialog v-model="invitationDialog" max-width="560">
        <v-card>
          <v-card-title>{{ $t("model.namespace.field.invitationCode") }}</v-card-title>
          <v-card-text>
            <p class="mb-3 text-body-medium">{{ $t("notice.namespaceInvitationHint") }}</p>
            <v-sheet class="pa-3 text-body-medium text-break" rounded="lg" color="surface-variant">
              <code>{{ invitationCode }}</code>
            </v-sheet>
          </v-card-text>
          <v-card-actions>
            <v-spacer />
            <v-btn variant="text" @click="invitationDialog = false">
              {{ $t("action.close") }}
            </v-btn>
          </v-card-actions>
        </v-card>
      </v-dialog>
      <temp-editable-dialog
        ref="editDialogRef"
        :title="$t(`model.namespace.name`)"
        :confirm-disabled="!updateForm.meta.value.dirty || !updateForm.meta.value.valid"
        prepend-icon="mdi-group"
        @confirm="itemUpdateAction"
      >
        <template #body="{ proxy, editable }">
          <v-form>
            <v-row density="compact">
              <v-col cols="12">
                <v-text-field
                  v-model="proxy.name"
                  :label="$t('model.namespace.field.name')"
                  disabled
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <v-textarea
                  v-model="updateDescription"
                  v-bind="updateDescriptionProps"
                  :label="$t('model.namespace.field.description')"
                  :disabled="!editable"
                  rows="3"
                />
              </v-col>
            </v-row>
          </v-form>
        </template>
      </temp-editable-dialog>
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Admin Namespace List
meta:
  title: title.namespaceAdmin
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts">
import {
  namespaceCreate,
  namespaceDetailGet,
  namespaceDelete,
  namespaceListGet,
  namespaceListOptions,
  namespaceStatusSet,
  namespaceUpdate,
} from "@/apis/admin";
import { getResponse, getSimpleResponse } from "@/apis/base";
import { Perm } from "@/perms";
import type { BatchActions, ItemActions } from "@/components/@types/table";
import type { BatchResultOut } from "@/apis/@types/admin";
import { useAppStore } from "@/stores/app";
import { DEFAULT_NAMESAPCE } from "@/stores/local";
import { useUserStore } from "@/stores/user";
import type { NamespaceDetailOut } from "./@types";
import i18n from "@/utils/i18n";
import { useForm } from "vee-validate";
import { createNamespaceSchema, updateNamespaceSchema } from "@/schemas/namespace";
import { vuetifyCfg } from "@/utils/form";
import { EnumClass, ensureEnum, enumLabelOf } from "@/utils/enums";

// 生命周期状态标签经统一枚举注册表翻译（enum.namespaceStatus.*），不在页面内重复声明文案
ensureEnum(EnumClass.namespaceStatus);

const updateForm = useForm({
  validationSchema: updateNamespaceSchema,
});

const createForm = useForm({
  validationSchema: createNamespaceSchema,
});

const [updateDescription, updateDescriptionProps] = updateForm.defineField(
  "description",
  vuetifyCfg,
);

const [createName, createNameProps] = createForm.defineField("name", vuetifyCfg);

const [createDescription, createDescriptionProps] = createForm.defineField(
  "description",
  vuetifyCfg,
);

const appStore = useAppStore();
const userStore = useUserStore();
const searchTableRef = useTemplateRef("searchTableRef");
const confirmDialogRef = useTemplateRef("confirmDialogRef");
const statusDialogRef = useTemplateRef("statusDialogRef");
const editDialogRef = useTemplateRef("editDialogRef");
const createDialogRef = useTemplateRef("createDialogRef");

// projectFields 字段投影：行操作依赖字段恒定投影，避免用户隐藏对应列后行操作失效
// （status 决定行操作是「暂停」还是「恢复」）
const projectFields = (visible: string[]): string[] => ["id", "name", "status", ...visible];

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const getActions = (item: Record<string, any>): ItemActions => {
  const actions: ItemActions = {
    edit: detailGetAction,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    delete: function (row: Record<string, any>): void {
      batchState.value = null;
      confirmDialogRef.value?.open(row);
    },
  };
  // 内置默认命名空间不可暂停：请求未携带命名空间时一律回落到 default，
  // 暂停它会让整站请求全部失败（后端同样拒绝，此处不展示入口以免误操作）
  if (item.name !== DEFAULT_NAMESAPCE) {
    const next = item.status === "active" ? "suspended" : "active";
    actions[next === "suspended" ? "deactivate" : "activate"] = () => statusToggleAction(item);
  }
  return actions;
};

// 生命周期切换的执行目标：确认弹窗只承载展示，真正的目标状态在打开时锁定，
// 避免确认期间行数据变化导致状态写反
const statusTarget = ref<{ name: string; next: string } | null>(null);

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const statusToggleAction = (item: Record<string, any>): void => {
  statusTarget.value = {
    name: item.name as string,
    next: item.status === "active" ? "suspended" : "active",
  };
  statusDialogRef.value?.open(item);
};

// 提交生命周期变更：成功后刷新列表与授权快照——暂停的租户须立刻从切换器中消失
const statusChangeAction = async (): Promise<void> => {
  const target = statusTarget.value;
  if (!target) {
    return;
  }
  statusTarget.value = null;
  await getSimpleResponse(
    namespaceStatusSet(target.name, target.next),
    async (rsp) => {
      await refreshAfterNamespaceChange();
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const detailGetAction = async (item: Record<string, any>): Promise<void> => {
  await getResponse<NamespaceDetailOut>(
    namespaceDetailGet(item.name as string),
    async (rsp) => {
      // 复位与回填同属打开动作：原子重置全部字段与校验状态
      updateForm.resetForm({ values: { description: rsp.data.description } });
      editDialogRef.value?.open(rsp.data);
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const itemUpdateAction = (proxy: Record<string, any>) => {
  updateForm.handleSubmit(async (values) => {
    await getSimpleResponse(
      namespaceUpdate(proxy.name, {
        description: values.description,
      }),
      async (rsp) => {
        await searchTableRef.value?.refresh();
        // 刷新授权快照，保证右上角命名空间切换列表实时反映增删改结果
        await userStore.refreshAuthorization();
        appStore.notify({
          text: rsp.summary,
          timeout: 3000,
          color: "success",
        });
      },
      async (rsp) => {
        appStore.notify({
          text: rsp.summary,
          timeout: 3000,
          color: "error",
        });
      },
    );
  })();
};

// ---- 批量删除 ----
// applyBatchResult 统一处理 BatchResultOut 响应：存在失败条目时以 error 提示失败数，否则沿用成功摘要
const applyBatchResult = (summary: string, result: BatchResultOut): void => {
  if (result.failed.length > 0) {
    appStore.notify({
      text: i18n.global.t("notice.batchResult", {
        succeeded: result.succeeded,
        failed: result.failed.length,
      }),
      timeout: 3000,
      color: "error",
    });
    return;
  }
  appStore.notify({
    text: summary,
    timeout: 3000,
    color: "success",
  });
};

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type BatchState = { items: Record<string, any>[] };
const batchState = ref<BatchState | null>(null);

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const getBatchActions = (items: Record<string, any>[]): BatchActions => {
  return {
    delete: () => {
      batchState.value = { items };
      confirmDialogRef.value?.open({});
    },
  };
};

// refreshAfterNamespaceChange 刷新列表并同步授权快照（命名空间增删影响右上角切换列表）
const refreshAfterNamespaceChange = async (): Promise<void> => {
  await searchTableRef.value?.refresh();
  await userStore.refreshAuthorization();
};

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const batchDeleteAction = async (items: Record<string, any>[]): Promise<void> => {
  const names = items.map((i) => i.name as string);
  await getResponse<BatchResultOut>(
    namespaceDelete(names),
    async (rsp) => {
      applyBatchResult(rsp.summary, rsp.data);
      searchTableRef.value?.clearSelection?.();
      await refreshAfterNamespaceChange();
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const itemDeleteAction = async (proxy: Record<string, any>): Promise<void> => {
  const state = batchState.value;
  if (state) {
    batchState.value = null;
    await batchDeleteAction(state.items);
    return;
  }
  await getResponse<BatchResultOut>(
    namespaceDelete(proxy.name as string),
    async (rsp) => {
      applyBatchResult(rsp.summary, rsp.data);
      await refreshAfterNamespaceChange();
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
};

const openCreateDialogAction = () => {
  // 打开动作里原子复位全部字段
  const defaults = { name: "", description: "" };
  createForm.resetForm({ values: defaults });
  createInvite.value = false;
  createDialogRef.value?.open(defaults);
};

// createInvite 是否在开通时同时生成租户管理员邀请码（生成的码在成功后一次性展示）
const createInvite = ref(false);

// invitationCode 本次开通生成的邀请码；非空时弹出转达弹窗
const invitationCode = ref("");
const invitationDialog = ref(false);

const createAction = createForm.handleSubmit(async (values) => {
  await getResponse<{ invitationCode: string }>(
    namespaceCreate({
      // 名称单行文本提交前去除首尾空白，避免误输入空白创建出看似相同实则不同的记录
      name: (values.name as string).trim(),
      description: values.description,
      invite: createInvite.value,
    }),
    async (rsp) => {
      await searchTableRef.value?.refresh();
      // 刷新授权快照，保证右上角命名空间切换列表实时反映增删改结果
      await userStore.refreshAuthorization();
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
      // 邀请码只在签发响应中出现一次，开通成功后立即展示，避免事后无处可查
      if (rsp.data.invitationCode) {
        invitationCode.value = rsp.data.invitationCode;
        invitationDialog.value = true;
      }
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
});
</script>
