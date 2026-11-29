<script setup lang="ts">
import type { CatalogEntry, CatalogParam, InboundInput } from '@/api/types'
import type { RealityCheckFn } from './types'
import { CheckCircleFilled, CloseCircleFilled } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import { isSiteHost, l4Text, paramOptions, paramVisible, specProblems } from '@/utils/servers'

/**
 * One protocol of the picker: checkbox card with 推荐 / 不加密 tags and the one-line reason;
 * when selected its parameters (rare ones folded under 高级选项). The spec is edited in place.
 */
const props = withDefaults(defineProps<{
  entry: CatalogEntry
  selected: boolean
  /** null while not selected */
  spec: InboundInput | null
  /** runs the Reality / ShadowTLS handshake-site check from the server (absent = no 检测 button) */
  checkReality?: RealityCheckFn
  /** port row is edited on the 端口与防火墙 step (wizard) */
  hidePort?: boolean
  /** an existing inbound (cannot be unchecked here; removal is a separate action) */
  locked?: boolean
}>(), { hidePort: false, locked: false })
const emit = defineEmits<{ 'update:selected': [v: boolean] }>()

const recommended = computed(() => props.entry.tags.some(t => t.startsWith('推荐')))
const dangerTag = computed(() => props.entry.tags.find(t => t.includes('不') && t.includes('翻墙')))
/** only plain socks / http / mixed are unencrypted (HTTPS 代理 is TLS, just easy to fingerprint) */
const plaintext = computed(() => !!dangerTag.value?.includes('不加密'))
const otherTags = computed(() => props.entry.tags.filter(t => !t.startsWith('推荐') && t !== dangerTag.value))
const disabled = computed(() => !props.entry.available)

const SPECIAL = new Set(['domain', 'acmeEmail'])
function shown(p: CatalogParam): boolean {
  if (!props.spec || SPECIAL.has(p.field))
    return false
  if (p.field === 'port' && props.hidePort)
    return false
  return paramVisible(p.field, props.spec)
}
/** v0.10 trojan-domain: domain / email are plain params (no 证书 choice to nest them under) */
const directDomain = computed(() => props.entry.params.some(p => p.field === 'domain') && !props.entry.params.some(p => p.field === 'tlsMode'))
const mainParams = computed(() => props.entry.params.filter(p => !p.advanced && shown(p)))
const advParams = computed(() => props.entry.params.filter(p => p.advanced && shown(p)))
const problems = computed(() => (props.spec ? specProblems(props.spec) : []))

const SITE_FIELDS = new Set(['realityTarget', 'handshakeSite'])
const TEXT_FIELDS = new Set(['path', 'serviceName', 'masquerade'])
const NUMBER_FIELDS = new Set(['upMbps', 'downMbps'])

function get(field: string): any {
  return (props.spec as Record<string, unknown> | null)?.[field]
}
function set(field: string, v: unknown) {
  if (!props.spec)
    return
  const s = props.spec as Record<string, unknown>
  if (field === 'version')
    s[field] = Number(v)
  else s[field] = v
  if (field === 'port') {
    s.port = typeof v === 'number' && v > 0 ? v : 0
    s.portAuto = !s.port
  }
  if (field === 'security' && v === 'reality' && !s.realityTarget)
    s.realityTarget = 'www.microsoft.com'
}
function selectValue(field: string): string {
  const v = get(field)
  return v === undefined || v === null ? '' : String(v)
}
function siteOptions(p: CatalogParam) {
  return (p.options ?? []).map(v => ({ value: v }))
}

const PLACEHOLDER: Record<string, string> = {
  path: '留空 = 自动生成',
  serviceName: '留空 = 自动生成',
  masquerade: '例如 https://www.bing.com（可留空）',
}

// ---- Reality / ShadowTLS 伪装网站 check ----
const checking = ref(false)
const check = ref<{ host: string, ok: boolean, ms: number, detail: string } | null>(null)
async function runCheck(field: string) {
  const host = String(get(field) ?? '').trim().toLowerCase()
  if (!props.checkReality || !isSiteHost(host))
    return
  checking.value = true
  check.value = null
  try {
    const r = await props.checkReality(host)
    check.value = { host, ...r }
  }
  catch (e) {
    check.value = { host, ok: false, ms: 0, detail: e instanceof Error ? e.message : String(e) }
  }
  finally {
    checking.value = false
  }
}
</script>

