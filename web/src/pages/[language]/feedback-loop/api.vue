<template>
  <main-layout current-nav="feedbackLoop">
    <template #body>
      <domain-dashboard domain-key="api" />
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Feedback Loop Api
meta:
  title: title.feedbackLoopApi
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="feedback-loop-api"></script>
