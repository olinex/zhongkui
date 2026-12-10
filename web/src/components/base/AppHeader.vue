<template>
  <v-app-bar class="zk-hairline-bottom">
    <template #prepend>
      <!-- logo 用 VAvatar 承载：圆形头像与 32×32 图形等大，不会被容器裁切；
           以原生 button 作根节点保留可点击与键盘可达性，且不影响工具栏高度 -->
      <v-avatar
        tag="button"
        type="button"
        variant="text"
        size="32"
        class="cursor-pointer"
        :title="$t('title.home')"
        :aria-label="$t('title.home')"
        @click="gotoHome"
      >
        <v-img :src="logoSrc" width="32" height="32" contain />
      </v-avatar>
      <v-menu transition="scale-transition">
        <template #activator="{ props }">
          <v-btn
            v-show="userStore.valid"
            v-bind="props"
            variant="text"
            append-icon="mdi-chevron-down"
            @click="refreshAvailableTenant"
          >
            <!-- 租户图标用 primary：与导航标识徽章的「租户」变体同色（归属用 primary，
                 非状态色），提示此处可切换租户 -->
            <template #prepend>
              <v-icon icon="mdi-alpha-n-box-outline" color="primary" />
            </template>
            {{ appStore.tenant }}
          </v-btn>
        </template>
        <v-card class="mx-auto">
          <v-list>
            <!-- 当前租户不出现在切换列表里：与下方语言菜单一致，
                 避免「把自己的当前值当成可选项」 -->
            <v-list-item
              v-for="(tenant, index) in avaliableTenants"
              v-show="tenant !== appStore.tenant"
              :key="index"
              @click="onTenantChange(tenant as string)"
            >
              <v-list-item-title>{{ tenant }}</v-list-item-title>
            </v-list-item>
          </v-list>
        </v-card>
      </v-menu>
    </template>
    <template #append>
      <v-btn
        variant="text"
        icon="mdi-book-open-page-variant-outline"
        :href="docsURL"
        target="_blank"
        rel="noopener"
        :title="$t('action.docs')"
        :aria-label="$t('action.docs')"
      />
      <v-btn
        v-show="aiAssistantAvailable"
        variant="text"
        icon="mdi-robot-outline"
        :title="$t('action.aiAssistant')"
        :aria-label="$t('action.aiAssistant')"
        @click="assistantStore.open()"
      />
      <v-menu transition="scale-transition">
        <template #activator="{ props }">
          <v-btn
            v-bind="props"
            variant="text"
            icon="mdi-translate"
            :title="$t('action.language')"
            :aria-label="$t('action.language')"
          />
        </template>
        <v-card class="mx-auto">
          <v-list>
            <v-list-item
              v-for="item in SUPPORT_LANGUAGES"
              v-show="item.value !== appStore.language"
              :key="item.value"
              @click="asLanguagePath($route, item.value)"
            >
              <v-list-item-title>{{ $t(item.titleKey) }}</v-list-item-title>
            </v-list-item>
          </v-list>
        </v-card>
      </v-menu>
      <v-btn
        v-model="appStore.theme"
        variant="text"
        :icon="appStore.theme === DARK_THEME ? 'mdi-weather-night' : 'mdi-weather-sunny'"
        :title="$t('action.toggleTheme')"
        :aria-label="$t('action.toggleTheme')"
        @click="appStore.toggleTheme"
      />
      <v-btn
        v-show="!userStore.valid && !loginCurrent"
        variant="outlined"
        color="primary"
        @click="gotoSignIn"
      >
        {{ $t("action.signIn") }}
      </v-btn>
      <v-menu>
        <template #activator="{ props }">
          <!-- 账号菜单入口即用户头像：未上传自定义头像时展示 Identicon，
               以原生 button 作根节点保留可点击与键盘可达性 -->
          <user-avatar
            v-show="userStore.valid"
            v-bind="props"
            tag="button"
            type="button"
            :size="32"
            class="cursor-pointer"
            :title="$t('action.accountMenu')"
            :aria-label="$t('action.accountMenu')"
          />
        </template>
        <v-list :lines="false" nav>
          <v-list-item v-show="!profileCurrent" @click="gotoProfile">
            <template #prepend>
              <v-icon icon="mdi-account" />
            </template>
            <v-list-item-title>{{ $t("action.profile") }}</v-list-item-title>
          </v-list-item>
          <v-list-item @click="signOut">
            <template #prepend>
              <v-icon icon="mdi-logout" />
            </template>
            <v-list-item-title>{{ $t("action.signOut") }}</v-list-item-title>
          </v-list-item>
        </v-list>
      </v-menu>
    </template>
  </v-app-bar>
