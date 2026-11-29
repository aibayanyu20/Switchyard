<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import { EditOutlined, EllipsisOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, useTemplateRef } from 'vue'
import { detectMode, routeExit, routeSentence } from '@/components/onboarding/onboarding'
import PageHeader from '@/components/ui/PageHeader.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useNodesStore } from '@/stores/nodes'
import { deviceTone } from '@/utils/status'

/** 设备详情 header: name (rename in place), status, mode chip, one sentence, 检测连接, ⋯. */
const props = defineProps<{
  device: Device
  activity?: DeviceActivity
  toggling?: boolean
  checking?: boolean
}>()
const emit = defineEmits<{
  rename: [name: string]
  check: []
  edit: []
  toggle: [enabled: boolean]
  remove: []
}>()

const nodesStore = useNodesStore()
const tone = computed(() => deviceTone(props.device, props.activity))
const gateway = computed(() => props.device.access === 'gateway')
const sentence = computed(() => {
  const d = props.device
  const exit = routeExit(d.rules, d.defaultOutbound)
  return routeSentence(detectMode(d.rules, d.defaultOutbound), exit ? nodesStore.label(exit) : '')
})

// rename in place
const renaming = ref(false)
const draft = ref('')
const inputRef = useTemplateRef<{ focus: () => void }>('inputRef')
async function startRename() {
  draft.value = props.device.name
  renaming.value = true
  await nextTick()
  inputRef.value?.focus?.()
}
function commitRename() {
  const v = draft.value.trim()
  renaming.value = false
  if (v && v !== props.device.name && v.length <= 64)
    emit('rename', v)
}

function onMenu(info: { key: string | number }) {
  if (info.key === 'toggle')
    emit('toggle', !props.device.enabled)
  else if (info.key === 'edit')
    emit('edit')
  else if (info.key === 'remove')
    emit('remove')
}
const menu = computed(() => [
  { key: 'toggle', label: props.device.enabled ? '停用设备' : '启用设备' },
  { key: 'edit', label: '编辑' },
  { type: 'divider' as const },
  { key: 'remove', label: '删除设备', danger: true },
])
</script>

<template>
  <div class="sy-dh">
    <PageHeader :title="device.name" :back="{ name: 'devices' }" narrow>
      <template #primary>
        <a-button type="primary" :loading="checking" @click="emit('check')">
          <template #icon>
            <ThunderboltOutlined />
          </template>
          检测连接
        </a-button>
        <a-dropdown :trigger="['click']" placement="bottomRight" :menu="{ items: menu }" @menu-click="onMenu">
          <a-tooltip title="更多操作">
            <a-button aria-label="更多操作" :loading="toggling">
              <template #icon>
                <EllipsisOutlined />
              </template>
            </a-button>
          </a-tooltip>
        </a-dropdown>
      </template>
    </PageHeader>

    <div class="sy-dh-meta">
      <template v-if="renaming">
        <a-input
          ref="inputRef"
          v-model:value="draft"
          class="sy-dh-rename"
          :maxlength="64"
          aria-label="设备名称"
          @press-enter="commitRename"
          @blur="commitRename"
          @keydown.esc="renaming = false"
        />
      </template>
      <a-tooltip v-else title="改名">
        <a-button type="text" size="small" aria-label="改名" @click="startRename">
          <template #icon>
            <EditOutlined />
          </template>
        </a-button>
      </a-tooltip>
      <StatusBadge :tone="tone.tone" :label="tone.label" :pulse="tone.tone === 'ok'" />
      <span class="sy-chip">{{ gateway ? '旁路由' : '代理账号' }}</span>
      <span class="text-body-sm sy-dh-sentence">{{ sentence }}</span>
    </div>
  </div>
</template>

<style scoped>
.sy-dh {
  max-width: 880px;
  margin-inline: auto;
  width: 100%;
}
.sy-dh :deep(.sy-ph) {
  margin-bottom: 8px;
}
.sy-dh-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: 0 0 20px -4px;
}
.sy-dh-rename {
  max-width: 280px;
}
.sy-dh-sentence {
  color: var(--sy-muted);
  overflow-wrap: anywhere;
}
</style>
