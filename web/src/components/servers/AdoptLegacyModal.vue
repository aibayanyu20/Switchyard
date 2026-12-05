<script setup lang="ts">
import type { AdoptResponse, Relay, RelayCredentials } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { ApiError, relaysApi, serverExtrasApi } from '@/api'
import CredentialsInline from '@/components/relays/CredentialsInline.vue'
import RelayErrorAlert from '@/components/relays/RelayErrorAlert.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useRelaysStore } from '@/stores/relays'
import { formatTime } from '@/utils/format'
import { isEmail, legacyBlockedText, legacyDownloadUrl, legacyKindText } from '@/utils/servers'
import { askAgain } from '@/utils/sshCredentials'

/**
 * 接管旧安装 (v0.10): detect an old Trojan-script install over SSH → show what was found →
 * (adoptable) ask for the ACME email and prepare the takeover (trojan-domain inbound on 443 +
 * one 旧客户端 subscriber per old password) → the parent starts the deploy with adoptLegacy.
 */
const props = withDefaults(defineProps<{
  server: Relay | null
  /** typed a moment ago in 添加服务器 (not saved) */
  credentials?: RelayCredentials | null
}>(), { credentials: null })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ deploy: [server: Relay, credentials: RelayCredentials | null] }>()
const relaysStore = useRelaysStore()

type Step = 'detect' | 'found' | 'prepared'
const step = ref<Step>('detect')
const busy = ref(false)
const res = ref<AdoptResponse | null>(null)
const error = ref<{ code: string, error: string, hint: string } | null>(null)
const email = ref('')
const removeDownload = ref(false)
const held = ref<RelayCredentials | null>(null)
const promptOpen = ref(false)
const promptError = ref('')
let pendingApply = false

watch(open, (v) => {
  if (!v)
    return
  step.value = 'detect'
  res.value = null
  error.value = null
  email.value = props.server?.inbounds?.find(i => i.protocol === 'trojan' && i.acmeEmail)?.acmeEmail ?? ''
  removeDownload.value = false
  held.value = props.credentials
  promptOpen.value = false
  promptError.value = ''
  void run(false)
}, { immediate: true }) // loaded on first use: open is already true then

async function run(apply: boolean) {
  const s = props.server
  if (!s)
    return
  pendingApply = apply
  busy.value = true
  error.value = null
  try {
    const r = await serverExtrasApi.adopt(s.id, { apply, ...(apply ? { acmeEmail: email.value.trim(), removeDownload: removeDownload.value } : {}), ...(held.value ? { credentials: held.value } : {}) })
    promptOpen.value = false
    res.value = r
    step.value = apply && r.adoptable ? 'prepared' : 'found'
    if (apply)
      void relaysStore.refresh(s.id)
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    if (err?.code === 'credentials_required') {
      const next = askAgain(promptOpen.value, err.message)
      promptError.value = next.error
      promptOpen.value = next.asking
    }
    else {
      promptOpen.value = false
      const extra = err?.problems.length ? `：${err.problems.join('；')}` : ''
      error.value = { code: err?.code ?? '', error: `${e instanceof Error ? e.message : String(e)}${extra}`, hint: typeof err?.body.hint === 'string' ? err.body.hint : '' }
      if (!res.value)
        step.value = 'found'
    }
  }
  finally {
    busy.value = false
  }
}

// 取消 on the inline SSH form (v0.18): stop waiting, offer 重试
function onPromptCancel() {
  promptOpen.value = false
  promptError.value = ''
  if (!busy.value && step.value === 'detect') {
    error.value = { code: '', error: '需要 SSH 登录信息才能检查服务器', hint: '' }
    step.value = 'found'
  }
}

async function onPrompt(c: RelayCredentials, save: boolean) {
  held.value = c
  if (save && props.server) {
    try {
      await relaysApi.update(props.server.id, { saveCredentials: true, credentials: c })
    }
    catch {}
  }
  await run(pendingApply)
}

const legacy = computed(() => res.value?.legacy ?? null)
const emailOk = computed(() => isEmail(email.value))
const certText = computed(() => (legacy.value?.certNotAfter ? formatTime(new Date(legacy.value.certNotAfter * 1000).toISOString()) : ''))
const downloadUrl = computed(() => legacyDownloadUrl(legacy.value))

