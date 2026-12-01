<script setup lang="ts">
import { useTemplateRef } from 'vue'
import RenewForm from './RenewForm.vue'

/** 续期 as a modal (used by 用量 page). v0.18: the form lives in RenewForm; the subscriber drawer renews inline. */
defineProps<{ subscriber: { id: number, name: string, expiresAt: string | null, quotaBytes: number } | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ done: [] }>()
const formRef = useTemplateRef('formRef')

function onDone() {
  open.value = false
  emit('done')
}
</script>

<template>
  <a-modal
    v-model:open="open"
    :title="`续期 · ${subscriber?.name ?? ''}`"
    ok-text="续期"
    :confirm-loading="formRef?.saving"
    :ok-button-props="{ disabled: !formRef?.valid }"
    destroy-on-hidden
    @ok="formRef?.submit()"
  >
    <RenewForm v-if="open" ref="formRef" :key="subscriber?.id ?? 0" :subscriber="subscriber" @done="onDone" />
  </a-modal>
</template>
