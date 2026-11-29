<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { relayStatusMeta } from '@/utils/relay'
import { hasRelayRole } from '@/utils/servers'

/** "经由中转机" picker: value 0 = 不经过中转 (or no choice when `noneLabel` is ''). */
const props = withDefaults(defineProps<{
  noneLabel?: string
  placeholder?: string
  size?: 'small' | 'middle' | 'large'
}>(), { noneLabel: '不经过中转（直接连接）', placeholder: '选择中转机', size: 'middle' })
const model = defineModel<number | undefined>('value')

const relays = useRelaysStore()
onMounted(() => { void relays.ensure() })

const options = computed(() => [
  ...(props.noneLabel ? [{ label: props.noneLabel, value: 0, status: '', enabled: true }] : []),
  // v0.9: exit-only servers (no relay role) cannot chain nodes
  ...relays.relays.filter(hasRelayRole).map(r => ({ label: r.name, value: r.id, status: r.status, enabled: r.enabled })),
])
</script>

<template>
  <a-select v-model:value="model" :options="options" :placeholder="placeholder" :size="size" :loading="relays.loading" popup-match-select-width>
    <template #optionRender="{ option }">
      <div class="flex items-center justify-between gap-3">
        <span class="truncate" :class="{ 'color-ant-text-tertiary': !option.data?.enabled }">{{ option.label }}</span>
        <a-tag v-if="option.data?.status" :color="relayStatusMeta(option.data.status).color" :bordered="false" class="m-0! text-caption px-1.5!">
          {{ option.data.enabled ? relayStatusMeta(option.data.status).label : '已停用' }}
        </a-tag>
      </div>
    </template>
    <template #notFoundContent>
      <div class="py-2 text-center text-body-sm color-ant-text-tertiary">
        还没有中转机，
        <router-link :to="{ name: 'servers' }">
          去添加
        </router-link>
      </div>
    </template>
  </a-select>
</template>
