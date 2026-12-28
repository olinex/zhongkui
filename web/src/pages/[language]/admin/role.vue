<template>
  <main-layout current-nav="admin">
    <template #body>
      <search-table
        ref="searchTableRef"
        :list-request="roleListGet"
        :options-request="roleListOptions"
        :actions="getActions"
        :batch-actions="getBatchActions"
        :create="openCreateDialogAction"
        :perms="{ create: Perm.admin.role.create, delete: Perm.admin.role.remove }"
        :project-fields="projectFields"
        model-name="role"
      >
        <!-- 权限模板列只展示数量：模板明细在编辑弹窗的表格中查看，故补单位与说明提示，避免裸数字难以理解 -->
        <template #cell-permissions="{ item }">
          <v-tooltip location="top" :text="$t('model.role.permissionsHint')">
            <template #activator="{ props: activatorProps }">
              <span v-bind="activatorProps">{{
                $t("model.role.permissionsCount", {
                  count: item.permissions?.length ?? 0,
                })
              }}</span>
            </template>
          </v-tooltip>
        </template>
      </search-table>
      <confirm-dialog
        ref="confirmDialogRef"
        :title="$t(`model.role.name`)"
        prepend-icon="mdi-shield-account"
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
                category: $t(`model.role.name`),
                key: proxy.name,
              })
            "
          />
        </template>
      </confirm-dialog>
      <temp-editable-dialog
        ref="createDialogRef"
        :title="$t('model.role.name')"
        :confirm-disabled="!createForm.meta.value.dirty || !createForm.meta.value.valid"
        force-editable
        prepend-icon="mdi-shield-plus-outline"
        @confirm="createAction"
      >
        <template #body>
          <v-form>
            <v-row density="compact">
              <v-col cols="12">
                <v-text-field
                  v-model="createName"
                  v-bind="createNameProps"
                  :label="$t('model.role.field.name')"
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <v-textarea
                  v-model="createDescription"
                  v-bind="createDescriptionProps"
                  :label="$t('model.role.field.description')"
                  rows="3"
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <inner-edit-table
                  v-model="createPermissions"
                  :headers="rolePermissionHeaders"
                  :search-headers="rolePermissionSearchHeaders"
                  :search-request="rbacPolicyTemplateListGet"
                  :list-item-action="true"
                  order-by-field="createdAt"
                >
                  <template #list-item-action="{ editable: listEditable, removeItem }">
                    <v-btn
                      :disabled="!listEditable"
                      icon="mdi-minus"
                      variant="tonal"
                      color="error"
                      :title="$t('action.remove')"
                      :aria-label="$t('action.remove')"
                      @click="removeItem()"
                    />
                  </template>
                  <template #item-title="{ item }">
                    <span class="font-weight-medium">{{ item.action }}</span>
                    &nbsp;{{ item.target }}
                  </template>
                  <template #item-subtitle="{ item }">
                    {{ enumLabelOf(EnumClass.templateScope, item.scope) }}
                  </template>
                </inner-edit-table>
              </v-col>
            </v-row>
          </v-form>
        </template>
      </temp-editable-dialog>
      <temp-editable-dialog
        ref="editDialogRef"
        :title="$t('model.role.name')"
        :confirm-disabled="!updateForm.meta.value.dirty || !updateForm.meta.value.valid"
        :readonly="readonlyView"
        prepend-icon="mdi-shield-account"
        @confirm="itemUpdateAction"
      >
        <template #body="{ proxy, editable }">
          <v-form>
            <v-row density="compact">
              <v-col cols="12">
                <v-text-field v-model="proxy.name" :label="$t('model.role.field.name')" disabled />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <v-textarea
                  v-model="updateDescription"
                  v-bind="updateDescriptionProps"
                  :label="$t('model.role.field.description')"
                  :disabled="!editable"
                  rows="3"
                />
              </v-col>
            </v-row>
            <v-row density="compact">
              <v-col cols="12">
                <inner-edit-table
                  v-model="proxy.permissions"
                  :headers="rolePermissionHeaders"
                  :search-headers="rolePermissionSearchHeaders"
                  :search-request="rbacPolicyTemplateListGet"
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
                      @click="removePermissionAction(proxy.name, item, removeItem)"
                    />
                  </template>
                  <template #item-title="{ item }">
                    <span class="font-weight-medium">{{ item.action }}</span>
                    &nbsp;{{ item.target }}
                  </template>
                  <template #item-subtitle="{ item }">
                    {{ enumLabelOf(EnumClass.templateScope, item.scope) }}
                  </template>
                  <template #item-append="{ item, appendItem, close, editable: listEditable }">
                    <v-btn
                      :disabled="!listEditable"
                      :text="$t('action.add')"
                      color="primary"
                      variant="tonal"
                      size="small"
                      @click="
                        addPermissionAction(
                          proxy.name,
                          item.target,
                          item.action,
                          item,
                          appendItem,
                          close,
                        )
                      "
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
name: Admin Role List
meta:
  title: title.roleAdmin
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="admin-role">
import {
  rbacPolicyTemplateListGet,
  roleCreate,
  roleDelete,
  roleDetailGet,
  roleListGet,
  roleListOptions,
  rolePermissionAdd,
  rolePermissionRemove,
  roleUpdate,
} from "@/apis/admin";
import { getResponse, getSimpleResponse } from "@/apis/base";
import { Perm } from "@/perms";
import type { BatchActions, ItemActions, TableHeader } from "@/components/@types/table";
import type { RoleDetailOut } from "./@types";
import type { BatchResultOut } from "@/apis/@types/admin";
import { useAppStore } from "@/stores/app";
import { BackendDataType, SearchAction } from "@/types";
import i18n from "@/utils/i18n";
import { useForm } from "vee-validate";
import { createRoleSchema, updateRoleSchema } from "@/schemas/role";
import { vuetifyCfg } from "@/utils/form";
import { EnumClass, ensureEnum, enumLabelOf } from "@/utils/enums";

