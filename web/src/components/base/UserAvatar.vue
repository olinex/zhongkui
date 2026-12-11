<template>
  <!-- 用户头像基线：优先自定义头像，其次按 unionID 本地生成的 Identicon，
       最后回退通用账号图标。根节点不自写样式、attrs 透传，
       便于顶栏以 tag="button" 承载点击语义（见 AGENTS.md「组件复用」）。 -->
  <v-avatar :size="size" color="primary" variant="tonal">
    <v-img v-if="src" :src="src" cover />
    <v-icon v-else icon="mdi-account" />
  </v-avatar>
</template>

<script setup lang="ts" name="user-avatar">
import { useUserStore } from "@/stores/user";
import { identiconDataURL } from "@/utils/avatar";

withDefaults(
  defineProps<{
    /** 头像边长（px） */
    size?: number;
  }>(),
  { size: 32 },
);

const userStore = useUserStore();

// src 取值顺序：自定义头像 → unionID 生成的 Identicon → 空串（模板回退账号图标）
const src = computed(() => userStore.avatarSrc || identiconDataURL(userStore.unionID));
</script>
