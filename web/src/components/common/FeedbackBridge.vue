<script setup lang="ts">
import { App } from 'antdv-next'
import { setFeedback } from '@/utils/feedback'

// Hands the themed message/notification instances to non-component code.
setFeedback(App.useApp())
</script>

<template>
  <span hidden />
</template>
