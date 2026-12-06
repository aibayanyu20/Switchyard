<script setup lang="ts">
import type { Device } from '@/api/types'
import { CopyOutlined, EditOutlined, RollbackOutlined, SyncOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref } from 'vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { isPrivate, privateCaption, profileDeviceHint, profileSelectOptions, sourceName, switchAwayConfirm } from '@/utils/deviceProfile'
import { confirm } from '@/utils/feedback'

/**
 * v0.20: pick the 规则方案 checked after the device's own rules (the same ones subscribers use).
 * v0.32: 「复制一份给这台设备单独改」 makes a private copy (设备专用) the device uses instead; then
 * 编辑 / 重新从「X」复制 / 改回共享的「X」. Switching away from a copy deletes it (confirmed here).
 */
const props = defineProps<{
  device: Device
  saving: boolean
  /** which private-copy action runs (copy / recopy / revert) */
  busy?: 'copy' | 'recopy' | 'revert' | null
}>()
const emit = defineEmits<{
  /** drop = the device's private copy is deleted (the user confirmed) */
  change: [id: number, drop: boolean]
  copy: []
  recopy: []
  revert: []
}>()

const subs = useSubscriptionsStore()
const nodesStore = useNodesStore()
const devicesStore = useDevicesStore()
onMounted(() => {
  void subs.ensureProfiles()
  if (!subs.loaded.subscribers)
    void subs.loadSubscribers().catch(() => {})
  void devicesStore.ensure()
})

const profile = computed(() => subs.profiles.find(p => p.id === props.device.ruleProfileId))
const priv = computed(() => !!profile.value && isPrivate(profile.value))
const options = computed(() => profileSelectOptions(subs.sharedProfiles, priv.value ? profile.value : null))
const hint = computed(() => (profile.value ? profileDeviceHint(profile.value, props.device.defaultOutbound, r => nodesStore.label(r)) : ''))
const working = computed(() => props.saving || !!props.busy)

/** shared profile: who else a change of it reaches (this device included) */
const reach = computed(() => {
  const id = profile.value?.id
  if (id === undefined || priv.value)
    return null
  const devices = devicesStore.devices.filter(d => d.ruleProfileId === id).length || 1
  const users = subs.subscribers.filter(s => s.ruleProfileId === id).length
  return { devices, users }
})

const source = computed(() => (profile.value ? sourceName(profile.value) : ''))
const sourceGone = computed(() => priv.value && profile.value?.copiedFromId == null)
const caption = computed(() => (priv.value && profile.value ? privateCaption(profile.value) : ''))

/** bumped to re-render the select with the saved value after a cancelled confirm */
const selectKey = ref(0)
async function onSelect(v: unknown) {
  const id = Number(v)
  const cur = props.device.ruleProfileId ?? 0
  if (id === cur)
    return
  if (priv.value && profile.value) {
    const target = id ? subs.profileName(id) : null
    const ok = await confirm({ ...switchAwayConfirm(profile.value.name, target), danger: true })
    if (!ok) {
      selectKey.value++
      return
    }
    emit('change', id, true)
    return
  }
  emit('change', id, false)
}

async function onRecopy() {
  const ok = await confirm({
    title: `用「${source.value}」现在的内容覆盖专用方案？`,
    content: '你在专用方案里做的修改会丢失，不能撤销。',
    okText: '覆盖',
    danger: true,
  })
  if (ok)
    emit('recopy')
}
async function onRevert() {
  const ok = await confirm({
    title: `改回共享的「${source.value}」？`,
    content: `专用方案「${profile.value?.name ?? ''}」会被删除，不能恢复。`,
    okText: '改回并删除',
    danger: true,
  })
  if (ok)
    emit('revert')
}
</script>

