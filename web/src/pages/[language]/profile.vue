<template>
  <v-layout>
    <app-header />
    <v-main class="d-flex flex-column zk-page-main">
      <v-container class="pa-4 pa-md-6 zk-page-container">
        <temp-editable-dialog
          ref="createAccessDialogRef"
          :title="$t(`title.accessKey`)"
          :confirm-disabled="
            !accessKeyCreateForm.meta.value.dirty || !accessKeyCreateForm.meta.value.valid
          "
          prepend-icon="mdi-key"
          force-editable
          @confirm="accessKeyCreateAction"
        >
          <template #body>
            <v-form>
              <!-- 开关与日期字段同行：居中在行上声明（与 LLM 模型 / MCP 服务面板同一「开关 + 字段」组合一致）；
                   若只在开关列上声明 align-self-center，字段列仍按拉伸铺满行高，开关会比字段控件低 8px -->
              <v-row density="compact" class="align-center">
                <v-col cols="9">
                  <datetime-field
                    v-model="expiredAt"
                    v-bind="expiredAtProps"
                    :label="$t('model.accessKey.field.expiredAt')"
                  />
                </v-col>
                <v-col cols="3">
                  <v-switch
                    v-model="enabled"
                    v-bind="enabledProps"
                    color="success"
                    :label="$t('model.accessKey.field.enabled')"
                  />
                </v-col>
              </v-row>
              <v-row density="compact">
                <v-col cols="12">
                  <v-select
                    v-model="domains"
                    v-bind="domainsProps"
                    :items="domainOptions"
                    :label="$t('model.accessKey.field.domains')"
                    item-title="title"
                    item-value="value"
                    multiple
                    chips
                  />
                </v-col>
              </v-row>
              <!-- 生效租户：密钥的权限上限，只在勾选租户内可用；可选项为本人成员范围内的租户 -->
              <v-row density="compact">
                <v-col cols="12">
                  <v-select
                    v-model="tenants"
                    v-bind="tenantsProps"
                    :items="availableTenants"
                    :label="$t('model.accessKey.field.tenants')"
                    multiple
                    chips
                  />
                </v-col>
              </v-row>
              <v-row density="compact">
                <v-col cols="12">
                  <v-textarea
                    v-model="description"
                    v-bind="descriptionProps"
                    :label="$t('model.accessKey.field.description')"
                    rows="3"
                  />
                </v-col>
              </v-row>
            </v-form>
          </template>
        </temp-editable-dialog>

        <!-- 修改租户与领域：两者都是密钥的可用范围，调整后立即生效（后端为整体替换语义） -->
        <temp-editable-dialog
          ref="editScopeDialogRef"
          :title="$t('title.accessKeyScope')"
          :confirm-disabled="editDomains.length === 0 || editTenants.length === 0"
          prepend-icon="mdi-shield-edit-outline"
          force-editable
          @confirm="accessKeyScopeUpdateAction"
        >
          <template #body>
            <v-select
              v-model="editTenants"
              :items="availableTenants"
              :label="$t('model.accessKey.field.tenants')"
              :hint="$t('profile.accessKeyScopeHint')"
              persistent-hint
              multiple
              chips
            />
            <v-select
              v-model="editDomains"
              :items="domainOptions"
              :label="$t('model.accessKey.field.domains')"
              item-title="title"
              item-value="value"
              multiple
              chips
            />
          </template>
        </temp-editable-dialog>

        <confirm-dialog
          ref="confirmDialogRef"
          :title="$t('model.accessKey.name')"
          prepend-icon="mdi-key-remove"
          double-check
          @confirm="accessKeyRemoveAction"
        >
          <template #body="{ proxy }">
            <confirm-alert
              :action="$t('action.delete')"
              :text="
                $t(`notice.deleteConfirm`, {
                  category: $t(`model.accessKey.name`),
                  key: proxy.accessKeyID,
                })
              "
            />
          </template>
        </confirm-dialog>

        <!-- 一次性密钥弹窗：列表接口不返回 secret，创建响应是唯一一次下发明文的机会 -->
        <app-dialog
          v-model="secretDialog"
          :title="$t('title.secretOnce')"
          icon="mdi-key-plus"
          size="sm"
        >
          <v-alert type="warning" variant="tonal" density="compact" class="mb-4">
            {{ $t("profile.secretOnceTip") }}
          </v-alert>
          <div class="text-body-small on-surface-variant">
            {{ $t("model.accessKey.field.accessKeyID") }}
          </div>
          <div class="d-flex align-center ga-2 mb-4">
            <span class="font-mono text-body-medium text-break">{{ createdAccessKeyID }}</span>
            <copy-btn :value="createdAccessKeyID" />
          </div>
          <div class="text-body-small on-surface-variant">
            {{ $t("model.accessKey.field.accessKeySecret") }}
          </div>
          <div class="d-flex align-center ga-2">
            <span class="font-mono text-body-medium text-break">{{ createdAccessKeySecret }}</span>
            <copy-btn :value="createdAccessKeySecret" />
          </div>
          <template #footer>
            <v-btn :text="$t('action.close')" variant="text" @click="secretDialog = false" />
          </template>
        </app-dialog>

        <div class="d-flex align-center mb-5">
          <div>
            <h1 class="text-headline-small font-weight-bold mb-0">{{ $t("title.userProfile") }}</h1>
            <p class="text-body-medium on-surface-variant mb-0">{{ $t("profile.pageSubtitle") }}</p>
          </div>
          <v-spacer />
          <v-btn
            icon="mdi-arrow-left"
            variant="text"
            size="large"
            :title="$t('action.back')"
            :aria-label="$t('action.back')"
            @click="goBack"
          />
          <v-btn
            icon="mdi-home-outline"
            variant="text"
            size="large"
            :title="$t('title.home')"
            :aria-label="$t('title.home')"
            @click="gotoHome"
          />
        </div>

        <v-row>
          <!-- 个人资料摘要 -->
          <v-col cols="12" md="4" xl="3">
            <v-card class="profile-summary">
              <div class="text-center pa-6">
                <user-avatar :size="96" class="mx-auto mb-4" />
                <div class="text-title-large font-weight-bold text-truncate">
                  {{ userStore.nickleName }}
                </div>
                <div class="text-body-medium on-surface-variant text-truncate mb-3">
                  {{ userStore.email || INVALID_PLACEHOLDER }}
                </div>
                <hex-string-chip
                  size="x-small"
                  :value="userStore.unionID"
                  prefix="uid: "
                  :length="32"
                />
              </div>
            </v-card>
          </v-col>

          <!-- 设置分区：面板组裸放在描边盒内，盒内平铺条目（见 AGENTS.md「展开面板族」） -->
          <v-col cols="12" md="8" xl="9">
            <div class="zk-panel pa-4 mb-6">
              <v-expansion-panels>
                <!-- 个人信息 -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-account-outline"
                    :title="$t('title.profileInfo')"
                    :subtitle="$t('profile.infoSubtitle')"
                  />
                  <v-expansion-panel-text>
                    <v-form>
                      <v-row density="compact">
                        <v-col cols="12" sm="6">
                          <v-text-field
                            v-model="nickleName"
                            v-bind="nickleNameProps"
                            :label="$t('model.user.field.nickleName')"
                          />
                        </v-col>
                      </v-row>
                    </v-form>
                    <div class="d-flex justify-end pt-3">
                      <v-btn
                        v-request="profileChangeSubmit"
                        :disabled="!profileForm.meta.value.dirty || !profileForm.meta.value.valid"
                        color="primary"
                        prepend-icon="mdi-content-save-outline"
                      >
                        {{ $t("action.update") }}
                      </v-btn>
                    </div>
                  </v-expansion-panel-text>
                </v-expansion-panel>

                <!-- 头像：上传前在浏览器内居中裁剪压缩，未上传时展示 Identicon -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-account-circle-outline"
                    :title="$t('title.avatar')"
                    :subtitle="$t('profile.avatarSubtitle')"
                  />
                  <v-expansion-panel-text>
                    <div class="text-center mb-4">
                      <user-avatar :size="96" />
                    </div>
                    <v-file-input
                      v-model="avatarFile"
                      accept="image/png,image/jpeg,image/webp"
                      :label="$t('profile.avatarFile')"
                      :hint="$t('profile.avatarHint')"
                      persistent-hint
                    />
                    <div class="d-flex justify-end ga-2 pt-3">
                      <v-btn
                        color="primary"
                        prepend-icon="mdi-upload-outline"
                        :disabled="avatarFile === null"
                        :loading="avatarUploading"
                        @click="avatarUploadAction"
                      >
                        {{ $t("action.upload") }}
                      </v-btn>
                      <v-btn
                        v-if="userStore.avatarUpdatedAt"
                        color="error"
                        variant="tonal"
                        prepend-icon="mdi-delete-outline"
                        :loading="avatarRemoving"
                        @click="avatarRemoveAction"
                      >
                        {{ $t("action.remove") }}
                      </v-btn>
                    </div>
                  </v-expansion-panel-text>
                </v-expansion-panel>

                <!-- 登录邮箱（独立接口：变更凭据需口令再认证） -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-email-outline"
                    :title="$t('title.emailChange')"
                    :subtitle="$t('profile.emailSubtitle')"
                  />
                  <v-expansion-panel-text>
                    <v-form>
                      <v-row density="compact">
                        <v-col cols="12" sm="6">
                          <v-text-field
                            v-model="email"
                            v-bind="emailProps"
                            :label="$t('model.user.field.email')"
                          />
                        </v-col>
                        <v-col cols="12" sm="6">
                          <v-text-field
                            v-model="emailPassword"
                            v-bind="emailPasswordProps"
                            type="password"
                            autocomplete="current-password"
                            :label="$t('model.user.field.oldPassword')"
                          />
                        </v-col>
                      </v-row>
                    </v-form>
                    <div class="d-flex justify-end pt-3">
                      <v-btn
                        v-request="emailChangeSubmit"
                        :disabled="!emailForm.meta.value.dirty || !emailForm.meta.value.valid"
                        color="primary"
                        prepend-icon="mdi-email-check-outline"
                      >
                        {{ $t("action.update") }}
                      </v-btn>
                    </div>
                  </v-expansion-panel-text>
                </v-expansion-panel>

                <!-- 加入租户：凭邀请码把自己加入其他租户的用户组（跨租户协作） -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-account-plus-outline"
                    :title="$t('title.tenantInvitation')"
                    :subtitle="$t('profile.tenantInvitationSubtitle')"
                  />
                  <v-expansion-panel-text>
                    <v-text-field
                      v-model="invitationCodeInput"
                      :label="$t('model.tenant.field.invitationCode')"
                      :hint="$t('profile.tenantInvitationHint')"
                      persistent-hint
                      clearable
                    />
                    <div class="d-flex justify-end mt-2">
                      <v-btn
                        color="primary"
                        variant="tonal"
                        :disabled="!invitationCodeInput.trim() || redeemingInvitation"
                        :loading="redeemingInvitation"
                        @click="redeemInvitationAction"
                      >
                        {{ $t("action.confirm") }}
                      </v-btn>
                    </div>
                  </v-expansion-panel-text>
                </v-expansion-panel>

                <!-- 访问密钥 -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-key-outline"
                    :title="$t('title.accessKey')"
                    :subtitle="$t('profile.accessKeySubtitle')"
                  />
                  <v-expansion-panel-text>
                    <div class="d-flex justify-end mb-2">
                      <v-btn
                        color="primary"
                        prepend-icon="mdi-plus"
                        @click="openCreateAccessDialogAction"
                      >
                        {{ $t("action.create") }}
                      </v-btn>
                    </div>

                    <!-- 空状态 -->
                    <div v-if="accessKeys.length === 0" class="text-center pa-8">
                      <v-icon size="48" class="mb-3 on-surface-variant">mdi-key-off-outline</v-icon>
                      <div class="text-body-medium on-surface-variant">
                        {{ $t("profile.emptyAccessKeys") }}
                      </div>
                    </div>

                    <!-- 访问密钥列表 -->
                    <template v-else>
                      <template v-for="(key, index) in accessKeys" :key="key.id">
                        <v-divider v-if="index > 0" />
                        <div class="py-4">
                          <div class="d-flex align-center ga-3 flex-wrap">
                            <enabled-switch-cell
                              v-model="key.enabled"
                              :request="(enabled: boolean) => accessKeyEnabled(key.id, enabled)"
                            />
                            <span class="font-mono text-body-medium font-weight-medium">{{
                              key.accessKeyID
                            }}</span>
                            <copy-btn :value="key.accessKeyID" />
                            <v-spacer />
                            <v-btn
                              variant="text"
                              prepend-icon="mdi-shield-edit-outline"
                              @click="openEditScopeDialogAction(key)"
                            >
                              {{ $t("action.edit") }}
                            </v-btn>
                            <v-btn
                              variant="text"
                              color="error"
                              prepend-icon="mdi-delete-outline"
                              @click="openConfirmDialogAction(key)"
                            >
                              {{ $t("action.delete") }}
                            </v-btn>
                          </div>
                          <div
                            v-if="key.description"
                            class="text-body-medium on-surface-variant mt-2"
                          >
                            {{ key.description }}
                          </div>
                          <!-- 生效租户独占一行：密钥只在这些租户内可用（权限上限） -->
                          <div
                            v-if="(key.tenants ?? []).length > 0"
                            class="d-flex flex-wrap ga-2 mt-2"
                          >
                            <v-chip
                              v-for="tenant in key.tenants ?? []"
                              :key="tenant"
                              density="compact"
                              color="primary"
                              prepend-icon="mdi-alpha-n-box-outline"
                            >
                              {{ tenant }}
                            </v-chip>
                          </div>
                          <!-- 可用领域独占一行：决定该密钥能用于哪些对外服务（管理端 Web / 采集端上报） -->
                          <div
                            v-if="(key.domains ?? []).length > 0"
                            class="d-flex flex-wrap ga-2 mt-2"
                          >
                            <v-chip
                              v-for="domain in key.domains ?? []"
                              :key="domain"
                              density="compact"
                              color="primary"
                              prepend-icon="mdi-shield-key-outline"
                            >
                              {{ accessKeyDomainLabel(domain) }}
                            </v-chip>
                          </div>
                          <!-- 时间字段单独成行，与领域标签区分开 -->
                          <div class="d-flex flex-wrap ga-2 mt-2">
                            <v-chip density="compact" prepend-icon="mdi-calendar-outline">
                              {{ $t("model.accessKey.field.createdAt") }}:
                              {{ localeDatetimeFormat(DateTime.fromISO(key.createdAt)) }}
                            </v-chip>
                            <v-chip
                              v-if="key.updatedAt"
                              density="compact"
                              prepend-icon="mdi-calendar-refresh-outline"
                            >
                              {{ $t("model.accessKey.field.updatedAt") }}:
                              {{ localeDatetimeFormat(DateTime.fromISO(key.updatedAt)) }}
                            </v-chip>
                            <v-chip
                              v-if="key.expiredAt !== null"
                              density="compact"
                              prepend-icon="mdi-calendar-clock-outline"
                            >
                              {{ $t("model.accessKey.field.expiredAt") }}:
                              {{ localeDatetimeFormat(DateTime.fromISO(key.expiredAt)) }}
                            </v-chip>
                            <v-chip
                              v-if="key.lastAccessAt !== null"
                              density="compact"
                              prepend-icon="mdi-history"
                            >
                              {{ $t("model.accessKey.field.lastAccessAt") }}:
                              {{ localeDatetimeFormat(DateTime.fromISO(key.lastAccessAt)) }}
                            </v-chip>
                          </div>
                        </div>
                      </template>
                    </template>
                  </v-expansion-panel-text>
                </v-expansion-panel>

                <!-- 页面配置同步 -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-cloud-sync-outline"
                    :title="$t('title.frontendConfigSync')"
                    :subtitle="$t('profile.configSyncSubtitle')"
                  />
                  <v-expansion-panel-text>
                    <v-switch
                      :model-value="configSyncStore.enabled"
                      color="success"
                      :label="$t('model.user.field.frontendConfigSyncEnabled')"
                      :hint="$t('profile.configSyncHint')"
                      persistent-hint
                      @update:model-value="configSyncEnabledChange"
                    />
                  </v-expansion-panel-text>
                </v-expansion-panel>

                <!-- 重置密码 -->
                <v-expansion-panel eager>
                  <expansion-panel-title
                    icon="mdi-lock-reset"
                    :title="$t('title.passwordReset')"
                    :subtitle="$t('profile.passwordSubtitle')"
                  />
                  <v-expansion-panel-text>
                    <v-form>
                      <v-row density="compact">
                        <v-col cols="12">
                          <password-field
                            v-model="oldPassword"
                            v-bind="oldPasswordProps"
                            :label="$t('model.user.field.oldPassword')"
                          />
                        </v-col>
                        <v-col cols="12" sm="6">
                          <password-field
                            v-model="newPassword"
                            v-bind="newPasswordProps"
                            :label="$t('model.user.field.newPassword')"
                          />
                        </v-col>
                        <v-col cols="12" sm="6">
                          <password-field
                            v-model="newPasswordAgain"
                            v-bind="newPasswordAgainProps"
                            :label="$t('model.user.field.newPasswordAgain')"
                          />
                        </v-col>
                      </v-row>
                    </v-form>
                    <div class="d-flex justify-end pt-3">
                      <v-btn
                        v-request="passwordResetSubmit"
                        :disabled="!pwdResetForm.meta.value.dirty || !pwdResetForm.meta.value.valid"
                        color="primary"
                        prepend-icon="mdi-lock-reset"
                      >
                        {{ $t("action.reset") }}
                      </v-btn>
                    </div>
                  </v-expansion-panel-text>
                </v-expansion-panel>
              </v-expansion-panels>
            </div>
          </v-col>
        </v-row>
      </v-container>
      <!-- 页脚：备案信息与构建标识静态贴底，不再跟随视口 -->
      <page-footer class="px-4 px-md-6 pb-4 zk-page-container" />
    </v-main>
  </v-layout>
