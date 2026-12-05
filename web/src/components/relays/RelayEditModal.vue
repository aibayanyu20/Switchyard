<script setup lang="ts">
import type { Relay, RelayAuthType, RelayCredentials, RelayProbeResponse, RelayUpdateInput } from '@/api/types'
import type { SshForm } from '@/utils/relay'
import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { ApiError, relaysApi } from '@/api'
import { useRelaysStore } from '@/stores/relays'
import { feedback } from '@/utils/feedback'
import { credentialsOf, emptySshForm, formatFingerprint, keptNodesNotice, validateServerAddress, validateSshHost, validateSshPort, validateSshUser } from '@/utils/relay'
import { askAgain } from '@/utils/sshCredentials'
import { sshViaLost, sshViaUsers } from '@/utils/sshVia'
import CredentialsInline from './CredentialsInline.vue'
import RelayErrorAlert from './RelayErrorAlert.vue'
import SshViaSelect from './SshViaSelect.vue'
import WizardSshStep from './WizardSshStep.vue'

/** 编辑中转机: SSH details, 连接方式, 入口地址, enabled, stored credentials, 重新信任指纹. */
const props = defineProps<{ relay: Relay | null }>()
const open = defineModel<boolean>('open', { required: true })

const relaysStore = useRelaysStore()
const model = reactive({ name: '', host: '', sshPort: 22, sshUser: 'root', authType: 'password' as RelayAuthType, serverAddress: '', sshViaId: 0, enabled: true, saveCredentials: false })
/** replacement credentials (only sent when filled) */
const cred = ref<SshForm>(emptySshForm())
const saving = ref(false)
const error = ref('')
const retrusting = ref(false)
const newFp = ref<string | null>(null)
const probeErr = shallowRef<Extract<RelayProbeResponse, { ok: false }> | null>(null)
/** the last probe went through another server */
const probeVia = ref(false)
// 重新信任指纹 inline credentials — declared before the immediate watch below (TDZ)
const promptOpen = ref(false)
const promptError = ref('')
const promptCreds = shallowRef<RelayCredentials | null>(null)

watch(open, (v) => {
  const r = props.relay
  cred.value = emptySshForm()
  error.value = ''
  newFp.value = null
  probeErr.value = null
  promptOpen.value = false
  promptError.value = ''
  promptCreds.value = null
  if (!v || !r)
    return
  Object.assign(model, { name: r.name, host: r.host, sshPort: r.sshPort, sshUser: r.sshUser, authType: r.authType, serverAddress: r.serverAddress, sshViaId: r.sshViaId ?? 0, enabled: r.enabled, saveCredentials: r.hasCredentials })
  cred.value.authType = r.authType
  cred.value.sshUser = r.sshUser
}, { immediate: true })
watch(() => model.authType, (t) => { cred.value.authType = t })

const problem = computed(() =>
  (model.name.trim().length === 0 || model.name.trim().length > 64 ? '名称需要 1–64 个字符' : '')
  || validateSshHost(model.host)
  || validateSshPort(model.sshPort)
  || validateSshUser(model.sshUser)
  || validateServerAddress(model.serverAddress))
const newCreds = computed<RelayCredentials>(() => credentialsOf(cred.value))
const hasNewCreds = computed(() => !!(newCreds.value.password || newCreds.value.privateKey))
const needCreds = computed(() => model.saveCredentials && !props.relay?.hasCredentials && !hasNewCreds.value)
/** servers connected through this one that this edit cuts off */
const cutOff = computed(() => {
  const r = props.relay
  return r && sshViaLost(r, model, hasNewCreds.value) ? sshViaUsers(relaysStore.relays, r.id) : []
})

