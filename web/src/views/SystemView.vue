<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import AccountForm from '@/components/system/AccountForm.vue'
import BackupExport from '@/components/system/BackupExport.vue'
import BackupRestore from '@/components/system/BackupRestore.vue'
import ConfigViewer from '@/components/system/ConfigViewer.vue'
import RuntimeStatus from '@/components/system/RuntimeStatus.vue'
import SettingsAdvanced from '@/components/system/SettingsAdvanced.vue'
import SettingsGeneral from '@/components/system/SettingsGeneral.vue'
import { FIELD_TAB } from '@/components/system/settingsModel'
import VersionHistory from '@/components/system/VersionHistory.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useLeaveGuard } from '@/composables/useLeaveGuard'

type Tab = 'general' | 'status' | 'account' | 'backup' | 'advanced'
const TABS: { key: Tab, label: string }[] = [
  { key: 'general', label: '常用' },
  { key: 'status', label: '运行状态' },
  { key: 'account', label: '账号' },
  { key: 'backup', label: '备份与迁移' },
  { key: 'advanced', label: '高级' },
]
// pre-v0.8 tab keys still work
const LEGACY: Record<string, Tab> = { settings: 'general', password: 'account', config: 'status', versions: 'status' }

const route = useRoute()
const router = useRouter()

function tabFrom(q: typeof route.query): Tab {
  const focus = typeof q.focus === 'string' ? q.focus : ''
  if (focus && FIELD_TAB[focus])
    return FIELD_TAB[focus]
  const t = typeof q.tab === 'string' ? q.tab : ''
  if (TABS.some(x => x.key === t))
    return t as Tab
  return LEGACY[t] ?? 'general'
}

const tab = computed(() => tabFrom(route.query))
const focus = computed(() => typeof route.query.focus === 'string' ? route.query.focus : undefined)
/** bump to remount the tab body when ?focus changes on the same tab */
const bodyKey = computed(() => `${tab.value}:${focus.value ?? ''}`)

const dirty = ref(false)
watch(tab, () => (dirty.value = false))
const { confirmDiscard } = useLeaveGuard(dirty)

// switching tabs (same route, new query) unmounts the form: ask first
onBeforeRouteUpdate(async (to) => {
  if (tabFrom(to.query) !== tab.value && !(await confirmDiscard()))
    return false
  return true
})

function select(k: string | number) {
  if (k === tab.value)
    return
  void router.replace({ query: { tab: String(k) } })
}
</script>

<template>
  <div class="sy-narrow">
    <PageHeader title="系统设置" sub="服务器地址、账号、运行状态和备份">
      <template #tabs>
        <a-tabs :active-key="tab" :items="TABS" class="sy-sys-tabs" @change="select" />
      </template>
    </PageHeader>

    <div :key="bodyKey" class="sy-stack">
      <SettingsGeneral v-if="tab === 'general'" :focus="focus" @dirty-change="v => (dirty = v)" />
      <template v-else-if="tab === 'status'">
        <RuntimeStatus />
        <SectionCard title="配置版本" collapsible :default-open="true">
          <VersionHistory />
        </SectionCard>
        <SectionCard title="当前配置" description="sing-box 的完整配置，排查问题时用" collapsible :default-open="false">
          <ConfigViewer />
        </SectionCard>
      </template>
      <AccountForm v-else-if="tab === 'account'" :focus="focus" @dirty-change="v => (dirty = v)" />
      <template v-else-if="tab === 'backup'">
        <BackupExport />
        <SectionCard title="从备份恢复" description="把另一台（或这台以前的）Switchyard 导出的备份恢复到这里，用来搬家或找回数据">
          <BackupRestore />
        </SectionCard>
      </template>
      <SettingsAdvanced v-else :focus="focus" @dirty-change="v => (dirty = v)" />
    </div>
  </div>
</template>

<style scoped>
.sy-sys-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 0;
}
</style>