</template>

<route lang="yaml">
name: Profile
meta:
  title: title.userProfile
  requiresAuth: true
  requiresPerm: false
</route>

<script setup lang="ts">
import { useForm } from "vee-validate";
import {
  resetPasswordSchema,
  selfProfileSchema,
  emailChangeSchema,
  accessKeySchema,
} from "@/schemas/user";
import { useUserStore } from "@/stores/user";
import { useConfigSyncStore } from "@/stores/configSync";
import { getResponse, getSimpleResponse } from "@/apis/base";
import {
  passwordReset,
  profileChange,
  emailChange,
  accessKeyListGet,
  accessKeyCreate,
  accessKeyUpdate,
  accessKeyRemove,
  accessKeyEnabled,
  invitationRedeem,
  avatarUpload,
  avatarRemove,
} from "@/apis/user";
import { AvatarPrepareError, prepareAvatarFile } from "@/utils/avatar";
import i18n, { localeDatetimeFormat } from "@/utils/i18n";
import { vuetifyCfg } from "@/utils/form";
import { useAppStore } from "@/stores/app";
import router from "@/router";
import type { accessKeyOut } from "@/apis/@types/user";
import { DateTime } from "luxon";
import { INVALID_PLACEHOLDER } from "@/utils/base";
import { EnumClass, ensureEnum, enumLabelOf, enumOptionsOf } from "@/utils/enums";