// 编辑表单：校验规则为 updateRoleSchema，用于修改角色描述。
const updateForm = useForm({
  validationSchema: updateRoleSchema,
});

// 新建表单：校验规则为 createRoleSchema，用于创建角色。
const createForm = useForm({
  validationSchema: createRoleSchema,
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
// 权限模板适用范围枚举：候选模板与已选模板的 scope 展示均经统一枚举注册表翻译
ensureEnum(EnumClass.templateScope);
const searchTableRef = useTemplateRef("searchTableRef");
const confirmDialogRef = useTemplateRef("confirmDialogRef");
const createDialogRef = useTemplateRef("createDialogRef");
const editDialogRef = useTemplateRef("editDialogRef");

// 角色内嵌权限模板表格的列定义。
const rolePermissionHeaders = computed<Array<TableHeader>>(() => [
  {
    key: "target",
    title: i18n.global.t("model.role.field.target"),
    align: "start",
    type: BackendDataType.STRING,
    sortable: false,
  },
  {
    key: "action",
    title: i18n.global.t("model.role.field.action"),
    align: "start",
    type: BackendDataType.STRING,
    sortable: false,
  },
  {
    key: "scope",
    title: i18n.global.t("model.role.field.scope"),
    align: "start",
    type: BackendDataType.STRING,
    sortable: false,
  },
]);

// 角色内嵌权限模板表格的搜索列定义。
const rolePermissionSearchHeaders: Record<string, SearchAction> = {
  target: SearchAction.CONTAIN,
  action: SearchAction.CONTAIN,
};

// projectFields 字段投影：行操作依赖字段恒定投影（name 定位、builtin 控制可操作性），
// 避免用户隐藏对应列后行操作失效
const projectFields = (visible: string[]): string[] => ["id", "name", "builtin", ...visible];

// readonlyView 标记当前弹窗是否为只读查看：内置角色不可修改，仅提供「详情」入口，
// 弹窗内不展示「修改」按钮，避免误以为可编辑。
const readonlyView = ref(false);

// 行操作定义：内置角色只读（提供「详情」查看权限模板），其余行编辑走详情弹窗、删除走确认弹窗。
const getActions = (item: Record<string, unknown>): ItemActions => {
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

// 拉取角色详情并打开编辑弹窗；内置角色以只读态打开，仅查看权限模板。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const detailGetAction = async (item: Record<string, any>): Promise<void> => {
  await getResponse<RoleDetailOut>(
    roleDetailGet(item.name),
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

// 提交角色描述修改。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const itemUpdateAction = (proxy: Record<string, any>) => {
  updateForm.handleSubmit(async (values) => {
    await getSimpleResponse(
      roleUpdate(proxy.name, {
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

// 批量操作定义：内置角色不可删除，仅对可选行提供删除并二次确认。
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

// 批量删除角色并刷新列表。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const batchDeleteAction = async (items: Record<string, any>[]): Promise<void> => {
  const names = items.map((i) => i.name as string);
  await getResponse<BatchResultOut>(
    roleDelete(names),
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

// 删除单条或批量选中的角色，并刷新列表。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const itemDeleteAction = async (proxy: Record<string, any>): Promise<void> => {
  const state = batchState.value;
  if (state) {
    batchState.value = null;
    await batchDeleteAction(state.items);
    return;
  }
  await getResponse<BatchResultOut>(
    roleDelete(proxy.name as string),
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

// 新建弹窗中暂存的权限模板：纯本地编辑，随创建请求一次性提交（不调用增删接口），
// 使「创建角色」与「赋予权限模板」一步完成
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const createPermissions = ref<Record<string, any>[]>([]);

// 打开新建弹窗并重置表单。
const openCreateDialogAction = () => {
  // 打开动作里原子复位全部字段
  const defaults = { name: "", description: "" };
  createForm.resetForm({ values: defaults });
  createPermissions.value = [];
  createDialogRef.value?.open(defaults);
};

// 提交新建角色：角色与已选权限模板一次提交，后端在同一事务内写入。
const createAction = createForm.handleSubmit(async (values) => {
  await getSimpleResponse(
    roleCreate({
      // 名称单行文本提交前去除首尾空白，避免误输入空白创建出看似相同实则不同的记录
      name: (values.name as string).trim(),
      description: values.description,
      permissions: createPermissions.value.map((item) => ({
        target: item.target as string,
        action: item.action as string,
      })),
    }),
    async (rsp) => {
      createPermissions.value = [];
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

// 为角色添加权限模板：写入成功后把候选条目并入已选列表。
const addPermissionAction = async (
  roleName: string,
  target: string,
  action: string,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  item: Record<string, any>,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  appendItem: (item: Record<string, any>) => void,
  close: () => void,
): Promise<void> => {
  await getSimpleResponse(
    rolePermissionAdd(roleName, { target, action }),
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

// 从角色移除一条权限模板。
const removePermissionAction = async (
  roleName: string,
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  item: Record<string, any>,
  callback: () => void,
): Promise<void> => {
  await getSimpleResponse(
    rolePermissionRemove(roleName, {
      target: item.target,
      action: item.action,
    }),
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
