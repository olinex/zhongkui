<template>
  <!-- 邀请记录：标准列表页（筛选行 / 操作组 / 表格 / 列设置 / 分页）。
       签发入口与记录同处一页——邀请是「先签发、再在此跟踪状态」的一体动作；
       待兑换的邀请可撤销，撤销只置标记，已兑换记录保留作为审计痕迹。 -->
  <search-table
    ref="tableRef"
    :list-request="invitationListGet"
    :options-request="invitationListOptions"
    :actions="getActions"
    :create="openInviteDialogAction"
    :perms="{
      create: Perm.admin.invitation.create,
      actions: { revoke: Perm.admin.invitation.revoke },
    }"
    :extra-headers="extraHeaders"
    :project-fields="projectFields"
    :default-order-by="defaultOrderBy"
    model-name="tenantInvitation"
  >
    <template #cell-code="{ value }">
      <div class="d-flex align-center ga-2">
        <span class="font-mono text-body-small text-break">{{ value }}</span>
        <copy-btn :value="String(value)" />
      </div>
    </template>
    <!-- 指定账号：留空的邀请持码即可兑换，展示为「不限账号」 -->
    <template #cell-invitedUnionID="{ value }">
      <hex-string-chip v-if="value" :value="String(value)" :length="8" />
      <span v-else class="text-body-small on-surface-variant">
        {{ $t("page.userAdmin.anyAccount") }}
      </span>
    </template>
    <template #cell-usedByUnionID="{ value }">
      <hex-string-chip v-if="value" :value="String(value)" :length="8" />
      <span v-else class="text-body-small on-surface-variant">
        {{ $t("model.__base.value.blank") }}
      </span>
    </template>
    <!-- 状态列由撤销 / 兑换 / 过期三项时间推导，后端不落冗余状态列 -->
    <template #cell-status="{ item }">
      <v-chip size="small" :color="invitationStatusOf(item).color">
        {{ invitationStatusOf(item).label }}
      </v-chip>
    </template>
  </search-table>

  <!-- 邀请成员：签发一条邀请码，让已有账号加入本租户的指定用户组。
       指定受邀账号与过期时间均可选：前者留空表示持码即可兑换，后者留空表示永不过期。 -->
  <temp-editable-dialog
    ref="inviteDialogRef"
    :title="$t('title.invitationCreate')"
    :confirm-disabled="!inviteForm.meta.value.dirty || !inviteForm.meta.value.valid"
    force-editable
    prepend-icon="mdi-account-multiple-plus"
    @confirm="inviteCreateAction"
  >
    <template #body>
      <v-form>
        <v-row density="compact">
          <v-col cols="12">
            <v-select
              v-model="groupName"
              v-bind="groupNameProps"
              :items="groupOptions"
              :loading="groupOptionsLoading"
              :label="$t('model.group.name')"
            />
          </v-col>
        </v-row>
        <v-row density="compact">
          <v-col cols="12">
            <v-text-field
              v-model="invitedUnionID"
              v-bind="invitedUnionIDProps"
              :label="$t('model.tenant.field.invitedUnionID')"
              :hint="$t('page.userAdmin.invitedUnionIDHint')"
              persistent-hint
              clearable
            />
          </v-col>
        </v-row>
        <v-row density="compact">
          <v-col cols="12">
            <datetime-field v-model="expiresAt" :label="$t('model.tenant.field.expiresAt')" />
          </v-col>
        </v-row>
      </v-form>
    </template>
  </temp-editable-dialog>

  <!-- 邀请码展示：签发响应是唯一一次返回，关闭后仍可在记录里再看 -->
  <app-dialog
    v-model="codeDialog"
    :title="$t('title.invitationCode')"
    icon="mdi-account-multiple-plus"
    size="sm"
  >
    <v-alert type="info" variant="tonal" density="compact" class="mb-4">
      {{ $t("page.userAdmin.invitationTip") }}
    </v-alert>
    <div class="d-flex align-center ga-2">
      <span class="font-mono text-body-medium text-break">{{ invitationCode }}</span>
      <copy-btn :value="invitationCode" />
    </div>
    <template #footer>
      <v-btn :text="$t('action.close')" variant="text" @click="codeDialog = false" />
    </template>
  </app-dialog>
</template>

<script setup lang="ts" name="invitation-panel">
import { DateTime } from "luxon";
import { useForm } from "vee-validate";

import {
  groupListGet,
  invitationCreate,
  invitationListGet,
  invitationListOptions,
  invitationRevoke,
} from "@/apis/admin";
import { getResponse, getSimpleResponse } from "@/apis/base";
import type { InvitationCreateOut, InvitationOut } from "@/apis/@types/admin";
import type { ItemActions, SearchOut, TableHeader } from "@/components/@types/table";
import type { SortItem } from "vuetify/lib/components/VDataTable/composables/sort.mjs";
import type { GroupBaseDetailOut } from "@/pages/[language]/admin/@types";
import { Perm } from "@/perms";
import { invitationCreateSchema } from "@/schemas/user";
import { useAppStore } from "@/stores/app";
import { BackendDataType } from "@/types";
import { vuetifyCfg } from "@/utils/form";
import i18n from "@/utils/i18n";

const appStore = useAppStore();
const tableRef = useTemplateRef("tableRef");
const inviteDialogRef = useTemplateRef("inviteDialogRef");

// ---- 列表 ----
// defaultOrderBy 默认按签发时间倒序：新签发的邀请应排在首位，便于转达后立即核对
const defaultOrderBy: SortItem[] = [{ key: "createdAt", order: "desc" }];