<template>
  <SectionCard
    title="规则方案"
    :description="priv ? '这台设备专用的一份规则，排在它自己的规则后面。改它不影响别的设备和订阅用户' : '选一份写好的规则，排在这台设备自己的规则后面。订阅用户也能用同一份'"
  >
    <template v-if="priv" #extra>
      <span class="sy-chip sy-chip-accent">设备专用</span>
    </template>

    <!-- v0.32 设备专用 -->
    <div v-if="priv && profile" class="sy-dpc-own">
      <div class="sy-dpc-name">
        <span class="font-500">{{ profile.name }}</span>
      </div>
      <div class="text-caption text-sy-muted">
        {{ caption }} · 改动只影响这台设备
      </div>
      <div class="sy-dpc-actions">
        <RouterLink :to="{ name: 'rule-profile', params: { id: profile.id } }">
          <a-button type="primary" :disabled="working">
            <template #icon>
              <EditOutlined />
            </template>
            编辑
          </a-button>
        </RouterLink>
        <a-tooltip :title="sourceGone ? `原方案「${source}」已经删除` : undefined">
          <span>
            <a-button :disabled="working || sourceGone" :loading="busy === 'recopy'" @click="onRecopy">
              <template #icon>
                <SyncOutlined />
              </template>
              重新从「{{ source }}」复制
            </a-button>
          </span>
        </a-tooltip>
        <a-tooltip :title="sourceGone ? `原方案「${source}」已经删除` : undefined">
          <span>
            <a-button :disabled="working || sourceGone" :loading="busy === 'revert'" @click="onRevert">
              <template #icon>
                <RollbackOutlined />
              </template>
              改回共享的「{{ source }}」
            </a-button>
          </span>
        </a-tooltip>
      </div>
      <div v-if="sourceGone" class="text-caption text-sy-faint">
        原方案「{{ source }}」已经删除，专用方案照常使用，只是不能再重新复制或改回。
      </div>
    </div>

    <div class="sy-row flex-wrap gap-3" :class="{ 'mt-4': priv }">
      <span v-if="priv" class="text-body-sm text-sy-muted">换成别的方案</span>
      <a-select
        :key="selectKey"
        :value="device.ruleProfileId ?? 0"
        :options="options"
        :loading="saving || !subs.loaded.profiles"
        :disabled="working || !subs.loaded.profiles"
        class="w-full max-w-[360px]"
        aria-label="规则方案"
        @change="onSelect"
      />
      <template v-if="!priv">
        <RouterLink v-if="profile" :to="{ name: 'rule-profile', params: { id: profile.id } }" class="text-body-sm">
          编辑方案
        </RouterLink>
        <RouterLink v-else :to="{ name: 'rules', query: { tab: 'profiles' } }" class="text-body-sm">
          管理规则方案
        </RouterLink>
      </template>
    </div>

    <!-- shared profile: copy it for this device -->
    <div v-if="profile && !priv" class="sy-dpc-copy">
      <div v-if="reach" class="text-body-sm text-sy-muted">
        改这个方案会影响所有用它的设备（{{ reach.devices }} 台）和订阅用户（{{ reach.users }} 个）
      </div>
      <div class="sy-dpc-copy-row">
        <a-button :loading="busy === 'copy'" :disabled="working" @click="emit('copy')">
          <template #icon>
            <CopyOutlined />
          </template>
          复制一份给这台设备单独改
        </a-button>
        <span class="text-caption text-sy-faint">
          复制后这台设备用自己的一份，出口、分组都能单独改，不影响别人；以后「{{ profile.name }}」的改动不会再同步过来
        </span>
      </div>
    </div>

    <a-alert v-if="hint" type="warning" show-icon class="mt-3" :title="hint" />
    <div class="text-caption text-sy-faint mt-3">
      规则方案只管哪些网站走哪个出口。这台设备怎么接入（代理账号或旁路由地址）在「接入」里，每台设备各自设置，不受方案影响。
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-dpc-own {
  display: grid;
  gap: 6px;
  padding: 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-dpc-name { overflow-wrap: anywhere; }
.sy-dpc-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 6px;
}
.sy-dpc-copy {
  display: grid;
  gap: 8px;
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px dashed var(--sy-line);
}
.sy-dpc-copy-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
}
.sy-dpc-copy-row > span { flex: 1 1 260px; min-width: 0; }
</style>
