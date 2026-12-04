<script setup lang="ts">
import type { OutboundRef, RequestInspect, RequestItem, RequestScopeKey, RequestSite } from '@/api'
import { computed, ref, watch } from 'vue'
import { requestsApi } from '@/api'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import SubTargetSelect from '@/components/subscriptions/SubTargetSelect.vue'
import LoadError from '@/components/ui/LoadError.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useAsync } from '@/composables/useAsync'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { hostChoices, listKey, requestAdvice, scopeReach, scopeTitle, siteReason } from '@/utils/requests'

/** v0.25 「加入规则」: where one site should go. Nothing is saved here, the page collects the decisions. */
const props = defineProps<{
  site: RequestSite | null
  /** the decision already made for this line */
  current?: RequestItem
  /** 节点 or subscription target → its name */
  exitName: (target: string, profileId?: number) => string
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ decide: [item: RequestItem, text: string, list: string, exit: string] }>()

const subs = useSubscriptionsStore()
const { data: info, loading, error, run } = useAsync<RequestInspect, [number, string]>((id, host) => requestsApi.inspect(id, host))

const exact = ref(false)
const host = ref('')
const scopeKey = ref<RequestScopeKey>('device')
const how = ref<'category' | 'exit'>('exit')
const category = ref<string>()
const target = ref<string>()

const scope = computed(() => info.value?.scopes.find(s => s.scope === scopeKey.value))
const groups = computed(() => subs.profiles.find(p => p.id === scope.value?.id)?.groups ?? [])
const advice = computed(() => (props.site && info.value ? requestAdvice(props.site.kind, info.value, props.site.hostCount) : null))
const hosts = computed(() => (props.site ? hostChoices(props.site) : []))
/** a category rule only helps while no other rule decides about the site */
const canCategory = computed(() => props.site?.kind !== 'blocked' && info.value?.now.layer === 'default' && !!scope.value?.categories.length)
const categoryOptions = computed(() => (scope.value?.categories ?? []).map(c => ({ value: c.name, label: `${c.label} → ${props.exitName(c.outbound, scope.value?.scope === 'profile' ? scope.value.id : undefined)}` })))

async function load() {
  const x = props.site
  if (!x)
    return
  info.value = undefined
  void subs.ensureProfiles()
  const c = props.current
  const i = await run(x.deviceId, c?.exact ? c.host : x.hosts[0]?.host ?? x.site)
  if (!i || props.site !== x)
    return
  // letting one blocked name through is safer than the whole site
  exact.value = c?.exact ?? (x.kind === 'blocked' && hosts.value.length > 0)
  host.value = c?.exact ? c.host : hosts.value[0] ?? x.site
  scopeKey.value = c && i.scopes.some(s => s.scope === c.scope) ? c.scope : i.scopes[0]?.scope ?? 'device'
  category.value = c?.category || undefined
  target.value = c ? c.target || undefined : requestAdvice(x.kind, i, x.hostCount).target
  how.value = c?.category && canCategory.value ? 'category' : 'exit'
  suggested = c ? undefined : target.value
}
/** the exit that was preselected, not chosen */
let suggested: string | undefined
// what is said above is about one name: ask again when another one is picked
const checked = computed(() => (exact.value ? host.value : hosts.value[0] ?? props.site?.site ?? ''))
watch(checked, async (h) => {
  const x = props.site
  if (!open.value || !x || !info.value || (info.value.host === h && !loading.value))
    return
  const i = await run(x.deviceId, h)
  if (!i || props.site !== x || checked.value !== h)
    return
  if (target.value === suggested)
    target.value = suggested = requestAdvice(x.kind, i, x.hostCount).target
  if (!canCategory.value)
    how.value = 'exit'
})
watch(open, (v) => {
  if (v)
    void load()
}, { immediate: true })

function pickScope(v: RequestScopeKey) {
  scopeKey.value = v
  // exits and categories of another list are not the same ones
  if (!scope.value?.categories.some(c => c.name === category.value))
    category.value = undefined
  if (target.value !== 'direct' && target.value !== 'block')
    target.value = undefined
  if (!canCategory.value)
    how.value = 'exit'
}

const ready = computed(() => !!scope.value && (how.value === 'category' ? !!category.value : !!target.value))

