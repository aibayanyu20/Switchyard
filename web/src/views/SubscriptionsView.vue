<script setup lang="ts">
import { PlusOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, useTemplateRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { settingsApi } from '@/api'
import ExternalSubsPanel from '@/components/subscriptions/ExternalSubsPanel.vue'
import RuleProfilesPanel from '@/components/subscriptions/RuleProfilesPanel.vue'
import SubscribersPanel from '@/components/subscriptions/SubscribersPanel.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import { useSubscriptionsStore } from '@/stores/subscriptions'

/** 订阅 (v0.10): 订阅用户 · 规则方案 · 外部订阅. ?tab=users|profiles|external */
const route = useRoute()
const router = useRouter()
const store = useSubscriptionsStore()

type Tab = 'users' | 'profiles' | 'external'
const tab = computed<Tab>({
  get: () => (route.query.tab === 'profiles' || route.query.tab === 'external' ? route.query.tab : 'users'),
  set: (v) => { void router.replace({ query: { tab: v === 'users' ? undefined : v } }) },
})
const tabItems = computed(() => [
  { key: 'users', label: store.loaded.subscribers ? `订阅用户 ${store.subscribers.length}` : '订阅用户' },
  { key: 'profiles', label: '规则方案' },
  { key: 'external', label: store.loaded.externals ? `外部订阅 ${store.externals.length}` : '外部订阅' },
])

const users = useTemplateRef<InstanceType<typeof SubscribersPanel>>('users')
const profiles = useTemplateRef<InstanceType<typeof RuleProfilesPanel>>('profiles')
const externals = useTemplateRef<InstanceType<typeof ExternalSubsPanel>>('externals')
const primary = computed(() => ({ users: '添加订阅用户', profiles: '新建规则方案', external: '添加外部订阅' })[tab.value])
// v0.16: an empty tab shows its own 「添加…」 button in the empty state; no second one in the header
const tabEmpty = computed(() => {
  const l = store.loaded
  if (tab.value === 'users')
    return l.subscribers && !store.subscribers.length
  if (tab.value === 'profiles')
    return l.profiles && !store.profiles.length
  return l.externals && !store.externals.length
})
function add() {
  if (tab.value === 'users')
    users.value?.add()
  else if (tab.value === 'profiles')
    profiles.value?.add()
  else externals.value?.add()
}

// the 订阅地址 hint: without a public address phones only update at home
const baseUrl = ref<string | null>(null)
onMounted(async () => {
  void store.ensureExternals()
  try {
    baseUrl.value = (await settingsApi.get()).settings.subscriptionBaseUrl ?? ''
  }
  catch {}
})
</script>

<template>
  <div class="sy-stack">
    <PageHeader title="订阅" sub="把你的服务器分享给家人朋友：每人一个订阅链接，可以限流量、设到期">
      <template v-if="!tabEmpty" #primary>
        <a-button type="primary" @click="add">
          <template #icon>
            <PlusOutlined />
          </template>
          {{ primary }}
        </a-button>
      </template>

      <template #tabs>
        <a-tabs v-model:active-key="tab" :items="tabItems" class="sy-sv-tabs" />
      </template>
    </PageHeader>

    <a-alert v-if="tab === 'users' && baseUrl === ''" type="info" show-icon closable>
      <template #title>
        手机在家里的网络里能更新订阅；在外面也要更新，需要订阅端口能从外网访问。
      </template>
      <template #description>
        <span class="text-body-sm">有公网 IP 加端口映射、DDNS、反向代理或内网穿透后，到
          <RouterLink :to="{ name: 'system', query: { focus: 'subscriptionBaseUrl' } }">系统设置 → 订阅地址</RouterLink>
          填上外网地址。</span>
      </template>
    </a-alert>

    <SubscribersPanel v-if="tab === 'users'" ref="users" />
    <RuleProfilesPanel v-else-if="tab === 'profiles'" ref="profiles" />
    <ExternalSubsPanel v-else ref="externals" />
  </div>
</template>

<style scoped>
.sy-sv-tabs :deep(.ant-tabs-nav) { margin-bottom: 0; }
</style>
