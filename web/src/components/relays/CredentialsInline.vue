<script setup lang="ts">
import type { Relay, RelayCredentials } from '@/api/types'
import type { SshForm } from '@/utils/relay'
import { KeyOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { credentialsOf } from '@/utils/relay'
import { isExitServer } from '@/utils/servers'
import { credentialsFormFor, credentialsIntro, credentialsReady } from '@/utils/sshCredentials'
import WizardSshStep from './WizardSshStep.vue'

/**
 * v0.18: asks for SSH credentials inline (no modal on top) when an action returned
 * credentials_required. The parent shows it with v-if; the values live only in this
 * component's state and are gone when it unmounts.
 */
const props = withDefaults(defineProps<{
  relay: Relay | null
  /** text of the continue button, e.g. 部署 */
  action?: string
  loading?: boolean
  /** error of the last attempt */
  error?: string
  errorCode?: string
  /** show 保存凭据 (off where saving is handled elsewhere) */
  showSave?: boolean
}>(), { action: '继续', loading: false, error: '', errorCode: '', showSave: true })
const emit = defineEmits<{ submit: [credentials: RelayCredentials, save: boolean], cancel: [] }>()

const form = ref<SshForm>(credentialsFormFor(props.relay))
watch(() => props.relay?.id, () => { form.value = credentialsFormFor(props.relay) })

const intro = computed(() => credentialsIntro(!!props.relay && isExitServer(props.relay)))
const ready = computed(() => credentialsReady(form.value))

function submit() {
  if (ready.value && !props.loading)
    emit('submit', credentialsOf(form.value), props.showSave && form.value.saveCredentials)
}
</script>

<template>
  <div class="sy-cred-inline" role="group" aria-label="输入 SSH 凭据">
    <div class="sy-row items-center gap-2 font-medium mb-1">
      <KeyOutlined class="color-ant-primary" />
      <span>输入 SSH 凭据</span>
    </div>
    <div class="text-body-sm text-sy-muted mb-3">
      {{ intro }}<template v-if="relay">
        登录 <span class="mono break-all">{{ relay.sshUser }}@{{ relay.host }}:{{ relay.sshPort }}</span>{{ relay.sshViaName ? `（经由 ${relay.sshViaName} 连接）` : '' }}
      </template>
    </div>
    <a-alert v-if="error" type="error" show-icon :title="error" class="mb-3" />
    <WizardSshStep v-model="form" credentials-only :show-save="showSave" :error-code="errorCode" @submit="submit" />
    <div class="flex flex-wrap justify-end gap-2 mt-1">
      <a-button :disabled="loading" @click="emit('cancel')">
        取消
      </a-button>
      <a-button type="primary" :loading="loading" :disabled="!ready" @click="submit">
        {{ action }}
      </a-button>
    </div>
  </div>
</template>

<style scoped>
.sy-cred-inline {
  padding: 14px 16px 12px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
</style>