async function save() {
  const r = props.relay
  if (!r || problem.value || needCreds.value)
    return
  const input: RelayUpdateInput = {
    name: model.name.trim(),
    host: model.host.trim(),
    sshPort: model.sshPort,
    sshUser: model.sshUser.trim(),
    authType: model.authType,
    serverAddress: model.serverAddress.trim(),
    enabled: model.enabled,
  }
  if (model.sshViaId !== (r.sshViaId ?? 0))
    input.sshViaId = model.sshViaId || null
  if (!model.saveCredentials && r.hasCredentials)
    input.saveCredentials = false
  else if (model.saveCredentials && hasNewCreds.value) {
    input.saveCredentials = true
    input.credentials = newCreds.value
  }
  saving.value = true
  error.value = ''
  try {
    const res = await relaysApi.update(r.id, input)
    relaysStore.upsert(res.relay)
    open.value = false
    if (res.keptNodeNames?.length)
      feedback.message.warning(keptNodesNotice(res.keptNodeNames), 8)
  }
  catch (e) {
    error.value = e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e)
  }
  finally {
    saving.value = false
  }
}

// ---- 重新信任指纹 (v0.18: SSH credentials asked inline under the fingerprint; state declared above) ----

async function retrust(c: RelayCredentials | null = promptCreds.value) {
  const r = props.relay
  if (!r)
    return
  retrusting.value = true
  probeErr.value = null
  probeVia.value = !!model.sshViaId
  try {
    const res = await relaysApi.probe({ relayId: r.id, retrust: true, sshViaId: model.sshViaId || null, ...(c ? { credentials: c } : hasNewCreds.value ? { credentials: newCreds.value } : {}) })
    promptOpen.value = false
    if (res.ok)
      newFp.value = res.fingerprint
    else probeErr.value = res
  }
  catch (e) {
    if (e instanceof ApiError && e.code === 'credentials_required') {
      const next = askAgain(promptOpen.value, e.message)
      promptError.value = next.error
      promptOpen.value = next.asking
    }
    else {
      promptOpen.value = false
      probeErr.value = { ok: false, code: e instanceof ApiError ? e.code : '', error: e instanceof Error ? e.message : String(e) }
    }
  }
  finally {
    retrusting.value = false
  }
}
function onPromptCancel() {
  promptOpen.value = false
  promptError.value = ''
}
function onPrompt(c: RelayCredentials) {
  promptCreds.value = c
  void retrust(c)
}
async function confirmFp() {
  const r = props.relay
  if (!r || !newFp.value)
    return
  try {
    const res = await relaysApi.update(r.id, { hostKeyFingerprint: newFp.value })
    relaysStore.upsert(res.relay)
    newFp.value = null
  }
  catch {}
}
</script>