// projectFields 字段投影：状态与撤销入口依赖三个时间列与指定账号，行操作另需 id，
// 故恒定投影这些字段，避免用户隐藏对应列后行内状态与撤销入口失效
const projectFields = (visible: string[]): string[] => [
  "id",
  "invitedUnionID",
  "expiresAt",
  "usedAt",
  "revokedAt",
  ...visible,
];

// extraHeaders 状态列：由撤销 / 兑换 / 过期三项时间推导，后端不落冗余状态列
// 以 computed 承载：切换语言时不卸载页面，列标题需随语言包更新
const extraHeaders = computed<TableHeader[]>(() => [
  {
    key: "status",
    title: i18n.global.t("model.tenant.field.status"),
    type: BackendDataType.STRING,
    align: "center",
    sortable: false,
  },
]);

// InvitationStatus 单条邀请的展示状态：label 为已翻译文案，revocable 表示是否仍可撤销
interface InvitationStatus {
  label: string;
  color: string;
  revocable: boolean;
}

// invitationStatusOf 由撤销 / 兑换 / 过期推导状态：撤销优先于兑换（撤销后一律不可再用），
// 兑换优先于过期（过期不改变既成事实的兑换记录）。
// 行载荷由表格以动态结构承载（Record），此处按 InvitationOut 读取所需字段。
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const invitationStatusOf = (row: Record<string, any>): InvitationStatus => {
  const invitation = row as InvitationOut;
  if (invitation.revokedAt !== null) {
    return { label: i18n.global.t("page.userAdmin.revoked"), color: "error", revocable: false };
  }
  if (invitation.usedAt !== null) {
    return { label: i18n.global.t("page.userAdmin.used"), color: "success", revocable: false };
  }
  if (invitation.expiresAt !== null && DateTime.fromISO(invitation.expiresAt) <= DateTime.now()) {
    return { label: i18n.global.t("page.userAdmin.expired"), color: "warning", revocable: false };
  }
  return { label: i18n.global.t("page.userAdmin.pending"), color: "info", revocable: true };
};

// getActions 行操作：仅「仍可撤销」的邀请提供撤销入口；其余行返回空集合，
// 让操作列不渲染菜单入口（撤销权限由 SearchTable 按 perms 再裁剪一次）
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const getActions = (item: Record<string, any>): ItemActions => {
  if (!invitationStatusOf(item).revocable) {
    return {};
  }
  return {
    revoke: () => void invitationRevokeAction(item),
  };
};

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const invitationRevokeAction = async (row: Record<string, any>): Promise<void> => {
  await getSimpleResponse(
    invitationRevoke((row as InvitationOut).id),
    async (rsp) => {
      await tableRef.value?.refresh();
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

// ---- 签发 ----
const inviteForm = useForm({ validationSchema: invitationCreateSchema });
const [groupName, groupNameProps] = inviteForm.defineField("groupName", vuetifyCfg);
const [invitedUnionID, invitedUnionIDProps] = inviteForm.defineField("invitedUnionID", vuetifyCfg);

// 过期时间可选，留空表示永不过期（提交时不传该字段）；
// DatetimeField 按绑定值类型回传 Date 或 ISO 字符串，故两者都要接受
const expiresAt = ref<Date | string | null>(null);

// 邀请码仅在签发响应中出现一次，先展示再由用户转达；记录列表里可再次查看
const codeDialog = ref(false);
const invitationCode = ref("");

// groupOptions 用户组候选：与用户编辑弹窗的成员关系同一来源（当前租户用户组 + 共享内置组）
const groupOptions = ref([] as { value: string; title: string }[]);
const groupOptionsLoading = ref(false);

const groupOptionsGetAction = async (): Promise<void> => {
  groupOptionsLoading.value = true;
  try {
    await getResponse<SearchOut<GroupBaseDetailOut>>(
      groupListGet({ page: 1, pageSize: 100, orderBy: [{ name: "name", order: 1 }] }),
      async (rsp) => {
        groupOptions.value = rsp.data.items.map((item) => ({ value: item.name, title: item.name }));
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
    groupOptionsLoading.value = false;
  }
};

const openInviteDialogAction = () => {
  // 打开动作里原子复位：用户组留空（必选）、指定账号与过期时间留空（均为可选）；
  // 用户组候选每次打开都重拉，避免切换租户后仍显示上一个租户的用户组
  inviteForm.resetForm({ values: { groupName: "", invitedUnionID: "" } });
  expiresAt.value = null;
  void groupOptionsGetAction();
  inviteDialogRef.value?.open({});
};

const inviteCreateAction = inviteForm.handleSubmit(async (values): Promise<void> => {
  // 指定账号留空表示持码即可兑换：缺省该字段而不是传空串，后端据此判定「不限账号」
  const invitee = ((values.invitedUnionID ?? "") as string).trim();
  await getResponse<InvitationCreateOut>(
    invitationCreate({
      groupName: values.groupName as string,
      ...(invitee === "" ? {} : { invitedUnionID: invitee }),
      // 留空表示永不过期：缺省该字段而不是传空串，避免后端按时间解析失败
      ...(expiresAt.value === null ? {} : { expiresAt: new Date(expiresAt.value).toISOString() }),
    }),
    async (rsp) => {
      invitationCode.value = rsp.data.code;
      codeDialog.value = true;
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
      await tableRef.value?.refresh();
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
