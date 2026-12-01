<script setup lang="ts">
import type { HostTrafficStatus } from '@/api/types'
import type { QuotaFormValue } from '@/utils/traffic'
import { computed, ref, watch } from 'vue'
import { trafficApi } from '@/api'
import TrafficQuotaForm from '@/components/traffic/TrafficQuotaForm.vue'
import { feedback } from '@/utils/feedback'
import { quotaFormOf, quotaFormProblem } from '@/utils/traffic'

/**
 * v0.16 本机流量设置: which network card to count, and this host's monthly quota (same form as
 * the servers'). Saves through PUT /api/traffic/host/settings; the server re-checks the alert.
 */
const props = defineProps<{ status?: HostTrafficStatus | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [] }>()

const iface = ref('')
const form = ref<QuotaFormValue>(quotaFormOf(null))
const saving = ref(false)
const loadError = ref('')

function fill(s: HostTrafficStatus['settings'] | null | undefined) {
  iface.value = s?.iface ?? ''
  form.value = quotaFormOf(s)
}

watch(open, async (o) => {
  if (!o)
    return
  loadError.value = ''
  fill(props.status?.settings)
  try {
    fill(await trafficApi.hostSettings())
  }
  catch {
    if (!props.status)
      loadError.value = '读取设置失败，可能是服务端版本较旧'
  }
}, { immediate: true })

const autoLabel = computed(() => {
  const cur = props.status?.ifaceAuto ? props.status.iface : ''
  return cur ? `自动（当前 ${cur}）` : '自动选择'
})
const ifaceOptions = computed(() => [
  { value: '', label: autoLabel.value },
  ...(props.status?.interfaces ?? []).map(n => ({ value: n, label: n })),
])
const problem = computed(() => quotaFormProblem(form.value))

async function save() {
  if (problem.value)
    return
  saving.value = true
  try {
    await trafficApi.saveHostSettings({
      iface: iface.value,
      quotaGb: form.value.quotaGb,
      trafficMode: form.value.trafficMode,
      warnPercents: form.value.warnPercents,
      resetDay: form.value.resetDay,
    })
    feedback.message.success('已保存')
    open.value = false
    emit('saved')
  }
  catch {}
  finally {
    saving.value = false
  }
}
</script>

<template>
  <a-modal
    v-model:open="open"
    title="本机流量设置"
    ok-text="保存"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !!problem }"
    destroy-on-hidden
    :width="560"
    @ok="save"
  >
    <div class="grid gap-4">
      <div class="text-body-sm text-sy-muted">
        统计这台 Switchyard 主机网卡的总流量。云服务器按月限流量时，填上套餐额度，快用完会提醒你。
      </div>
      <a-alert v-if="loadError" type="warning" show-icon :title="loadError" />
      <div class="grid gap-1.5">
        <label class="text-body font-500" for="sy-htd-iface">统计哪块网卡</label>
        <a-select id="sy-htd-iface" v-model:value="iface" :options="ifaceOptions" class="w-full max-w-[280px]" />
        <div class="text-caption text-sy-muted">
          一般选自动（默认路由所在的网卡）。旁路由的局域网流量进出都经过这块网卡，所以入站和出站都包含代理流量。
        </div>
      </div>
      <TrafficQuotaForm v-model="form" />
    </div>
  </a-modal>
</template>
