<script setup lang="ts">
import type { SshForm } from '@/utils/relay'
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue'
import NatPortsField from '@/components/servers/NatPortsField.vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import { feedback } from '@/utils/feedback'
import { validateListenPort, validateServerAddress, validateSshHost, validateSshPort, validateSshUser } from '@/utils/relay'
import SshViaSelect from './SshViaSelect.vue'

/**
 * Step 1 of 添加中转机: SSH login details (v0.8 order: 名称 → 服务器地址 | SSH 端口 → 用户名 →
 * 登录方式 → secret; sudo 密码 / 入口地址 / 中转端口 under 高级). Credentials live only in the
 * parent's component state. Slot `via`: below 「连接方式」.
 */
const props = withDefaults(defineProps<{
  /** last probe error code: key_encrypted focuses 私钥密码, sudo_* opens 高级 and focuses sudo */
  errorCode?: string
  /** hide 名称 / 地址 / 入口 / 端口 (credential prompt) */
  credentialsOnly?: boolean
  /** show the 保存凭据 checkbox */
  showSave?: boolean
  /** the record of this machine, when it exists already (left out of 连接方式) */
  selfId?: number
}>(), { errorCode: '', credentialsOnly: false, showSave: true })
const model = defineModel<SshForm>({ required: true })
const emit = defineEmits<{ submit: [] }>()

const touched = ref<Record<string, boolean>>({})
const hostErr = computed(() => touched.value.host ? validateSshHost(model.value.host) : '')
const secretErr = computed(() => {
  if (!touched.value.secret)
    return ''
  if (model.value.authType === 'password')
    return model.value.password ? '' : '请填写 SSH 密码'
  return model.value.privateKey.trim() ? '' : '请粘贴或选择私钥文件'
})
const userErr = computed(() => validateSshUser(model.value.sshUser))
const portErr = computed(() => validateSshPort(model.value.sshPort))
const addrErr = computed(() => validateServerAddress(model.value.serverAddress))
const listenErr = computed(() => (model.value.nat ? '' : validateListenPort(model.value.listenPort)))

const advanced = useTemplateRef<{ open: () => void }>('advanced')
const nonRoot = computed(() => !!model.value.sshUser.trim() && model.value.sshUser.trim() !== 'root')
// a non-root user usually needs sudo: show the sudo field
watch(nonRoot, (v) => {
  if (v)
    advanced.value?.open()
})
onMounted(() => {
  if (nonRoot.value)
    advanced.value?.open()
})

const passphraseRef = useTemplateRef<{ focus: () => void }>('passphraseRef')
const sudoRef = useTemplateRef<{ focus: () => void }>('sudoRef')
watch(() => props.errorCode, async (c) => {
  if (c === 'key_encrypted' || c === 'key_passphrase') {
    model.value.authType = 'key'
    await nextTick()
    passphraseRef.value?.focus()
  }
  else if (c === 'sudo_password' || c === 'sudo_wrong') {
    await nextTick()
    advanced.value?.open()
    await nextTick()
    sudoRef.value?.focus()
  }
}, { immediate: true })

const fileInput = useTemplateRef<HTMLInputElement>('fileInput')
function pickFile() {
  fileInput.value?.click()
}
function onFile(e: Event) {
  const input = e.target as HTMLInputElement
  const f = input.files?.[0]
  input.value = ''
  if (!f)
    return
  if (f.size > 16 * 1024) {
    feedback.message.error('私钥文件过大（最多 16 KB），请确认选的是私钥文件（例如 id_ed25519）')
    return
  }
  const r = new FileReader()
  r.onload = () => { model.value.privateKey = String(r.result ?? '') }
  r.readAsText(f)
}

const formEl = useTemplateRef<{ $el?: Element }>('formEl')
/**
 * Mark the required fields as touched and bring the first invalid one into view (the parent's
 * 「连接服务器」 button lives in the dialog footer, far from the fields). false = none visible.
 */
async function reveal(): Promise<boolean> {
  touched.value = { host: true, secret: true }
  await nextTick()
  const root = formEl.value?.$el
  const item = root instanceof Element ? root.querySelector('.ant-form-item-has-error, .nat-problem') : null
  if (!item)
    return false
  item.scrollIntoView({ block: 'center', behavior: 'smooth' })
  ;(item.matches('.nat-problem') ? item.parentElement! : item).querySelector<HTMLElement>('input, textarea')?.focus({ preventScroll: true })
  return true
}
defineExpose({ reveal })

function submit() {
  touched.value = { host: true, secret: true }
  emit('submit')
}

const authOptions = [
  { label: '密码', value: 'password' },
  { label: '私钥', value: 'key' },
]
const sudoInvalid = computed(() => props.errorCode === 'sudo_password' || props.errorCode === 'sudo_wrong')
</script>

