<template>
  <main-layout current-nav="admin">
    <template #body>
      <search-table
        ref="searchTableRef"
        :list-request="groupListGet"
        :options-request="groupListOptions"
        :actions="getActions"
        :batch-actions="getBatchActions"
        :create="openCreateDialogAction"
        :perms="{ create: Perm.admin.group.create, delete: Perm.admin.group.remove }"
        :project-fields="projectFields"
        model-name="group"
      >
        <template #cell-roles="{ item }">
          {{ roleNames(item) }}
        </template>
      </search-table>
      <confirm-dialog
        ref="confirmDialogRef"
        :title="$t(`model.group.name`)"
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
                category: $t(`model.group.name`),
                key: proxy.name,
              })
            "
          />
        </template>
      </confirm-dialog>
      <temp-editable-dialog
        ref="createDialogRef"
        :title="$t('model.group.name')"
        :confirm-disabled="!createForm.meta.value.dirty || !createForm.meta.value.valid"
        force-editable
        prepend-icon="mdi-account-multiple"
        @confirm="createAction"
      >
        <template #body>
          <v-form>
            <v-row density="compact">
              <v-col cols="12">
                <v-text-field
                  v-model="createName"
                  v-bind="createNameProps"
                  :label="$t('model.group.field.name')"
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <v-textarea
                  v-model="createDescription"
                  v-bind="createDescriptionProps"
                  :label="$t('model.group.field.description')"
                  rows="3"
                />
              </v-col>
            </v-row>
          </v-form>
        </template>
      </temp-editable-dialog>
      <temp-editable-dialog
        ref="editDialogRef"
        :title="$t('model.group.name')"
        :confirm-disabled="!updateForm.meta.value.dirty || !updateForm.meta.value.valid"
        :readonly="readonlyView"
        prepend-icon="mdi-account-multiple"
        @confirm="itemUpdateAction"
      >
        <template #body="{ proxy, editable }">
          <v-form>
            <v-row density="compact">
              <v-col cols="12">
                <v-text-field v-model="proxy.name" :label="$t('model.group.field.name')" disabled />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <v-textarea
                  v-model="updateDescription"
                  v-bind="updateDescriptionProps"
                  :label="$t('model.group.field.description')"
                  :disabled="!editable"
                  rows="3"
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <inner-edit-table
                  v-model="proxy.roles"
                  :headers="groupRoleHeaders"
                  :search-headers="groupRoleSearchHeaders"
                  :search-request="roleListGet"
                  :list-item-action="true"
                  :editable="editable"
                  order-by-field="createdAt"
                >
                  <template #list-item-action="{ item, editable: listEditable, removeItem }">
                    <v-btn
                      :disabled="!listEditable"
                      icon="mdi-minus"
                      variant="tonal"
                      color="error"
                      :title="$t('action.remove')"
                      :aria-label="$t('action.remove')"
                      @click="removeRoleAction(proxy.name, item, removeItem)"
                    />
                  </template>
                  <template #item-title="{ item }">
                    <span class="font-weight-medium">{{ item.name }}</span>
                  </template>
                  <template #item-subtitle="{ item }">
                    {{ item.ownerTenant }}
                  </template>
                  <template #item-append="{ item, appendItem, close, editable: listEditable }">
                    <v-btn
                      :disabled="!listEditable"
                      :text="$t('action.add')"
                      color="primary"
                      variant="tonal"
                      size="small"
                      @click="addRoleAction(proxy.name, item.name, item, appendItem, close)"
                    />
                  </template>
                </inner-edit-table>
              </v-col>
            </v-row>
          </v-form>
        </template>
      </temp-editable-dialog>
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Admin Group List
meta:
  title: title.groupAdmin
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts">
import {
  groupCreate,
  groupDelete,
  groupDetailGet,
  groupListGet,
  groupListOptions,
  groupRoleAdd,
  groupRoleRemove,
  groupUpdate,
  roleListGet,
} from "@/apis/admin";
import { getResponse, getSimpleResponse } from "@/apis/base";
import { Perm } from "@/perms";
import type { BatchActions, ItemActions, TableHeader } from "@/components/@types/table";
import type { GroupDetailOut } from "./@types";
import type { BatchResultOut } from "@/apis/@types/admin";
import { useAppStore } from "@/stores/app";
import { BackendDataType, SearchAction } from "@/types";
import i18n from "@/utils/i18n";
import { useForm } from "vee-validate";
import { updateGroupSchema, createGroupSchema } from "@/schemas/group";
import { vuetifyCfg } from "@/utils/form";

// 编辑表单：校验规则为 updateGroupSchema，用于修改用户组描述。
const updateForm = useForm({
  validationSchema: updateGroupSchema,
});

