<template>
  <v-skeleton-loader type="article" />
</template>

<route lang="yaml">
name: FeedbackLoop
meta:
  title: title.feedbackLoop
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="feedback-loop-redirect">
// 分组入口 /feedback-loop 重定向到标签识别子页，保留既有书签与外部链接
const router = useRouter();

onMounted(() => {
  void router.replace({ name: "Feedback Loop Tag" });
});
</script>