<template>
  <a-form ref="formEl" layout="vertical" autocomplete="off" @submit.prevent="submit">
    <template v-if="!credentialsOnly">
      <a-form-item label="名称" :help="model.name.length > 64 ? '名称最多 64 个字符' : undefined" :validate-status="model.name.length > 64 ? 'error' : undefined">
        <a-input v-model:value="model.name" placeholder="比如：香港 VPS" :maxlength="64" />
      </a-form-item>
      <div class="grid grid-cols-1 sm:grid-cols-[1fr_120px] gap-x-4">
        <a-form-item label="服务器地址" required :validate-status="hostErr ? 'error' : undefined" :help="hostErr || undefined" :extra="hostErr ? undefined : model.nat ? '服务商给你的域名或 IP，不要带端口' : 'VPS 的公网 IP 或域名，不要带端口'">
          <a-input v-model:value="model.host" class="mono" placeholder="例如：203.0.113.7" autofocus @blur="touched.host = true" @press-enter="submit" />
        </a-form-item>
        <a-form-item label="SSH 端口" :validate-status="portErr ? 'error' : undefined" :help="portErr || undefined" :extra="model.nat && !portErr ? '外网的 SSH 端口' : undefined">
          <a-input-number v-model:value="model.sshPort" :min="1" :max="65535" :precision="0" class="w-full!" />
        </a-form-item>
      </div>
      <SshViaSelect v-model:value="model.sshViaId" :self="{ id: selfId, host: model.host, sshPort: model.sshPort }" />
      <slot name="via" />
      <NatPortsField v-model:nat="model.nat" v-model:text="model.natText" :ssh-port="model.sshPort" :touched="touched.host" class="mb-5" />
      <a-form-item label="用户名" :validate-status="userErr ? 'error' : undefined" :help="userErr || undefined">
        <a-input v-model:value="model.sshUser" class="mono" placeholder="root" />
      </a-form-item>
    </template>
    <a-form-item label="登录方式">
      <a-segmented v-model:value="model.authType" :options="authOptions" aria-label="登录方式" />
    </a-form-item>
    <a-form-item v-if="model.authType === 'password'" label="SSH 密码" required :validate-status="secretErr ? 'error' : undefined" :help="secretErr || undefined">
      <a-input-password v-model:value="model.password" autocomplete="new-password" placeholder="VPS 服务商给你的 root 密码" @press-enter="submit" />
    </a-form-item>
    <template v-else>
      <a-form-item label="私钥" required :validate-status="secretErr ? 'error' : undefined" :help="secretErr || undefined" :extra="secretErr ? undefined : '粘贴私钥内容，或者选择私钥文件'">
        <a-textarea v-model:value="model.privateKey" :rows="5" class="mono text-caption!" spellcheck="false" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----&#10;…" />
        <div class="mt-2">
          <a-button size="small" @click="pickFile">
            选择文件
          </a-button>
          <input ref="fileInput" type="file" class="hidden!" @change="onFile">
        </div>
      </a-form-item>
      <a-form-item label="私钥密码（可选）" :validate-status="errorCode === 'key_encrypted' || errorCode === 'key_passphrase' ? 'error' : undefined" :help="errorCode === 'key_encrypted' ? '私钥已加密，需要提供私钥密码' : errorCode === 'key_passphrase' ? '私钥密码不正确' : undefined">
        <a-input-password ref="passphraseRef" v-model:value="model.passphrase" autocomplete="new-password" placeholder="私钥没有设置密码就留空" />
      </a-form-item>
    </template>
    <a-form-item v-if="showSave" class="mb-4" extra="加密保存在本机数据库">
      <a-checkbox v-model:checked="model.saveCredentials">
        保存凭据，方便以后一键升级
      </a-checkbox>
    </a-form-item>
    <AdvancedSection ref="advanced" :storage-key="credentialsOnly ? 'relay-creds' : 'relay-ssh'" :title="credentialsOnly ? '不是 root 账号？' : '高级设置'">
      <a-form-item label="sudo 密码" :class="{ 'mb-0!': credentialsOnly }" :validate-status="sudoInvalid ? 'error' : undefined" :help="sudoInvalid ? 'sudo 密码不对或缺少' : '不是 root 时才需要；用密码登录时通常可以留空'">
        <a-input-password ref="sudoRef" v-model:value="model.sudoPassword" autocomplete="new-password" placeholder="可选" />
      </a-form-item>
      <div v-if="!credentialsOnly" class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item label="入口地址" class="mb-0!" :validate-status="addrErr ? 'error' : undefined" :help="addrErr || '留空 = 服务器地址'">
          <a-input v-model:value="model.serverAddress" class="mono" placeholder="留空 = 服务器地址" />
        </a-form-item>
        <a-form-item v-if="!model.nat" label="中转端口" class="mb-0!" :validate-status="listenErr ? 'error' : undefined" :help="listenErr || '留空 = 随机（20000–60000）'">
          <a-input-number v-model:value="model.listenPort" :min="1024" :max="65535" :precision="0" placeholder="随机" class="w-full!" />
        </a-form-item>
      </div>
    </AdvancedSection>
  </a-form>
</template>
