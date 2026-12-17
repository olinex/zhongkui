<template>
  <main-layout current-nav="feedbackLoop">
    <template #body>
      <domain-dashboard domain-key="risk" />
    </template>
  </main-layout>
</template>

<route lang="yaml">
name: Feedback Loop Risk
meta:
  title: title.feedbackLoopRisk
  requiresAuth: true
  requiresPerm: true
</route>

<script setup lang="ts" name="feedback-loop-risk"></script>
