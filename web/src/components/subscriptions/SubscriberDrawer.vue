<script setup lang="ts">
import type { SubFormat, Subscriber, SubPreview } from '@/api/types'
import { ArrowLeftOutlined } from '@antdv-next/icons'
import { QRCode } from 'antdv-next'
import { computed, nextTick, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { subscribersApi } from '@/api'
import CopyField from '@/components/common/CopyField.vue'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { relativeTime } from '@/utils/cards'
import { confirm, feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'
import { CLIENT_GUIDES, clientName, expiryText, PREVIEW_TABS, subscriberScopeText, subscriberStatus, viaNodesHint, warningLayerText } from '@/utils/subscriptions'
import QuotaBar from './QuotaBar.vue'
import RenewForm from './RenewForm.vue'
import SubscriberEditForm from './SubscriberEditForm.vue'

/**
 * 订阅用户详情: links per client (copy + QR), how-to, 续期 / 重置链接 / 重置密码 / 删除, preview.
 * v0.18: 编辑 switches the drawer body to the edit form (mode 'edit'); 续期 opens an inline section
 * under the action buttons (mode 'renew'). Saving goes back to the read view with fresh data.
 */
const props = defineProps<{ subscriber: Subscriber | null }>()
const open = defineModel<boolean>('open', { required: true })
/** 'view' = details, 'edit' = edit form in place of the details, 'renew' = details + inline 续期 */
const mode = defineModel<'view' | 'edit' | 'renew'>('mode', { default: 'view' })
const emit = defineEmits<{ removed: [id: number] }>()

const store = useSubscriptionsStore()
const mobile = useMediaQuery('(max-width: 767px)')
const tab = ref<'links' | 'preview'>('links')
const client = ref(CLIENT_GUIDES[0]!.key)
const qrFor = ref<string | null>(null)
const busy = ref<'' | 'token' | 'password' | 'delete' | 'toggle'>('')

watch(open, (v) => {
  if (v) {
    tab.value = 'links'
    qrFor.value = null
    preview.value = {}
  }
  else {
    mode.value = 'view'
  }
})

// ---- inline edit / 续期 ----
const editRef = useTemplateRef('editRef')
const renewRef = useTemplateRef('renewRef')
const editDirty = computed(() => mode.value === 'edit' && !!editRef.value?.dirty)
const { confirmDiscard } = useLeaveGuard(editDirty, { route: false })
const renewBox = useTemplateRef<HTMLElement>('renewBox')

async function setMode(m: 'view' | 'edit' | 'renew') {
  if (mode.value === 'edit' && m !== 'edit' && !(await confirmDiscard()))
    return
  mode.value = m
}
watch(mode, async (m) => {
  if (m === 'renew') {
    await nextTick()
    renewBox.value?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  }
})
async function onOpenUpdate(v: boolean) {
  if (!v && !(await confirmDiscard()))
    return
  open.value = v
}

const s = computed(() => props.subscriber)
const status = computed(() => (s.value ? subscriberStatus(s.value) : null))
const expiry = computed(() => expiryText(s.value?.expiresAt))
const guide = computed(() => CLIENT_GUIDES.find(g => g.key === client.value) ?? CLIENT_GUIDES[0]!)
const clientOptions = CLIENT_GUIDES.map(g => ({ label: g.name.split('（')[0]!.split(' / ')[0]!, value: g.key }))
function urlOf(kind: string): string {
  return (s.value?.urls as Record<string, string> | null | undefined)?.[kind] ?? ''
}

// ---- actions ----
async function resetToken() {
  const x = s.value
  if (!x || !(await confirm({ title: '重置订阅链接？', content: '旧链接马上失效，要把新链接重新发给对方。', okText: '重置', danger: true })))
    return
  busy.value = 'token'
  try {
    store.upsertSubscriber(await subscribersApi.resetToken(x.id))
    feedback.message.success('已重置链接，请把新链接发给对方')
  }
  catch {}
  finally {
    busy.value = ''
  }
}
async function resetPassword() {
  const x = s.value
  if (!x || !(await confirm({ title: '重置密码？', content: '每台服务器上都会换成新密码（会自动重新部署）。对方要更新一次订阅才能继续用。', okText: '重置', danger: true })))
    return
  busy.value = 'password'
  try {
    store.upsertSubscriber(await subscribersApi.resetPassword(x.id))
    feedback.message.success('已重置密码，服务器正在更新')
  }
  catch {}
  finally {
    busy.value = ''
  }
}
async function toggle() {
  const x = s.value
  if (!x)
    return
  busy.value = 'toggle'
  try {
    store.upsertSubscriber(await subscribersApi.update(x.id, { enabled: !x.enabled }))
    feedback.message.success(x.enabled ? '已停用' : '已启用')
  }
  catch {}
  finally {
    busy.value = ''
  }
}
async function remove() {
  const x = s.value
  if (!x || !(await confirm({ title: `删除「${x.name}」？`, content: '订阅链接马上失效，服务器上的账号也会删掉。不能恢复。', okText: '删除', danger: true })))
    return
  busy.value = 'delete'
  try {
    await subscribersApi.remove(x.id)
    store.subscribers = store.subscribers.filter(y => y.id !== x.id)
    feedback.message.success('已删除')
    open.value = false
    emit('removed', x.id)
  }
  catch {}
  finally {
    busy.value = ''
  }
}

// ---- preview ----
const previewTab = ref<SubFormat>('clash')
const preview = shallowRef<Partial<Record<SubFormat, SubPreview>>>({})
const previewLoading = ref(false)
async function loadPreview(t: SubFormat, force = false) {
  const x = s.value
  if (!x || (!force && preview.value[t]))
    return
  previewLoading.value = true
  try {
    const r = await subscribersApi.preview(x.id, t)
    preview.value = { ...preview.value, [t]: r }
  }
  catch {}
  finally {
    previewLoading.value = false
  }
}
watch([tab, previewTab], ([t, p]) => {
  if (t === 'preview')
    void loadPreview(p)
})
const current = computed(() => preview.value[previewTab.value] ?? null)
const lang = computed(() => PREVIEW_TABS.find(p => p.key === previewTab.value)?.language ?? 'plaintext')
</script>

<template>
  <a-drawer
    :open="open"
    :size="mobile ? '100%' : 640"
    :placement="mobile ? 'bottom' : 'right'"
    destroy-on-hidden
    @update:open="onOpenUpdate"
  >
    <template #title>
      <div v-if="mode === 'edit'" class="sy-row min-w-0">
        <a-button type="text" size="small" aria-label="返回详情" @click="setMode('view')">
          <template #icon>
            <ArrowLeftOutlined />
          </template>
        </a-button>
        <span class="truncate">编辑 · {{ s?.name ?? '' }}</span>
      </div>
      <span v-else>{{ s?.name ?? '' }}</span>
    </template>
    <template v-if="s && mode === 'edit'" #footer>
      <div class="flex flex-wrap justify-end gap-2">
        <a-button @click="setMode('view')">
          取消
        </a-button>
        <a-button type="primary" :loading="editRef?.saving" @click="editRef?.submit()">
          保存
        </a-button>
      </div>
    </template>
    <SubscriberEditForm v-if="s && mode === 'edit'" ref="editRef" :key="s.id" :subscriber="s" @saved="mode = 'view'" />
    <template v-else-if="s">
      <div class="sy-stack">
        <div class="flex flex-wrap items-center gap-2">
          <StatusBadge v-if="status" :tone="status.tone" :label="status.label" />
          <span class="sy-chip">{{ s.ruleProfileName || '不用规则方案' }}</span>
          <span class="sy-chip" :class="{ 'sy-chip-warn': s.pickNodes && !s.nodeIds?.length }">{{ subscriberScopeText(s) }}</span>
          <span v-if="s.externalNodeCount > 0" class="sy-chip sy-chip-warn">含 {{ s.externalNodeCount }} 个外部订阅节点</span>
          <a-tooltip v-else-if="s.includeExternal" title="以后添加的外部订阅节点会自动给这个人">
            <span class="sy-chip">允许外部订阅节点（现在没有）</span>
          </a-tooltip>
        </div>
        <a-alert
          v-if="s.pickNodes && !s.nodeIds?.length"
          type="warning"
          show-icon
          title="选的节点都已经不在了（服务器删掉了，或者去掉了中转、关掉了直连节点），这个人现在拿不到你服务器的节点。点「编辑」重新选择。"
        />
        <div v-if="s.note" class="text-body-sm text-sy-muted sy-break">
          {{ s.note }}
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div class="sy-sd-box">
            <div class="text-caption text-sy-faint mb-1">
              本期流量
            </div>
            <QuotaBar :used="s.periodUp + s.periodDown" :quota="s.quotaBytes" />
            <div class="text-caption text-sy-faint mt-1">
              {{ s.quotaResetDay ? `每月 ${s.quotaResetDay} 日重置` : '不自动重置' }}
            </div>
          </div>
          <div class="sy-sd-box">
            <div class="text-caption text-sy-faint mb-1">
              到期
            </div>
            <div class="text-body-sm">
              <span v-if="expiry.date" class="mono">{{ expiry.date }}</span>
              <span :class="expiry.tone === 'neutral' ? 'text-sy-muted' : `text-sy-${expiry.tone}`"> {{ expiry.left }}</span>
            </div>
            <div class="text-caption text-sy-faint mt-1" :title="s.lastFetchAt ? formatTime(s.lastFetchAt) : undefined">
              {{ s.lastFetchAt ? `${relativeTime(s.lastFetchAt)}更新过订阅 · ${clientName(s.lastFetchUa) || '未知客户端'}` : '还没有更新过订阅' }}
            </div>
          </div>
        </div>

        <div class="flex flex-wrap gap-2">
          <a-button size="small" :type="mode === 'renew' ? 'primary' : 'default'" :aria-expanded="mode === 'renew'" @click="setMode(mode === 'renew' ? 'view' : 'renew')">
            续期
          </a-button>
          <a-button size="small" @click="setMode('edit')">
            编辑
          </a-button>
          <a-button size="small" :loading="busy === 'toggle'" @click="toggle">
            {{ s.enabled ? '停用' : '启用' }}
          </a-button>
          <a-button size="small" :loading="busy === 'token'" @click="resetToken">
            重置链接
          </a-button>
          <a-button size="small" :loading="busy === 'password'" @click="resetPassword">
            重置密码
          </a-button>
          <a-button size="small" danger :loading="busy === 'delete'" @click="remove">
            删除
          </a-button>
        </div>

        <section v-if="mode === 'renew'" ref="renewBox" class="sy-sd-renew" aria-label="续期">
          <div class="text-body font-500 mb-3">
            续期
          </div>
          <RenewForm ref="renewRef" :key="s.id" :subscriber="s" @done="mode = 'view'" />
          <div class="flex flex-wrap justify-end gap-2 mt-3">
            <a-button size="small" @click="mode = 'view'">
              取消
            </a-button>
            <a-button size="small" type="primary" :loading="renewRef?.saving" :disabled="!renewRef?.valid" @click="renewRef?.submit()">
              续期
            </a-button>
          </div>
        </section>

        <a-segmented
          :value="tab"
          :options="[{ label: '订阅链接', value: 'links' }, { label: '预览', value: 'preview' }]"
          block
          @change="(v: unknown) => (tab = v as 'links' | 'preview')"
        />

        <template v-if="tab === 'links'">
          <a-alert v-if="!s.urls" type="error" show-icon title="读取不到这个人的订阅链接（可能换过数据目录），点「重置链接」生成一个新的" />
          <template v-else>
            <a-segmented v-model:value="client" :options="clientOptions" size="small" class="sy-sd-clients" />
            <div class="text-body-sm font-500">
              {{ guide.name }}
            </div>
            <ol class="sy-sd-steps text-body-sm text-sy-muted">
              <li v-for="st in guide.steps" :key="st">
                {{ st }}
              </li>
            </ol>
            <a-alert v-if="viaNodesHint(guide, s)" :type="viaNodesHint(guide, s)?.type" show-icon :title="viaNodesHint(guide, s)?.text" />
            <div v-for="l in guide.links" :key="l.kind" class="grid gap-2">
              <CopyField :label="l.label" :value="urlOf(l.kind)" />
              <div class="flex items-center gap-2">
                <a-button size="small" type="link" class="px-0!" @click="qrFor = qrFor === l.kind ? null : l.kind">
                  {{ qrFor === l.kind ? '收起二维码' : '显示二维码' }}
                </a-button>
              </div>
              <div v-if="qrFor === l.kind" class="sy-sd-qr">
                <QRCode :value="urlOf(l.kind)" :size="180" :bordered="false" color="#000000" bg-color="#ffffff" />
              </div>
            </div>
          </template>
          <div class="text-caption text-sy-faint">
            手机在家里的网络里一定能更新订阅。出门在外也要更新，需要订阅端口能从外网访问，并在
            <RouterLink :to="{ name: 'system', query: { focus: 'subscriptionBaseUrl' } }">
              系统设置 → 订阅地址
            </RouterLink>
            里填上外网地址。
          </div>
        </template>

        <template v-else>
          <div class="flex flex-wrap items-center gap-2">
            <a-segmented v-model:value="previewTab" :options="PREVIEW_TABS.map(p => ({ label: p.label, value: p.key }))" size="small" class="sy-sd-clients" />
            <a-button size="small" type="link" :loading="previewLoading" @click="loadPreview(previewTab, true)">
              刷新
            </a-button>
          </div>
          <a-skeleton v-if="!current && previewLoading" active />
          <template v-else-if="current">
            <div class="text-caption text-sy-faint">
              {{ current.proxies }} 个节点 · {{ current.rules }} 条规则。这是现在生成的内容，对方更新订阅时拿到的就是这些。
            </div>
            <a-alert v-if="current.warnings?.length" type="warning" show-icon :title="`有 ${current.warnings.length} 处这个客户端用不了，或和你设的不一样`">
              <template #description>
                <ul class="m-0 pl-4 text-body-sm sy-sd-warns">
                  <li v-for="(w, i) in current.warnings" :key="i">
                    <span v-if="warningLayerText(w.layer, w.index, store.extName)" class="text-sy-muted">{{ warningLayerText(w.layer, w.index, store.extName) }}：</span>{{ w.message }}
                  </li>
                </ul>
              </template>
            </a-alert>
            <CodeBlock :code="current.body" :language="lang" what="订阅内容" height="50vh" aria-label="订阅内容预览" />
          </template>
        </template>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.sy-sd-box {
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  min-width: 0;
}
.sy-sd-renew {
  padding: 14px 16px;
  border-radius: var(--sy-radius-lg);
  border: 1px solid var(--sy-accent-soft);
  background: var(--sy-sunken);
  min-width: 0;
}
.sy-sd-steps { margin: 0; padding-left: 20px; display: grid; gap: 2px; }
.sy-sd-qr {
  justify-self: start;
  padding: 8px;
  border-radius: var(--sy-radius-md);
  background: #fff;
}
.sy-sd-clients { max-width: 100%; overflow-x: auto; }
.sy-sd-warns { max-height: 160px; overflow: auto; }
</style>