const route = useRoute();
const appStore = useAppStore();
const userStore = useUserStore();
const configSyncStore = useConfigSyncStore();
const createAccessDialogRef = useTemplateRef("createAccessDialogRef");
const editScopeDialogRef = useTemplateRef("editScopeDialogRef");
const confirmDialogRef = useTemplateRef("confirmDialogRef");

const profileForm = useForm({
  validationSchema: selfProfileSchema,
  initialValues: {
    nickleName: userStore.nickleName,
  },
});
// emailForm 只负责登录邮箱变更：变更凭据需口令再认证，故与资料表单分开
const emailForm = useForm({
  validationSchema: emailChangeSchema,
  initialValues: {
    email: userStore.email,
    password: "",
  },
});
const pwdResetForm = useForm({
  validationSchema: resetPasswordSchema,
});
const accessKeyCreateForm = useForm({
  validationSchema: accessKeySchema,
});

const [nickleName, nickleNameProps] = profileForm.defineField("nickleName", vuetifyCfg);
const [email, emailProps] = emailForm.defineField("email", vuetifyCfg);
// emailPassword 是变更登录邮箱时用于再认证的当前口令（必填）
const [emailPassword, emailPasswordProps] = emailForm.defineField("password", vuetifyCfg);
const [oldPassword, oldPasswordProps] = pwdResetForm.defineField("oldPassword", vuetifyCfg);
const [newPassword, newPasswordProps] = pwdResetForm.defineField("newPassword", vuetifyCfg);
const [newPasswordAgain, newPasswordAgainProps] = pwdResetForm.defineField(
  "newPasswordAgain",
  vuetifyCfg,
);
const [enabled, enabledProps] = accessKeyCreateForm.defineField("enabled", vuetifyCfg);
const [description, descriptionProps] = accessKeyCreateForm.defineField("description", vuetifyCfg);
const [domains, domainsProps] = accessKeyCreateForm.defineField("domains", vuetifyCfg);
const [tenants, tenantsProps] = accessKeyCreateForm.defineField("tenants", vuetifyCfg);
const [expiredAt, expiredAtProps] = accessKeyCreateForm.defineField("expiredAt", vuetifyCfg);

