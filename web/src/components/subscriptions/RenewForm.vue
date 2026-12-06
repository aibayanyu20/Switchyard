<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { subscribersApi } from '@/api'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { renewFormState, renewInput, renewValid } from '@/utils/subscriberForm'

/**
 * v0.18 续期 form: extend the expiry, add quota and/or start a new quota period (resumes a paused
 * user). No buttons: RenewModal / SubscriberDrawer call the exposed submit().
 */
const props = defineProps<{ subscriber: { id: number, name: string, expiresAt: string | null, quotaBytes: number } | null }>()
const emit = defineEmits<{ done: [] }>()
const store = useSubscriptionsStore()

const form = reactive(renewFormState(props.subscriber))
const saving = ref(false)
watch(() => props.subscriber?.id, () => Object.assign(form, renewFormState(props.subscriber)))

const dayOptions = [7, 30, 90, 365].map(d => ({ label: d === 365 ? '1 年' : `${d} 天`, value: d }))
const valid = computed(() => renewValid(form))

/** renews; resolves true on success */
async function submit(): Promise<boolean> {
  const s = props.subscriber
  if (!s || !valid.value || saving.value)
    return false
  saving.value = true
  try {
    store.upsertSubscriber(await subscribersApi.renew(s.id, renewInput(form)))
    feedback.message.success(`已为「${s.name}」续期`)
    emit('done')
    return true
  }
  catch {
    return false
  }
  finally {
    saving.value = false
  }
}

defineExpose({ submit, saving, valid })
</script>

<template>
  <a-form layout="vertical" @submit.prevent="submit">
    <a-form-item label="延长有效期" :extra="subscriber?.expiresAt ? '从到期日（已过期则从今天）往后算' : '现在是长期有效；填了就会从今天起算到期日'">
      <div class="flex flex-wrap gap-2 items-center">
        <a-space-compact class="w-[160px]">
          <a-input-number v-model:value="form.days" :min="0" :max="3650" :precision="0" placeholder="不延长" class="flex-1 min-w-0" />
          <a-space-addon>天</a-space-addon>
        </a-space-compact>
        <a-segmented size="small" :value="form.days ?? 0" :options="dayOptions" @change="(v: unknown) => (form.days = Number(v))" />
      </div>
    </a-form-item>
    <a-form-item label="增加流量" :extra="subscriber?.quotaBytes ? '加到本期额度上' : '现在不限量，不用加'">
      <a-space-compact class="w-[160px]">
        <a-input-number v-model:value="form.addGb" :min="0" :max="100000" placeholder="不加" class="flex-1 min-w-0" :disabled="!subscriber?.quotaBytes" />
        <a-space-addon :disabled="!subscriber?.quotaBytes">
          GB
        </a-space-addon>
      </a-space-compact>
    </a-form-item>
    <a-form-item class="mb-0!">
      <a-checkbox v-model:checked="form.resetUsage">
        从现在开始新的计费周期（已用流量清零）
      </a-checkbox>
    </a-form-item>
  </a-form>
</template>