function startDeploy() {
  if (!props.server)
    return
  open.value = false
  emit('deploy', props.server, held.value)
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="`接管旧安装 · ${server?.name ?? ''}`" :width="600">
    <div class="sy-stack">
      <div v-if="step === 'detect' && !promptOpen" class="sy-row text-body-sm text-sy-muted py-6 justify-center">
        <a-spin size="small" /> 正在登录服务器查找旧的 Trojan 安装…
      </div>

      <RelayErrorAlert v-if="error" :code="error.code" :error="error.error" :hint="error.hint" :via="!!server?.sshViaId" />

      <template v-if="legacy && step !== 'detect'">
        <a-descriptions :column="1" size="small" bordered>
          <a-descriptions-item label="找到">
            {{ legacyKindText(legacy.kind) }}
          </a-descriptions-item>
          <a-descriptions-item v-if="legacy.domain" label="域名">
            <span class="mono">{{ legacy.domain }}</span><span v-if="legacy.port" class="text-sy-muted"> · 端口 {{ legacy.port }}</span>
          </a-descriptions-item>
          <a-descriptions-item v-if="legacy.passwordCount" label="密码">
            {{ legacy.passwordCount }} 个
          </a-descriptions-item>
          <a-descriptions-item v-if="certText" label="证书到期">
            {{ certText }}
          </a-descriptions-item>
          <a-descriptions-item v-if="legacy.service" label="服务">
            <span class="mono">{{ legacy.service }}</span>
          </a-descriptions-item>
          <a-descriptions-item v-if="legacy.owner" label="Switchyard 部署标记">
            <span class="mono">{{ legacy.owner }}</span>
          </a-descriptions-item>
        </a-descriptions>
        <pre v-if="legacy.details" class="code-view sy-alm-details">{{ legacy.details }}</pre>

        <a-alert v-if="res && !res.adoptable" type="info" show-icon :title="legacyBlockedText(legacy.kind, false)" />

        <template v-else-if="step === 'found'">
          <div class="text-body-sm text-sy-muted grid gap-1">
            <div>换成 Switchyard 管理的「Trojan · 自己的域名」（443 端口，带伪装站）。不用重装系统，也不用手动登录服务器。</div>
            <ul class="m-0 pl-4 grid gap-1">
              <li>原来的客户端不用改，密码不变：脚本生成的配置都可以，自己改过的要保证 SNI 填的是 <span class="mono">{{ legacy.domain }}</span>。每个旧密码会变成一个订阅用户「旧客户端」。</li>
              <li>准备工作都在旧服务运行时做，只在切换时断开几秒（旧证书过期的话要等新证书，最多一分半钟）。</li>
              <li>新服务没有真正可用时，自动恢复旧服务。</li>
              <li v-if="legacy.kind === 'S'">
                接管后不能一键换回独立脚本，原来的配置备份在服务器的 <span class="mono">/var/backups/trojan-adopt-*.tgz</span>。
              </li>
              <li v-else>以后想换回去：先在面板里「卸载服务」，再到服务器上运行 <span class="mono">systemctl enable --now {{ legacy.service || 'trojan' }}</span>。</li>
              <li v-if="legacy.kind === 'A1' || legacy.kind === 'A2'">脚本给 Windows 用的压缩包里固定了一份证书（fullchain.cer），以后证书续期可能让它连不上（用旧脚本时也一样），到时改用订阅就行。</li>
            </ul>
          </div>
          <a-alert v-if="legacy.port && legacy.port !== 443" type="warning" show-icon :title="`旧服务用的是 ${legacy.port} 端口，接管后是 443，原来的客户端要改端口`" />
          <a-alert v-if="downloadUrl" type="warning" show-icon title="旧脚本的下载目录还公开在网上">
            <template #description>
              <div class="grid gap-2 text-body-sm">
                <span>里面的压缩包带着密码，知道网址的人都能下载：<span class="mono break-all">{{ downloadUrl }}</span></span>
                <a-checkbox v-model:checked="removeDownload">
                  从网站上移走（放到服务器的 /var/backups/，不会删除）
                </a-checkbox>
              </div>
            </template>
          </a-alert>
          <a-form layout="vertical" @submit.prevent>
            <a-form-item label="邮箱" extra="申请和续期证书用" class="mb-0!">
              <a-input v-model:value="email" placeholder="you@example.com" :status="email && !emailOk ? 'error' : undefined" />
            </a-form-item>
          </a-form>
        </template>

        <a-alert v-else-if="step === 'prepared'" type="success" show-icon title="已准备好，开始部署即可完成接管">
          <template #description>
            <div v-if="res?.created?.length" class="text-body-sm">
              已创建订阅用户：{{ res.created.join('、') }}
            </div>
            <div v-if="res?.moved?.length" class="text-body-sm">
              443 要留给旧客户端，这些还没部署的协议换了端口：{{ res.moved.join('、') }}
            </div>
            <div v-if="res?.downloadRemoved" class="text-body-sm">
              公开的下载目录已经移到 /var/backups/。
            </div>
            <div v-if="res?.downloadError" class="text-body-sm text-sy-warn">
              公开的下载目录没有移走：{{ res.downloadError }}
            </div>
            <div class="text-body-sm">
              部署时先备份旧安装，新服务准备好才停掉旧服务，断开几秒。完成之前，对订阅用户的改动送不到这台服务器。
            </div>
          </template>
        </a-alert>
      </template>

      <CredentialsInline
        v-if="promptOpen"
        :relay="server"
        action="继续"
        :loading="busy"
        :error="promptError"
        @submit="onPrompt"
        @cancel="onPromptCancel"
      />
    </div>
    <template #footer>
      <div class="flex justify-end gap-2">
        <a-button @click="open = false">
          {{ step === 'prepared' ? '稍后再说' : '取消' }}
        </a-button>
        <a-button v-if="step === 'found' && !res && !promptOpen" :loading="busy" @click="run(false)">
          重试
        </a-button>
        <a-button v-if="step === 'found' && res?.adoptable && !promptOpen" type="primary" :loading="busy" :disabled="!emailOk" @click="run(true)">
          准备接管
        </a-button>
        <a-button v-if="step === 'prepared'" type="primary" @click="startDeploy">
          开始部署
        </a-button>
      </div>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-alm-details { max-height: 160px; white-space: pre-wrap; }
</style>
