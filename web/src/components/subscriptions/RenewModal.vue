<script setup lang="ts">
import type { SubscriberRenewInput } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { subscribersApi } from '@/api'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { gbToBytes } from '@/utils/subscriptions'

/** 续期: extend the expiry, add quota and/or start a new quota period. Resumes a paused user. */
const props = defineProps<{ subscriber: { id: number, name: string, expiresAt: string | null, quotaBytes: number } | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ done: [] }>()
const store = useSubscriptionsStore()

const days = ref<number | null>(30)
const addGb = ref<number | null>(null)
const resetUsage = ref(false)
const saving = ref(false)
watch(open, (v) => {
  if (v) {
    days.value = props.subscriber?.expiresAt ? 30 : null
    addGb.value = null
    resetUsage.value = false
  }
})

const dayOptions = [7, 30, 90, 365].map(d => ({ label: d === 365 ? '1 年' : `${d} 天`, value: d }))
const valid = computed(() => (days.value ?? 0) > 0 || (addGb.value ?? 0) > 0 || resetUsage.value)

async function submit() {
  const s = props.subscriber
  if (!s || !valid.value)
    return
  const body: SubscriberRenewInput = {}
  if (days.value)
    body.days = days.value
  if (addGb.value)
    body.addBytes = gbToBytes(addGb.value)
  if (resetUsage.value)
    body.resetUsage = true
  saving.value = true
  try {
    const r = await subscribersApi.renew(s.id, body)
    store.upsertSubscriber(r)
    feedback.message.success(`已为「${s.name}」续期`)
    open.value = false
    emit('done')
  }
  catch {}
  finally {
    saving.value = false
  }
}
</script>

<template>
  <a-modal v-model:open="open" :title="`续期 · ${subscriber?.name ?? ''}`" ok-text="续期" :confirm-loading="saving" :ok-button-props="{ disabled: !valid }" destroy-on-hidden @ok="submit">
    <a-form layout="vertical" @submit.prevent>
      <a-form-item label="延长有效期" :extra="subscriber?.expiresAt ? '从到期日（已过期则从今天）往后算' : '现在是长期有效；填了就会从今天起算到期日'">
        <div class="flex flex-wrap gap-2 items-center">
          <a-input-number v-model:value="days" :min="0" :max="3650" :precision="0" placeholder="不延长" class="w-[140px]!" addon-after="天" />
          <a-segmented size="small" :value="days ?? 0" :options="dayOptions" @change="(v: unknown) => (days = Number(v))" />
        </div>
      </a-form-item>
      <a-form-item label="增加流量" :extra="subscriber?.quotaBytes ? '加到本期额度上' : '现在不限量，不用加'">
        <a-input-number v-model:value="addGb" :min="0" :max="100000" placeholder="不加" class="w-[140px]!" addon-after="GB" :disabled="!subscriber?.quotaBytes" />
      </a-form-item>
      <a-form-item class="mb-0!">
        <a-checkbox v-model:checked="resetUsage">
          从现在开始新的计费周期（已用流量清零）
        </a-checkbox>
      </a-form-item>
    </a-form>
  </a-modal>
</template>
