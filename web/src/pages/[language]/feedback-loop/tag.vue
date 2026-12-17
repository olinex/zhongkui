<template>
  <main-layout current-nav="feedbackLoop">
    <template #body>
      <domain-dashboard domain-key="tag" />
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Feedback Loop Tag
meta:
  title: title.feedbackLoopTag
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="feedback-loop-tag"></script>