// 新建表单：校验规则为 createGroupSchema，用于创建用户组。
const createForm = useForm({
  validationSchema: createGroupSchema,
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
const searchTableRef = useTemplateRef("searchTableRef");
const confirmDialogRef = useTemplateRef("confirmDialogRef");
const createDialogRef = useTemplateRef("createDialogRef");
const editDialogRef = useTemplateRef("editDialogRef");
// 用户组内嵌角色表格的列定义。
const groupRoleHeaders = computed<Array<TableHeader>>(() => [
  {
    key: "name",
    title: i18n.global.t("model.role.field.name"),
    align: "start",
    type: BackendDataType.STRING,
    sortable: false,
  },
  {
    key: "ownerTenant",
    title: i18n.global.t("model.role.field.ownerTenant"),
    align: "start",
    type: BackendDataType.STRING,
    sortable: false,
  },
]);

// 用户组内嵌角色表格的搜索列定义。
const groupRoleSearchHeaders: Record<string, SearchAction> = {
  name: SearchAction.CONTAIN,
};

// roleNames 把列表行的关联角色渲染为名称列表，避免数组对象直接落入单元格。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const roleNames = (item: Record<string, any>): string => {
  const roles = (item.roles ?? []) as Array<{ name: string }>;
  return roles.map((role) => role.name).join(", ");
};

// projectFields 字段投影：行操作依赖字段恒定投影（name 定位、builtin 控制可操作性），
// 避免用户隐藏对应列后行操作失效
const projectFields = (visible: string[]): string[] => ["id", "name", "builtin", ...visible];

// readonlyView 标记当前弹窗是否为只读查看：内置用户组不可修改，仅提供「详情」入口，
// 弹窗内不展示「修改」按钮，避免误以为可编辑。
const readonlyView = ref(false);

// 行操作定义：内置用户组只读（提供「详情」查看关联角色），其余行编辑走详情弹窗、删除走确认弹窗。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const getActions = (item: Record<string, any>): ItemActions => {
  if (item.builtin) {
    return { detail: detailGetAction };
  }
  return {
    edit: detailGetAction,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    delete: function (row: Record<string, any>): void {
      batchState.value = null;
      confirmDialogRef.value?.open(row);
    },
  };
};

// 拉取用户组详情并打开编辑弹窗；内置用户组以只读态打开，仅查看关联角色。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const detailGetAction = async (item: Record<string, any>): Promise<void> => {
  await getResponse<GroupDetailOut>(
    groupDetailGet(item.name),
    async (rsp) => {
      // 复位与回填同属打开动作：原子重置全部字段与校验状态
      updateForm.resetForm({ values: { description: rsp.data.description } });
      readonlyView.value = Boolean(item.builtin);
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

// 提交用户组描述修改。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const itemUpdateAction = (proxy: Record<string, any>) => {
  updateForm.handleSubmit(async (values) => {
    await getSimpleResponse(
      groupUpdate(proxy.name, {
        description: values.description,
      }),
      async (rsp) => {
        await searchTableRef.value?.refresh();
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

// 批量操作定义：内置用户组不可删除，仅对可选行提供删除并二次确认。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const getBatchActions = (items: Record<string, any>[]): BatchActions => {
  const deletable = items.filter((item) => !item.builtin);
  if (deletable.length === 0) {
    return {};
  }
  return {
    delete: () => {
      batchState.value = { items: deletable };
      confirmDialogRef.value?.open({});
    },
  };
};

// 批量删除用户组并刷新列表。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const batchDeleteAction = async (items: Record<string, any>[]): Promise<void> => {
  const names = items.map((i) => i.name as string);
  await getResponse<BatchResultOut>(
    groupDelete(names),
    async (rsp) => {
      applyBatchResult(rsp.summary, rsp.data);
      searchTableRef.value?.clearSelection?.();
      await searchTableRef.value?.refresh();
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

// 删除单条或批量选中的用户组，并刷新列表。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const itemDeleteAction = async (proxy: Record<string, any>): Promise<void> => {
  const state = batchState.value;
  if (state) {
    batchState.value = null;
    await batchDeleteAction(state.items);
    return;
  }
  await getResponse<BatchResultOut>(
    groupDelete(proxy.name as string),
    async (rsp) => {
      applyBatchResult(rsp.summary, rsp.data);
      await searchTableRef.value?.refresh();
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

// 打开新建弹窗并重置表单。
const openCreateDialogAction = () => {
  // 打开动作里原子复位全部字段
  const defaults = { name: "", description: "" };
  createForm.resetForm({ values: defaults });
  createDialogRef.value?.open(defaults);
};

// 提交新建用户组。
const createAction = createForm.handleSubmit(async (values) => {
  await getSimpleResponse(
    groupCreate({
      // 名称单行文本提交前去除首尾空白，避免误输入空白创建出看似相同实则不同的记录
      name: (values.name as string).trim(),
      description: values.description,
    }),
    async (rsp) => {
      await searchTableRef.value?.refresh();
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
});

// 为用户组关联角色：写入成功后把候选条目并入已关联列表。
const addRoleAction = async (
  groupName: string,
  roleName: string,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  item: Record<string, any>,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  appendItem: (item: Record<string, any>) => void,
  close: () => void,
): Promise<void> => {
  await getSimpleResponse(
    groupRoleAdd(groupName, { roleName }),
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
      appendItem(item);
      close();
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
      close();
    },
  );
};

// 取消用户组与角色的关联。
const removeRoleAction = async (
  groupName: string,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  item: Record<string, any>,
  callback: () => void,
): Promise<void> => {
  await getSimpleResponse(
    groupRoleRemove(groupName, { roleName: item.name }),
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
      callback();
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
</script>