<template>
  <article class="sy-pc" :class="{ 'sy-pc--on': selected, 'sy-pc--off': disabled }">
    <header class="sy-pc-head">
      <a-checkbox
        :checked="selected"
        :disabled="disabled || locked"
        :aria-label="`选择 ${entry.label}`"
        @change="(e: any) => emit('update:selected', !!e.target.checked)"
      />
      <div class="min-w-0 flex-1 cursor-pointer" @click="!disabled && !locked && emit('update:selected', !selected)">
        <div class="sy-row flex-wrap gap-y-1">
          <span class="text-body font-600 color-ant-text">{{ entry.label }}</span>
          <span v-if="recommended" class="sy-chip sy-chip-ok">{{ entry.tags.find(t => t.startsWith('推荐')) }}</span>
          <span v-if="dangerTag" class="sy-chip sy-chip-bad">{{ plaintext ? '不加密' : '不适合翻墙' }}</span>
          <span v-for="t in otherTags" :key="t" class="sy-chip">{{ t }}</span>
          <span class="sy-chip sy-chip-plain mono">{{ l4Text(entry.protocol) }}</span>
        </div>
        <div class="text-body-sm mt-1" :class="disabled ? 'text-sy-faint' : 'text-sy-muted'">
          {{ disabled ? (entry.unavailableReason || '暂不可用') : entry.reason }}
        </div>
        <div v-if="dangerTag && !disabled" class="text-caption text-sy-bad mt-0.5">
          {{ plaintext ? '不适合翻墙：流量没有加密，不要用来翻墙' : '不适合翻墙：容易被识别和封锁，只在自己的网络里临时用' }}
        </div>
      </div>
    </header>

    <div v-if="selected && spec" class="sy-pc-body" @click.stop>
      <a-form layout="vertical" class="sy-pc-form">
        <div v-if="directDomain && paramVisible('domain', spec)" class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
          <a-form-item label="域名" :extra="entry.params.find(p => p.field === 'domain')?.help">
            <a-input :value="spec.domain" class="mono" placeholder="vps.example.com" @update:value="(v: string) => set('domain', v.trim())" />
          </a-form-item>
          <a-form-item label="邮箱" extra="申请证书用，证书快到期时会收到提醒">
            <a-input :value="spec.acmeEmail" placeholder="you@example.com" @update:value="(v: string) => set('acmeEmail', v.trim())" />
          </a-form-item>
        </div>
        <template v-for="p in mainParams" :key="p.field">
          <a-form-item v-if="p.field === 'port'" :label="p.label" :extra="spec.port && spec.port < 1024 ? '443 端口更像正常网站，推荐。' : '留空 = 自动选一个空闲端口（20000-60000）'">
            <a-input-number :value="spec.port || null" :min="1" :max="65535" :precision="0" placeholder="自动" class="w-[160px]!" @update:value="(v: number | null) => set('port', v)" />
          </a-form-item>
          <a-form-item v-else-if="p.field === 'tlsMode'" :label="p.label">
            <a-segmented :value="selectValue('tlsMode') || 'self'" :options="paramOptions(p)" class="sy-pc-seg" @update:value="(v: string) => set('tlsMode', v)" />
            <template v-if="spec.tlsMode === 'acme'">
              <div class="text-caption text-sy-muted mt-2">
                需要域名已解析到这台服务器，且 80 或 443 端口能从公网访问
              </div>
              <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4 mt-2">
                <a-form-item label="域名" class="mb-2!">
                  <a-input :value="spec.domain" class="mono" placeholder="vps.example.com" @update:value="(v: string) => set('domain', v.trim())" />
                </a-form-item>
                <a-form-item label="邮箱" class="mb-2!">
                  <a-input :value="spec.acmeEmail" placeholder="申请证书用" @update:value="(v: string) => set('acmeEmail', v.trim())" />
                </a-form-item>
              </div>
            </template>
          </a-form-item>
          <a-form-item v-else-if="SITE_FIELDS.has(p.field)" :label="p.label" :extra="p.help">
            <div class="flex flex-wrap gap-2 items-center">
              <a-auto-complete
                :value="selectValue(p.field)"
                :options="siteOptions(p)"
                class="sy-pc-site"
                placeholder="www.microsoft.com"
                @update:value="(v: string) => { set(p.field, v); check = null }"
              />
              <a-button v-if="checkReality" :loading="checking" :disabled="!isSiteHost(selectValue(p.field))" @click="runCheck(p.field)">
                检测
              </a-button>
            </div>
            <div v-if="check && check.host === selectValue(p.field)" class="sy-row text-body-sm mt-1.5" :class="check.ok ? 'text-sy-ok' : 'text-sy-bad'">
              <CheckCircleFilled v-if="check.ok" />
              <CloseCircleFilled v-else />
              <span v-if="check.ok">服务器可以访问 {{ check.host }}（TLS 1.3，{{ check.ms }}ms）</span>
              <span v-else>服务器访问不到该网站，请换一个<template v-if="check.detail">（{{ check.detail }}）</template></span>
            </div>
          </a-form-item>
          <a-form-item v-else-if="p.field === 'fallback'" :label="p.label" :extra="p.help || '非 Trojan 的访问会看到一个普通网站'">
            <a-switch :checked="get('fallback') === 'nginx'" :aria-label="p.label" @update:checked="(v: unknown) => set('fallback', v ? 'nginx' : '')" />
          </a-form-item>
          <a-form-item v-else-if="p.options?.length" :label="p.label" :extra="p.help">
            <a-select :value="selectValue(p.field)" :options="paramOptions(p)" class="sy-pc-select" @update:value="(v: any) => set(p.field, v ?? '')" />
          </a-form-item>
          <a-form-item v-else-if="NUMBER_FIELDS.has(p.field)" :label="p.label">
            <a-input-number :value="get(p.field)" :min="1" :max="100000" :precision="0" class="w-[160px]!" @update:value="(v: number | null) => set(p.field, v ?? 0)" />
          </a-form-item>
          <a-form-item v-else-if="TEXT_FIELDS.has(p.field)" :label="p.label" :extra="p.help">
            <a-input :value="get(p.field)" class="mono" :placeholder="PLACEHOLDER[p.field]" @update:value="(v: string) => set(p.field, v.trim())" />
          </a-form-item>
        </template>

        <AdvancedSection v-if="advParams.length" :storage-key="`server-proto-${entry.id}`" title="高级选项">
          <template v-for="p in advParams" :key="p.field">
            <a-form-item v-if="SITE_FIELDS.has(p.field)" :label="p.label" :extra="p.help">
              <div class="flex flex-wrap gap-2 items-center">
                <a-auto-complete :value="selectValue(p.field)" :options="siteOptions(p)" class="sy-pc-site" placeholder="www.microsoft.com" @update:value="(v: string) => { set(p.field, v); check = null }" />
                <a-button v-if="checkReality" :loading="checking" :disabled="!isSiteHost(selectValue(p.field))" @click="runCheck(p.field)">
                  检测
                </a-button>
              </div>
              <div v-if="check && check.host === selectValue(p.field)" class="sy-row text-body-sm mt-1.5" :class="check.ok ? 'text-sy-ok' : 'text-sy-bad'">
                <CheckCircleFilled v-if="check.ok" />
                <CloseCircleFilled v-else />
                <span>{{ check.ok ? `服务器可以访问 ${check.host}（TLS 1.3，${check.ms}ms）` : '服务器访问不到该网站，请换一个' }}</span>
              </div>
            </a-form-item>
            <a-form-item v-else-if="p.field === 'fallback'" :label="p.label" :extra="p.help || '非 Trojan 的访问会看到一个普通网站'">
              <a-switch :checked="get('fallback') === 'nginx'" :aria-label="p.label" @update:checked="(v: unknown) => set('fallback', v ? 'nginx' : '')" />
            </a-form-item>
            <a-form-item v-else-if="p.options?.length" :label="p.label" :extra="p.help">
              <a-select :value="selectValue(p.field)" :options="paramOptions(p)" class="sy-pc-select" @update:value="(v: any) => set(p.field, v ?? '')" />
            </a-form-item>
            <a-form-item v-else-if="NUMBER_FIELDS.has(p.field)" :label="p.label">
              <a-input-number :value="get(p.field)" :min="1" :max="100000" :precision="0" class="w-[160px]!" @update:value="(v: number | null) => set(p.field, v ?? 0)" />
            </a-form-item>
            <a-form-item v-else :label="p.label" :extra="p.help">
              <a-input :value="get(p.field)" class="mono" :placeholder="PLACEHOLDER[p.field]" @update:value="(v: string) => set(p.field, v.trim())" />
            </a-form-item>
          </template>
        </AdvancedSection>
      </a-form>
      <a-alert v-if="problems.length" type="error" show-icon class="mt-2">
        <template #title>
          <ul class="m-0 pl-4">
            <li v-for="x in problems" :key="x">
              {{ x }}
            </li>
          </ul>
        </template>
      </a-alert>
    </div>
  </article>
</template>

<style scoped>
.sy-pc {
  min-width: 0;
  padding: 12px 14px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  transition: border-color .15s ease-out, box-shadow .15s ease-out;
}
.sy-pc--on {
  border-color: var(--sy-accent);
  box-shadow: 0 0 0 1px var(--sy-accent) inset;
}
.sy-pc--off {
  background: var(--sy-sunken);
  border-color: var(--sy-line);
}
.sy-pc-head {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  min-width: 0;
}
.sy-pc-head :deep(.ant-checkbox-wrapper) {
  margin-top: 2px;
}
.sy-pc-body {
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px dashed var(--sy-line);
}
.sy-pc-form :deep(.ant-form-item) {
  margin-bottom: 12px;
}
.sy-pc-site {
  width: 260px;
  max-width: 100%;
}
.sy-pc-select {
  width: 100%;
  max-width: 360px;
}
.sy-pc-seg {
  max-width: 100%;
  overflow-x: auto;
}
</style>
