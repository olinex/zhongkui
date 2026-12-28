<template>
  <central-layout>
    <template #prepend>
      <app-header />
    </template>
    <template #body>
      <!-- 功能不可用说明页：由路由守卫在进入已关闭功能的页面时统一重定向至此。
           说明文案（不可用原因）与开通入口都取自单一数据来源：原因由后端按语言下发
           （features 接口的 reason），开通入口由侧边栏导航声明的 activationRoute 解析，
           本页不自行声明任何功能说明或权限字面量。 -->
      <v-empty-state
        v-if="featureKey"
        icon="mdi-lock-outline"
        color="warning"
        :title="title"
        :text="text"
      >
        <template #actions>
          <!-- 功能状态拉取失败时状态未知，既不能断言不可用也不引导开通，只提供重试；
               与开通按钮互斥，避免在未知状态下把用户引向开通入口 -->
          <v-btn
            v-if="featuresStore.loadFailed"
            color="primary"
            variant="flat"
            :loading="retrying"
            @click="retryLoad"
          >
            {{ $t("action.retry") }}
          </v-btn>
          <v-btn v-else-if="activation" color="primary" variant="flat" :to="activationTo">
            {{ $t("page.featureUnavailable.activate", { page: $t(activation.title) }) }}
          </v-btn>
          <v-btn variant="text" @click="goBackPrevious">
            {{ $t("action.backPrevious") }}
          </v-btn>
          <v-btn variant="text" :to="{ name: 'Home', params: { language: appStore.language } }">
            {{ $t("action.backHome") }}
          </v-btn>
        </template>
      </v-empty-state>
      <!-- 功能有开通入口但当前用户无开通权限：提示联系管理员，不引导其前往无权访问的页面 -->
      <p v-if="needsAdmin" class="text-body-medium on-surface-variant text-center mt-4">
        {{ $t("page.featureUnavailable.contactAdmin") }}
      </p>
    </template>
  </central-layout>
</template>

<route lang="yaml">
name: Feature Unavailable
meta:
  title: title.featureUnavailable
  requiresAuth: true
  requiresPerm: false
</route>

<script setup lang="ts" name="feature-unavailable">
import { featureGroupOf, navChildAllowed, navChildByRoute } from "@/navigation";
import type { NavPerm } from "@/navigation";
import router from "@/router";
import { useAppStore } from "@/stores/app";
import { useFeaturesStore } from "@/stores/features";
import { useUserStore } from "@/stores/user";
import i18n from "@/utils/i18n";

const route = useRoute();
const appStore = useAppStore();
const userStore = useUserStore();
const featuresStore = useFeaturesStore();

// featureKey 功能键：由路由守卫重定向时写入 query；缺失时不渲染空态，由 onBeforeMount 回首页
const featureKey = computed(() => String(route.query.feature ?? ""));

// group 功能展示名与开通入口取侧边栏导航的同一份声明（navigationGroups），
// 使侧边栏与说明页对同一功能只有一处标题/权限声明
const group = computed(() => featureGroupOf(featureKey.value));

// featureName 功能展示名：导航分组标题即为该功能的展示名
const featureName = computed(() => (group.value ? i18n.global.t(group.value.title) : ""));

// title 说明页标题：功能展示名取自导航声明；该功能未登记分组时展示名缺失，
// 标题退化为不带功能名的通用句式，页面正文仍由 hint 给出通用提示
const title = computed(() =>
  i18n.global.t("page.featureUnavailable.title", { feature: featureName.value }),
);

// reason 不可用原因：后端按请求语言下发（如「档位未绑定模型」），未提供时回退通用提示
const reason = computed(() => featuresStore.reasonOf(featureKey.value));

// text 说明文案：功能开关拉取失败时状态未知（loadFailed），既不能断言该功能不可用，
// 也不能复用后端下发的原因（此时原因为空），改用「暂时无法获取功能状态」提示用户重试
const text = computed(() =>
  featuresStore.loadFailed
    ? i18n.global.t("page.featureUnavailable.loadFailed")
    : reason.value || i18n.global.t("page.featureUnavailable.hint"),
);

// activation 开通入口：功能声明的开通页面须在当前用户与当前租户下可访问时才引导，
// 否则不展示入口（由 needsAdmin 分支提示联系管理员）。判定与侧边栏、路由守卫同源，
// 避免把普通租户引导到平台级入口（如 AI 开通入口是 systemOnly 的 LLM 配置页）。
const activation = computed(() => {
  const routeName = group.value?.activationRoute;
  if (!routeName) {
    return undefined;
  }
  const child = navChildByRoute(routeName);
  const can = (perm: NavPerm) => userStore.can(perm.obj, perm.act);
  if (!child || !navChildAllowed(child, can, appStore.tenant)) {
    return undefined;
  }
  return child;
});

// needsAdmin 功能有页面级开通入口但当前用户无权开通：须由管理员开通。
// 功能状态未知时不提示联系管理员，避免把「取不到状态」误说成「缺少开通权限」
const needsAdmin = computed(
  () => !featuresStore.loadFailed && !!group.value?.activationRoute && !activation.value,
);

// retrying 重试请求是否在途：重试按钮据此展示加载态，防止重复点击
const retrying = ref(false);

// retryLoad 重新拉取功能开关并重新判定：功能已可用时回首页（原功能页可由导航入口进入），
// 仍不可用则留在本页展示后端下发的原因；再次失败则停留，loadFailed 为 true 时继续提供重试
const retryLoad = async () => {
  retrying.value = true;
  try {
    await featuresStore.load(true);
  } finally {
    retrying.value = false;
  }
  if (featuresStore.isEnable(featureKey.value)) {
    void router.replace({ name: "Home", params: { language: appStore.language } });
  }
};

// activationTo 开通入口的路由目标：合并共享的语言段参数与入口自身参数
const activationTo = computed(() => ({
  // 开通入口路由名由导航声明动态解析，类型不满足 RouteLocationRaw 的具名路由字面量联合
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  name: activation.value?.routeName as any,
  params: { language: appStore.language, ...activation.value?.params },
}));

// goBackPrevious 返回上一级：回到进入本页前所处的页面（守卫以 push 重定向至此，
// 故该历史记录即用户点击功能入口时所在的页面）。
// 直接用 URL 打开本页时无历史可回退，此时退化为回到首页，
// 避免按钮点击后无响应或把用户带出应用。
const goBackPrevious = () => {
  const state = window.history.state as { back?: string | null } | null;
  if (state?.back) {
    router.back();
    return;
  }
  router.push({ name: "Home", params: { language: appStore.language } });
};

// 缺少 feature 参数时本页没有可解释的功能对象（直接收藏或手输地址访问即属此类）：
// 不渲染空态，直接回首页，守卫重定向进入本页时总会带上该参数
onBeforeMount(() => {
  if (featureKey.value) {
    return;
  }
  void router.replace({ name: "Home", params: { language: appStore.language } });
});
</script>