// domainOptions 是可用领域的多选项：取值与文案均来自 accessKeyDomain 枚举类，
// 由用户显式勾选，不默认把新密钥直接用于 Web。
const domainOptions = computed(() => enumOptionsOf(EnumClass.accessKeyDomain));

// availableTenants 是可选为生效租户的租户清单：与顶部租户切换器同源（本人成员范围内的可见租户）；
// 后端会再校验存在性与成员关系，超范围的选择会被拒绝。
const availableTenants = ref([] as string[]);

const accessKeys = ref([] as accessKeyOut[]);

// 一次性密钥：创建响应是唯一带明文 secret 的响应，仅在此弹窗展示，不进入列表状态
const secretDialog = ref(false);
const createdAccessKeyID = ref("");
const createdAccessKeySecret = ref("");

onMounted(() => {
  void ensureEnum(EnumClass.accessKeyDomain);
  accessKeyListGetAction();
  availableTenantsGetAction();
});

const goBack = () => {
  router.back();
};

const gotoHome = () => {
  // route.params 的类型不满足 RouteLocationRaw.params
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  router.push({ name: "Home", params: route.params as any });
};

const openConfirmDialogAction = (key: accessKeyOut) => {
  confirmDialogRef.value?.open(key);
};

const openCreateAccessDialogAction = () => {
  // 打开动作里原子复位全部字段：默认启用、不限过期时间、描述与领域留空（领域必须手动选择）；
  // 生效租户默认取当前租户，用户可按成员范围改选，不提供「不限租户」的隐式默认
  const defaults = {
    enabled: true,
    expiredAt: null,
    description: "",
    domains: [],
    tenants: [appStore.tenant],
  };
  accessKeyCreateForm.resetForm({ values: defaults });
  createAccessDialogRef.value?.open(defaults);
};

