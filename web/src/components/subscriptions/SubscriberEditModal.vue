<script setup lang="ts">
import type { Subscriber } from '@/api/types'
import { useTemplateRef } from 'vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import SubscriberEditForm from './SubscriberEditForm.vue'

/**
 * 添加 / 编辑订阅用户 as a modal (used for 「添加订阅用户」). v0.18: the form lives in
 * SubscriberEditForm; the subscriber drawer edits inline with the same form.
 */
defineProps<{ subscriber: Subscriber | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [s: Subscriber, created: boolean] }>()
const formRef = useTemplateRef('formRef')

function onSaved(s: Subscriber, created: boolean) {
  emit('saved', s, created)
  open.value = false
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="subscriber ? `编辑 · ${subscriber.name}` : '添加订阅用户'" :width="620" top>
    <SubscriberEditForm v-if="open" ref="formRef" :key="subscriber?.id ?? 'new'" :subscriber="subscriber" @saved="onSaved" />
    <template #footer>
      <a-button @click="open = false">
        取消
      </a-button>
      <a-button type="primary" :loading="formRef?.saving" @click="formRef?.submit()">
        {{ subscriber ? '保存' : '添加' }}
      </a-button>
    </template>
  </ResponsiveDialog>
</template>