</template>

<script setup lang="ts" name="app-header">
import { DARK_THEME } from "@/stores/local";
import { useAppStore } from "@/stores/app";
import { useAssistantStore } from "@/stores/assistant";
import { useConfigSyncStore } from "@/stores/configSync";
import { FEATURE_AI, useFeaturesStore } from "@/stores/features";
import router from "@/router";
import { useUserStore } from "@/stores/user";
import { SUPPORT_LANGUAGES } from "@/utils/options";
import i18n from "@/utils/i18n";
import { asLanguagePath } from "@/router";
import logoBlack from "@/assets/logo-black.svg";
import logoWhite from "@/assets/logo-white.svg";

const route = useRoute();
const appStore = useAppStore();
const userStore = useUserStore();
const assistantStore = useAssistantStore();
const featuresStore = useFeaturesStore();

// aiAssistantAvailable AI 助手入口的可见性：既要求登录态有效，也要求后端功能开关
// 判定 AI 可用（对话档位与 embedding 档位均已绑定可用模型）。LLM 配置未生效时
// 不展示入口，避免用户点开后只能拿到「AI 功能未启用」的错误。
// 功能开关由路由守卫在每次导航前预取，此处只读缓存，不额外发请求。
const aiAssistantAvailable = computed(() => userStore.valid && featuresStore.isEnable(FEATURE_AI));

// 导航栏 logo 按主题切换：dark 用白色，light 用黑色，保证在对应底色上可辨
const logoSrc = computed(() => (appStore.theme === DARK_THEME ? logoWhite : logoBlack));

const avaliableTenants = ref([] as string[]);

// 文档站默认与前端同源部署在 /docs/，可通过 VITE_DOCS_URL 覆盖
const docsURL = import.meta.env.VITE_DOCS_URL || "/docs/";

const loginCurrent = computed(() => {
  return route.name === "Sign In";
});

const profileCurrent = computed(() => {
  return route.name === "Profile";
});

const refreshAvailableTenant = async () => {
  avaliableTenants.value = await userStore.getAvailableTenants();
};

// onTenantChange 切换租户：asTenant 更新 store 与 localStorage，并通知配置同步。
// 已开启配置同步（syncEnabled）时必须先等待远端保存成功再重载页面：
// 否则 reload 会打断 500ms 防抖的异步 push，服务端仍存旧租户，
// reload 后 configSync 拉回旧配置覆盖本地 localStorage，导致跳回原租户。
const onTenantChange = async (tenant: string): Promise<void> => {
  appStore.asTenant(tenant);
  // 先把选择同步到服务端，再刷新：服务端值是下次登录的落地依据，
  // 放在 reload 之前可避免请求被页面卸载打断
  await userStore.persistCurrentTenant(tenant);
  const configSync = useConfigSyncStore();
  if (configSync.enabled) {
    await configSync.push();
  }
  window.location.reload();
};

const gotoHome = () => {
  // 显式携带当前语言参数，避免透传 route.params 中与目标路由无关的
  // 多余参数（如流量页的 type）被 vue-router 丢弃并产生告警
  router.push({ name: "Home", params: { language: route.params.language } });
};

const gotoProfile = () => {
  // 同上：仅携带语言参数，避免多余参数（如流量页的 type）触发丢弃告警
  router.push({ name: "Profile", params: { language: route.params.language } });
};

const gotoSignIn = () => {
  // 显式携带当前语言参数，避免透传 route.params 中与目标路由无关的
  // 多余参数（如流量页的 type）被 vue-router 丢弃并产生告警
  router.push({ name: "Sign In", params: { language: appStore.language } });
};

const signOut = async () => {
  try {
    // 等待服务端清除 HttpOnly Cookie，再离开当前页面：
    // 否则登录页守卫会带着旧 Cookie 重新加载会话，误判为仍处于登录状态。
    await userStore.signOut();
  } finally {
    useConfigSyncStore().reset();
    // 无论状态清理是否异常，退出后都必须离开当前页面
    gotoSignIn();
  }
  appStore.notify({
    text: i18n.global.t("notice.goodBye"),
    timeout: 3000,
    color: "success",
  });
};
</script>