function submit() {
  const x = props.site
  const s = scope.value
  if (!x || !s || !ready.value)
    return
  const byCategory = how.value === 'category'
  const item: RequestItem = {
    deviceId: x.deviceId,
    kind: x.kind,
    host: exact.value ? host.value : x.site,
    exact: exact.value,
    scope: s.scope,
    category: byCategory ? category.value! : '',
    target: byCategory ? '' : target.value!,
  }
  const to = byCategory
    ? `和「${s.categories.find(c => c.name === category.value)?.label}」一起走`
    : props.exitName(item.target, s.scope === 'profile' ? s.id : undefined)
  emit('decide', item, `${scopeTitle(s)}：${to}`, listKey(s), byCategory ? s.categories.find(c => c.name === category.value)!.outbound : item.target)
  open.value = false
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="`加入规则：${site?.site ?? ''}`" :width="600" top>
    <a-skeleton v-if="loading && !info" active />
    <LoadError v-else-if="error || !info || !site" compact :framed="false" title="查不到这个网站的情况" :loading="loading" @retry="load" />
    <div v-else class="sy-rqd">
      <div class="sy-rqd-info">
        <div class="text-body-sm">
          {{ site.deviceName }} · {{ siteReason(site) }}
        </div>
        <div v-if="info.ip || info.dnsError" class="text-body-sm text-sy-muted">
          {{ info.ip ? `${site.isIp ? '' : `${info.host} `}解析到 ${info.ip}${info.china === null ? '' : info.china ? '（国内）' : '（国外）'}` : `${info.host}：${info.dnsError}` }}
        </div>
        <div v-if="advice?.text" class="text-body-sm font-500">
          {{ advice.text }}
        </div>
      </div>

      <div v-if="hosts.length" class="sy-rqd-field">
        <span class="sy-rqd-label">处理范围</span>
        <a-radio-group v-model:value="exact" class="sy-rqd-radios">
          <a-radio :value="false">
            整个网站 {{ site.site }}（包括所有子域名）
          </a-radio>
          <a-radio :value="true">
            只处理一个域名
          </a-radio>
        </a-radio-group>
        <a-select v-if="exact" v-model:value="host" class="w-full" :options="hosts.map(h => ({ value: h, label: h }))" aria-label="域名" />
      </div>

      <div class="sy-rqd-field">
        <span class="sy-rqd-label">加到哪里</span>
        <a-radio-group :value="scopeKey" class="sy-rqd-radios" @update:value="pickScope">
          <a-radio v-for="s in info.scopes" :key="s.scope" :value="s.scope">
            {{ scopeTitle(s) }}
            <span class="text-caption text-sy-muted">影响：{{ scopeReach(s) }}</span>
          </a-radio>
        </a-radio-group>
        <div v-if="!info.scopes.length" class="text-body-sm text-sy-muted">
          这台设备没有可以修改的规则列表。
        </div>
      </div>

      <div v-if="scope" class="sy-rqd-field">
        <span class="sy-rqd-label">怎么走</span>
        <a-radio-group v-if="canCategory" v-model:value="how" class="sy-rqd-radios">
          <a-radio value="exit">
            单独选一个出口
          </a-radio>
          <a-radio value="category">
            和已有的分类走一样的出口
          </a-radio>
        </a-radio-group>
        <a-select v-if="how === 'category'" v-model:value="category" class="w-full" placeholder="选择分类" :options="categoryOptions" aria-label="分类" />
        <SubTargetSelect v-else-if="scope.scope === 'profile'" :value="target ?? ''" class="w-full" :groups="groups" aria-label="出口" @update:value="(v: string) => (target = v)" />
        <OutboundSelect v-else :value="target as OutboundRef | undefined" class="w-full" aria-label="出口" @update:value="v => (target = v)" />
        <div v-if="how === 'category'" class="text-caption text-sy-muted">
          会在分类前面加一条「补充」规则，内置分类本身不变。以后改分类的出口时，这条要一起改。
        </div>
      </div>
    </div>
    <template #footer>
      <a-button @click="open = false">
        取消
      </a-button>
      <a-button type="primary" :disabled="!ready || loading" @click="submit">
        加到待生效
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-rqd { display: grid; gap: 18px; }
.sy-rqd-info { display: grid; gap: 4px; padding: 10px 12px; border-radius: var(--sy-radius-md); background: var(--sy-sunken); overflow-wrap: anywhere; }
.sy-rqd-field { display: grid; gap: 8px; min-width: 0; }
.sy-rqd-label { font-weight: 500; }
.sy-rqd-radios { display: grid; gap: 6px; }
.sy-rqd-radios :deep(.ant-radio-wrapper) { white-space: normal; overflow-wrap: anywhere; }
</style>
