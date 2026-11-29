<script setup lang="ts">
import type { Relay, RelayCredentials } from '@/api/types'
import type { SshForm } from '@/utils/relay'
import { computed, ref, watch } from 'vue'
import { credentialsOf, emptySshForm } from '@/utils/relay'
import { isExitServer } from '@/utils/servers'
import WizardSshStep from './WizardSshStep.vue'

/**
 * Asks for SSH credentials when an action returned credentials_required (nothing saved).
 * The values stay in this component's state only and are cleared on close.
 */
const props = withDefaults(defineProps<{
  relay: Relay | null
  /** what the credentials are for, e.g. 重新部署 */
  action?: string
  loading?: boolean
  /** error of the last attempt */
  error?: string
  errorCode?: string
}>(), { action: '继续', loading: false, error: '', errorCode: '' })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ submit: [credentials: RelayCredentials, save: boolean] }>()

const form = ref<SshForm>(emptySshForm())
watch(open, (v) => {
  const f = emptySshForm()
  if (v && props.relay) {
    f.authType = props.relay.authType
    f.sshUser = props.relay.sshUser
    f.host = props.relay.host
  }
  form.value = f
}, { immediate: true })

/** 我的服务器 (exit protocols) vs 中转机 wording */
const what = computed(() => (props.relay && isExitServer(props.relay) ? '服务器' : '中转机'))
const ready = computed(() => form.value.authType === 'password' ? !!form.value.password : !!form.value.privateKey.trim())

function submit() {
  if (ready.value)
    emit('submit', credentialsOf(form.value), form.value.saveCredentials)
}
</script>

<template>
  <a-modal
    v-model:open="open"
    :title="`输入 SSH 凭据 · ${relay?.name ?? ''}`"
    :ok-text="action"
    :confirm-loading="loading"
    :ok-button-props="{ disabled: !ready }"
    :mask-closable="false"
    destroy-on-hidden
    @ok="submit"
  >
    <div class="text-body-sm color-ant-text-secondary mb-3">
      面板没有保存这台{{ what }}的 SSH 凭据，请再输入一次（登录 <span class="mono">{{ relay?.sshUser }}@{{ relay?.host }}:{{ relay?.sshPort }}</span>）。
    </div>
    <a-alert v-if="error" type="error" show-icon :title="error" class="mb-3" />
    <WizardSshStep v-model="form" credentials-only :error-code="errorCode" @submit="submit" />
  </a-modal>
</template>
