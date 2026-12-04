<script setup lang="ts">
import type { RequestLogSettings } from '@/api'
import { storeToRefs } from 'pinia'
import { computed, ref, watch } from 'vue'
import { requestsApi } from '@/api'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useAction } from '@/composables/useAsync'
import { useDevicesStore } from '@/stores/devices'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'

/** v0.25: whose requests are recorded (off by default, per device). */
const props = defineProps<{
  settings: RequestLogSettings
  /** how many waiting decisions these settings would drop */
  losing: (s: RequestLogSettings) => number
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [settings: RequestLogSettings] }>()

const devicesStore = useDevicesStore()
const { devices } = storeToRefs(devicesStore)
const status = useStatusStore()
const ids = ref<number[]>([])
const unknown = ref(false)
const gateway = computed(() => !!status.status?.gateway?.enabled || props.settings.unknown)

watch(open, (v) => {
  if (!v)
    return
  void devicesStore.ensure()
  ids.value = [...props.settings.deviceIds]
  unknown.value = props.settings.unknown
}, { immediate: true })

const all = computed(() => devices.value.length > 0 && devices.value.every(d => ids.value.includes(d.id)))
function toggleAll() {
  ids.value = all.value ? [] : devices.value.map(d => d.id)
}

const next = (enabled: boolean): RequestLogSettings => ({ enabled, deviceIds: ids.value, unknown: unknown.value })
const save = useAction(async (enabled: boolean) => {
  const { settings } = await requestsApi.saveSettings(next(enabled))
  feedback.message.success(enabled ? '已开始记录' : '已关闭，记录已删除')
  open.value = false
  emit('saved', settings)
})
async function submit() {
  const n = props.losing(next(true))
  if (n && !await feedback.confirm({ title: `放弃 ${n} 处还没生效的选择？`, content: '有设备不再记录，它们的请求和还没生效的选择会一起删除。', okText: '放弃并保存', danger: true }))
    return
  await save.exec(true)
}
async function turnOff() {
  const n = props.losing(next(false))
  if (await feedback.confirm({ title: '关闭记录？', content: `已经记录的请求会全部删除，${n ? `${n} 处还没生效的选择也会放弃，` : ''}忽略的网站和已经生效的规则保留。`, okText: '关闭并删除', danger: true }))
    await save.exec(false)
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" title="记录哪些设备的请求" :width="560">
    <div class="sy-rqs">
      <div class="sy-rqs-note text-body-sm">
        只记录没有规则、被拦截或连接失败的网站：域名或 IP、设备、次数和时间。看不到网页内容和完整网址。7 天没再出现就自动删除，也不会进备份。
      </div>
      <div class="flex items-center justify-between">
        <span class="font-500">设备</span>
        <a-button type="link" size="small" class="px-0!" @click="toggleAll">
          {{ all ? '全不选' : '全选' }}
        </a-button>
      </div>
      <a-checkbox-group v-model:value="ids" class="sy-rqs-list">
        <a-checkbox v-for="d in devices" :key="d.id" :value="d.id">
          {{ d.name }}
        </a-checkbox>
      </a-checkbox-group>
      <div v-if="!devices.length" class="text-body-sm text-sy-muted">
        还没有设备。
      </div>
      <a-checkbox v-if="gateway" v-model:checked="unknown">
        其他设备（走旁路由但没有添加的）
      </a-checkbox>
      <div class="text-caption text-sy-muted">
        只包括流量经过这台机器的设备。订阅用户直接连接你的服务器，这里看不到。
      </div>
    </div>
    <template #footer>
      <a-button v-if="settings.enabled" danger :disabled="save.pending.value" @click="turnOff">
        关闭记录
      </a-button>
      <a-button @click="open = false">
        取消
      </a-button>
      <a-button type="primary" :loading="save.pending.value" :disabled="!ids.length && !unknown" @click="submit">
        {{ settings.enabled ? '保存' : '开始记录' }}
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-rqs { display: grid; gap: 12px; }
.sy-rqs-note { padding: 10px 12px; border-radius: var(--sy-radius-md); background: var(--sy-sunken); }
.sy-rqs-list { display: grid; gap: 8px; max-height: 40vh; overflow-y: auto; }
</style>