<template>
  <a-modal
    v-model:open="open"
    :title="`编辑中转机 · ${relay?.name ?? ''}`"
    :width="640"
    ok-text="保存"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !!problem || needCreds }"
    :mask-closable="false"
    destroy-on-hidden
    @ok="save"
  >
    <a-form v-if="relay" layout="vertical" class="mt-3" autocomplete="off">
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item label="名称" required>
          <a-input v-model:value="model.name" :maxlength="64" />
        </a-form-item>
        <a-form-item label="启用" extra="停用后不再定时检测；经由它的节点仍然经由它（不会改走直连）。">
          <a-switch v-model:checked="model.enabled" />
        </a-form-item>
      </div>
      <div class="grid grid-cols-1 sm:grid-cols-[1fr_110px_140px] gap-x-4">
        <a-form-item label="服务器地址" :validate-status="validateSshHost(model.host) ? 'error' : undefined" :help="validateSshHost(model.host) || undefined">
          <a-input v-model:value="model.host" class="mono" />
        </a-form-item>
        <a-form-item label="SSH 端口">
          <a-input-number v-model:value="model.sshPort" :min="1" :max="65535" :precision="0" class="w-full!" />
        </a-form-item>
        <a-form-item label="用户名" :validate-status="validateSshUser(model.sshUser) ? 'error' : undefined">
          <a-input v-model:value="model.sshUser" class="mono" />
        </a-form-item>
      </div>
      <SshViaSelect v-model:value="model.sshViaId" :self="{ id: relay.id, host: model.host, sshPort: model.sshPort }" />
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item label="登录方式">
          <a-radio-group v-model:value="model.authType" option-type="button">
            <a-radio-button value="password">
              密码
            </a-radio-button>
            <a-radio-button value="key">
              私钥
            </a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item label="入口地址" :validate-status="validateServerAddress(model.serverAddress) ? 'error' : undefined" :help="validateServerAddress(model.serverAddress) || undefined" :extra="validateServerAddress(model.serverAddress) ? undefined : '留空 = 服务器地址'">
          <a-input v-model:value="model.serverAddress" class="mono" placeholder="留空 = 服务器地址" />
        </a-form-item>
      </div>
      <div class="text-caption color-ant-text-tertiary -mt-2 mb-3">
        中转端口 <span class="mono">{{ relay.listenPort }}</span> 只能在「重新部署」时修改。
      </div>

      <a-form-item label="SSH 凭据" class="mb-2">
        <a-popconfirm
          v-if="relay.hasCredentials && model.saveCredentials"
          title="删除已保存的 SSH 凭据？"
          description="之后升级、卸载时需要重新输入密码。"
          ok-text="删除"
          @confirm="model.saveCredentials = false"
        >
          <a-checkbox :checked="true">
            保存 SSH 凭据以便一键升级/卸载
          </a-checkbox>
        </a-popconfirm>
        <a-checkbox v-else v-model:checked="model.saveCredentials">
          保存 SSH 凭据以便一键升级/卸载
        </a-checkbox>
        <div class="text-caption color-ant-text-tertiary mt-1">
          {{ relay.hasCredentials ? (model.saveCredentials ? '已加密保存。下面填写新的凭据会替换它。' : '保存后会删除已保存的凭据。') : '默认不保存：之后升级、卸载时需要重新输入密码。勾选后加密保存在本机数据库里。' }}
        </div>
      </a-form-item>
      <div v-if="model.saveCredentials" class="sy-cred">
        <WizardSshStep v-model="cred" credentials-only :show-save="false" />
        <div v-if="needCreds" class="text-body-sm color-ant-warning">
          请填写要保存的密码或私钥
        </div>
      </div>

      <a-form-item label="主机指纹" class="mt-3 mb-0">
        <div class="flex flex-wrap items-center gap-2">
          <code class="mono text-caption break-all">{{ formatFingerprint(relay.hostKeyFingerprint) }}</code>
          <a-button size="small" :loading="retrusting" :disabled="promptOpen" @click="retrust(null)">
            重新信任指纹
          </a-button>
        </div>
        <div class="text-caption color-ant-text-tertiary mt-1">
          服务器重装系统后指纹会变，这时需要重新信任。
        </div>
      </a-form-item>
      <CredentialsInline
        v-if="promptOpen"
        class="mt-2"
        :relay="relay"
        action="连接"
        :show-save="false"
        :loading="retrusting"
        :error="promptError"
        @submit="onPrompt"
        @cancel="onPromptCancel"
      />
      <a-alert v-if="newFp" type="warning" show-icon class="mt-2" title="服务器现在的指纹">
        <template #description>
          <div class="grid gap-2">
            <code class="mono text-caption break-all">{{ formatFingerprint(newFp) }}</code>
            <div v-if="newFp === relay.hostKeyFingerprint" class="text-body-sm">
              与已信任的指纹一致，无需修改。
            </div>
            <div v-else>
              <a-button size="small" type="primary" @click="confirmFp">
                信任这个指纹
              </a-button>
            </div>
          </div>
        </template>
      </a-alert>
      <RelayErrorAlert v-if="probeErr" class="mt-2" :code="probeErr.code" :error="probeErr.error" :hint="probeErr.hint" :via="probeVia" :self-id="relay.id" />
      <a-alert
        v-if="cutOff.length"
        type="warning"
        show-icon
        class="mt-3"
        :title="`「${cutOff.join('、')}」正经由这台服务器连接`"
        description="这样保存后，这台服务器会没有可用的登录信息，它们就连不上了，直到在这里重新保存 SSH 凭据并信任指纹。"
      />
      <a-alert v-if="error" type="error" show-icon :title="error" class="mt-3" />
    </a-form>
  </a-modal>
</template>

<style scoped>
.sy-cred {
  padding: 12px 14px 4px;
  border: 1px dashed var(--sy-line);
  border-radius: 10px;
}
</style>
