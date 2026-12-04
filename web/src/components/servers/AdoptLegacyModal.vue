<script setup lang="ts">
import type { AdoptResponse, Relay, RelayCredentials } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { ApiError, relaysApi, serverExtrasApi } from '@/api'
import CredentialsInline from '@/components/relays/CredentialsInline.vue'
import RelayErrorAlert from '@/components/relays/RelayErrorAlert.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useRelaysStore } from '@/stores/relays'
import { formatTime } from '@/utils/format'
import { legacyBlockedText, legacyKindText } from '@/utils/servers'
import { askAgain } from '@/utils/sshCredentials'

/**
 * 接管旧安装 (v0.10): detect an old Trojan-script install over SSH → show what was found →
 * (adoptable) ask for the ACME email and prepare the takeover (trojan-domain inbound on 443 +
 * one 旧客户端 subscriber per old password) → the parent starts the deploy with adoptLegacy.
 */
const props = defineProps<{ server: Relay | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ deploy: [server: Relay] }>()
const relaysStore = useRelaysStore()

type Step = 'detect' | 'found' | 'prepared'
const step = ref<Step>('detect')
const busy = ref(false)
const res = ref<AdoptResponse | null>(null)
const error = ref<{ code: string, error: string, hint: string } | null>(null)
const email = ref('')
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
  email.value = ''
  held.value = null
  promptOpen.value = false
  promptError.value = ''
  void run(false)
})

async function run(apply: boolean) {
  const s = props.server
  if (!s)
    return
  pendingApply = apply
  busy.value = true
  error.value = null
  try {
    const r = await serverExtrasApi.adopt(s.id, { apply, ...(apply ? { acmeEmail: email.value.trim() } : {}), ...(held.value ? { credentials: held.value } : {}) })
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
const emailOk = computed(() => /^[\w.%+-]{1,64}@[a-z0-9.-]{1,190}\.[a-z]{2,24}$/i.test(email.value.trim()))
const certText = computed(() => (legacy.value?.certNotAfter ? formatTime(new Date(legacy.value.certNotAfter * 1000).toISOString()) : ''))

function startDeploy() {
  if (!props.server)
    return
  open.value = false
  emit('deploy', props.server)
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
          <a-descriptions-item v-if="legacy.owner" label="占用 443 的程序">
            <span class="mono">{{ legacy.owner }}</span>
          </a-descriptions-item>
        </a-descriptions>
        <pre v-if="legacy.details" class="code-view sy-alm-details">{{ legacy.details }}</pre>

        <a-alert v-if="res && !res.adoptable" type="info" show-icon :title="legacyBlockedText(legacy.kind, false)" />

        <template v-else-if="step === 'found'">
          <div class="text-body-sm text-sy-muted">
            接管后：旧服务先备份再停掉，换成 Switchyard 管理的「Trojan · 自己的域名」（443 端口，带伪装站）。
            每个旧密码会变成一个订阅用户「旧客户端」，只能用这台服务器，原来的客户端不用改就能继续用。部署失败会自动恢复旧服务。
          </div>
          <a-form layout="vertical" @submit.prevent>
            <a-form-item label="邮箱" extra="重新申请证书用" class="mb-0!">
              <a-input v-model:value="email" placeholder="you@example.com" :status="email && !emailOk ? 'error' : undefined" />
            </a-form-item>
          </a-form>
        </template>

        <a-alert v-else-if="step === 'prepared'" type="success" show-icon title="已准备好，开始部署即可完成接管">
          <template #description>
            <div v-if="res?.created?.length" class="text-body-sm">
              已创建订阅用户：{{ res.created.join('、') }}
            </div>
            <div class="text-body-sm">
              部署时会备份旧安装到 /var/backups/，然后停掉旧服务。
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