// accessKeyDomainLabel 把领域取值交给统一枚举注册表翻译；未命中时回退原始取值。
const accessKeyDomainLabel = (domain: string): string =>
  enumLabelOf(EnumClass.accessKeyDomain, domain);

// 可用范围编辑态：editingAccessKey 指向正在编辑的行，editTenants / editDomains 为弹窗内的临时勾选值
const editingAccessKey = ref<accessKeyOut | null>(null);
const editTenants = ref<string[]>([]);
const editDomains = ref<string[]>([]);

const openEditScopeDialogAction = (key: accessKeyOut) => {
  editingAccessKey.value = key;
  editTenants.value = [...(key.tenants ?? [])];
  editDomains.value = [...(key.domains ?? [])];
  editScopeDialogRef.value?.open({});
};

const accessKeyScopeUpdateAction = async (): Promise<void> => {
  const key = editingAccessKey.value;
  if (key === null) {
    return;
  }
  await getResponse<accessKeyOut>(
    accessKeyUpdate(key.id, { domains: editDomains.value, tenants: editTenants.value }),
    async (rsp) => {
      // 就地替换该行（返回体为该密钥最新状态），避免整表刷新
      const index = accessKeys.value.findIndex((item) => item.id === key.id);
      if (index >= 0) {
        accessKeys.value[index] = rsp.data;
      }
      editingAccessKey.value = null;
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

const profileChangeSubmit = profileForm.handleSubmit(async (values) => {
  await getSimpleResponse(
    profileChange({
      // 单行文本提交前去除首尾空白，避免误输入空白导致数据异常
      nickleName: (values.nickleName as string).trim(),
    }),
    async () => {
      appStore.notify({
        text: i18n.global.t("notice.profileUpdated"),
        timeout: 3000,
        color: "success",
      });
      await userStore.load();
      profileForm.resetField("nickleName", { value: values.nickleName });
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

// ---- 头像 ----
// avatarFile 选中的待上传文件；avatarUploading / avatarRemoving 各自独立展示动作进度
const avatarFile = ref<File | null>(null);
const avatarUploading = ref(false);
const avatarRemoving = ref(false);

// avatarUploadAction 上传头像：先在浏览器内居中裁剪压缩，压缩失败或仍超限只做本地提示、不发请求；
// 上传成功后重新加载授权信息，摘要卡与顶部账号菜单随 avatarSrc 一并刷新（两处共用 UserAvatar）。
const avatarUploadAction = async (): Promise<void> => {
  const file = avatarFile.value;
  if (file === null) {
    return;
  }
  let prepared: Blob;
  try {
    prepared = await prepareAvatarFile(file);
  } catch (err: unknown) {
    const reason = err instanceof AvatarPrepareError ? err.reason : "invalid";
    appStore.notify({
      text: i18n.global.t(
        reason === "too-large" ? "notice.avatarTooLarge" : "notice.avatarInvalidImage",
      ),
      timeout: 3000,
      color: "error",
    });
    return;
  }
  avatarUploading.value = true;
  await getSimpleResponse(
    avatarUpload(prepared),
    async () => {
      appStore.notify({
        text: i18n.global.t("notice.avatarUpdated"),
        timeout: 3000,
        color: "success",
      });
      avatarFile.value = null;
      await userStore.load();
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
  avatarUploading.value = false;
};

const avatarRemoveAction = async (): Promise<void> => {
  avatarRemoving.value = true;
  await getSimpleResponse(
    avatarRemove(),
    async () => {
      appStore.notify({
        text: i18n.global.t("notice.avatarRemoved"),
        timeout: 3000,
        color: "success",
      });
      await userStore.load();
    },
    async (rsp) => {
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "error",
      });
    },
  );
  avatarRemoving.value = false;
};

const emailChangeSubmit = emailForm.handleSubmit(async (values) => {
  await getSimpleResponse(
    emailChange({
      email: (values.email as string).trim(),
      password: (values.password as string).trim(),
    }),
    async () => {
      appStore.notify({
        text: i18n.global.t("notice.emailChanged"),
        timeout: 3000,
        color: "success",
      });
      await userStore.load();
      emailForm.resetField("email", { value: values.email });
      // 口令属于一次性再认证材料，成功后立即从表单清除，避免留在页面状态里
      emailForm.resetField("password", { value: "" });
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

const passwordResetSubmit = pwdResetForm.handleSubmit(async (values) => {
  await getSimpleResponse(
    passwordReset({
      oldPassword: values.oldPassword as string,
      newPassword: values.newPassword as string,
    }),
    async () => {
      appStore.notify({
        text: i18n.global.t("notice.passwordReset"),
        timeout: 3000,
        color: "success",
      });
      pwdResetForm.resetForm();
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

const accessKeyListGetAction = async () => {
  await getResponse<accessKeyOut[]>(
    accessKeyListGet(),
    async (rsp) => {
      accessKeys.value = rsp.data;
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

// availableTenantsGetAction 拉取可选为生效租户的租户清单：供创建与编辑弹窗的租户多选使用
const availableTenantsGetAction = async () => {
  availableTenants.value = await userStore.getAvailableTenants();
};

const configSyncEnabledChange = async (enabled: boolean | null): Promise<void> => {
  await configSyncStore.setEnabled(enabled === true);
};

const accessKeyCreateAction = accessKeyCreateForm.handleSubmit(async (values): Promise<void> => {
  await getResponse<accessKeyOut>(
    accessKeyCreate({
      enabled: values.enabled,
      description: values.description,
      domains: (values.domains ?? []) as string[],
      tenants: (values.tenants ?? []) as string[],
      expiredAt: values.expiredAt,
    }),
    async (rsp) => {
      // 明文 secret 只在创建响应里出现一次，先弹窗展示，再刷新列表（列表不带 secret）
      createdAccessKeyID.value = rsp.data.accessKeyID;
      createdAccessKeySecret.value = rsp.data.accessKeySecret ?? "";
      secretDialog.value = true;
      appStore.notify({
        text: rsp.summary,
        timeout: 3000,
        color: "success",
      });
      await accessKeyListGetAction();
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

const accessKeyRemoveAction = async (key: accessKeyOut): Promise<void> => {
  await getSimpleResponse(
    accessKeyRemove(key.id),
    async (rsp) => {
      accessKeys.value = accessKeys.value.filter((item) => item.id !== key.id);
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

// ---- 邀请码兑换 ----
// 兑换成功后立即刷新授权快照：新加入的租户要出现在右上角切换器中，
// 否则用户会以为兑换没生效
const invitationCodeInput = ref("");
const redeemingInvitation = ref(false);

const redeemInvitationAction = async (): Promise<void> => {
  const code = invitationCodeInput.value.trim();
  if (!code) {
    return;
  }
  redeemingInvitation.value = true;
  await getResponse<{ tenant: string; groupName: string }>(
    invitationRedeem(code),
    async (rsp) => {
      invitationCodeInput.value = "";
      await userStore.refreshAuthorization();
      appStore.notify({
        text: i18n.global.t("profile.tenantInvitationRedeemed", {
          tenant: rsp.data.tenant,
          group: rsp.data.groupName,
        }),
        timeout: 5000,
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
  redeemingInvitation.value = false;
};
</script>
