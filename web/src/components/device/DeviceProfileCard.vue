<script setup lang="ts">
import type { Device } from '@/api/types'
import { computed, onMounted } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { profileDeviceHint } from '@/utils/deviceProfile'

/** v0.20: pick the 规则方案 checked after the device's own rules (the same ones subscribers use). */
const props = defineProps<{ device: Device, saving: boolean }>()
const emit = defineEmits<{ change: [id: number] }>()

const subs = useSubscriptionsStore()
const nodesStore = useNodesStore()
onMounted(() => void subs.ensureProfiles())

const profile = computed(() => subs.profiles.find(p => p.id === props.device.ruleProfileId))
const options = computed(() => [
  { label: '不用规则方案', value: 0 },
  ...subs.profiles.map(p => ({ label: `${p.name}（${(p.rules ?? []).filter(r => r.enabled).length} 条规则）`, value: p.id })),
])
const hint = computed(() => (profile.value ? profileDeviceHint(profile.value, props.device.defaultOutbound, r => nodesStore.label(r)) : ''))
</script>

<template>
  <SectionCard title="规则方案" description="选一份写好的规则，排在这台设备自己的规则后面。订阅用户也能用同一份">
    <div class="sy-row flex-wrap gap-3">
      <a-select
        :value="device.ruleProfileId ?? 0"
        :options="options"
        :loading="saving || !subs.loaded.profiles"
        :disabled="saving || !subs.loaded.profiles"
        class="w-full max-w-[360px]"
        aria-label="规则方案"
        @change="(v: unknown) => emit('change', Number(v))"
      />
      <RouterLink v-if="profile" :to="{ name: 'rule-profile', params: { id: profile.id } }" class="text-body-sm">
        编辑方案
      </RouterLink>
      <RouterLink v-else :to="{ name: 'rules', query: { tab: 'profiles' } }" class="text-body-sm">
        管理规则方案
      </RouterLink>
    </div>
    <a-alert v-if="hint" type="warning" show-icon class="mt-3" :title="hint" />
  </SectionCard>
</template>
