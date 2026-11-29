<script setup lang="ts">
import { onBeforeUnmount, reactive, ref, watch } from 'vue'
import { ApiError } from '@/api'
import CopyField from '@/components/common/CopyField.vue'
import { useAuthStore } from '@/stores/auth'
import { generatePassword, USERNAME_ERROR, USERNAME_HINT, validUsername } from '@/utils/password'
import StrengthMeter from './StrengthMeter.vue'

/**
 * 创建管理员账号 form (State C of SetupView). Submits itself through the auth store and
 * reports the outcome: done, a token problem (403) or already set up (409).
 */
const props = defineProps<{ token?: string }>()
const emit = defineEmits<{
  done: []
  tokenProblem: [code: 'token_invalid' | 'token_expired']
  alreadySetup: []
}>()

const auth = useAuthStore()

const model = reactive({ username: 'admin', password: '', password2: '' })
const errors = reactive<{ username: string, password: string, password2: string }>({ username: '', password: '', password2: '' })
const general = ref('')
const busy = ref(false)
const showPassword = ref(false)
const generated = ref('')

// ---- 429 countdown ----
const wait = ref(0)
let timer: ReturnType<typeof setInterval> | undefined
function startCountdown(sec: number) {
  wait.value = Math.max(1, Math.ceil(sec))
  clearInterval(timer)
  timer = setInterval(() => {
    wait.value--
    if (wait.value <= 0) {
      clearInterval(timer)
      general.value = ''
    }
  }, 1000)
}
onBeforeUnmount(() => clearInterval(timer))

// clear a field's error as soon as it is edited
watch(() => model.username, () => (errors.username = ''))
watch(() => model.password, (v) => {
  errors.password = ''
  if (generated.value && v !== generated.value)
    generated.value = ''
})
watch(() => model.password2, () => (errors.password2 = ''))

function generate() {
  const pw = generatePassword(16)
  model.password = pw
  model.password2 = pw
  generated.value = pw
  showPassword.value = true
  // re-check what was flagged before: the password errors are gone, the username one may be too
  errors.password = ''
  errors.password2 = ''
  if (errors.username)
    errors.username = validUsername(model.username) ? '' : USERNAME_ERROR
}

function validate(): boolean {
  errors.username = validUsername(model.username) ? '' : USERNAME_ERROR
  errors.password = model.password.length < 8 ? '至少 8 位' : ''
  errors.password2 = model.password2 !== model.password ? '两次输入的密码不一样' : ''
  return !errors.username && !errors.password && !errors.password2
}

/** map the server's 400 text onto the field it is about */
function placeProblem(msg: string) {
  if (msg.includes('用户名'))
    errors.username = msg
  else if (msg.includes('密码'))
    errors.password = msg
  else
    general.value = msg
}

async function submit() {
  general.value = ''
  if (wait.value > 0 || !validate())
    return
  busy.value = true
  try {
    await auth.setup({ username: model.username.trim(), password: model.password, token: props.token || undefined })
    emit('done')
  }
  catch (e) {
    if (!(e instanceof ApiError)) {
      general.value = '创建失败，请重试'
      return
    }
    if (e.status === 0) {
      general.value = '连不上服务器，请确认 Switchyard 正在运行'
    }
    else if (e.status === 400) {
      const msgs = e.problems.length ? e.problems : [e.message]
      msgs.forEach(placeProblem)
    }
    else if (e.status === 403) {
      emit('tokenProblem', e.code === 'token_expired' ? 'token_expired' : 'token_invalid')
    }
    else if (e.status === 409) {
      emit('alreadySetup')
    }
    else if (e.status === 429) {
      const sec = e.retryAfter ?? 60
      general.value = `尝试次数太多，请 ${sec} 秒后再试`
      startCountdown(sec)
    }
    else {
      general.value = e.message
    }
  }
  finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="sy-setup" novalidate @submit.prevent="submit">
    <header class="sy-setup-head">
      <h1 class="text-page sy-setup-title">
        创建管理员账号
      </h1>
      <p class="text-body-sm sy-setup-sub">
        以后用这个账号登录 Switchyard。
      </p>
    </header>

    <div class="sy-field">
      <label for="sy-setup-user" class="sy-label">用户名</label>
      <a-input
        id="sy-setup-user"
        v-model:value="model.username"
        size="large"
        autocomplete="username"
        autocapitalize="off"
        spellcheck="false"
        :status="errors.username ? 'error' : undefined"
        :aria-invalid="!!errors.username"
        aria-describedby="sy-setup-user-hint"
      />
      <div id="sy-setup-user-hint" class="text-caption" :class="errors.username ? 'sy-err' : 'sy-hint'">
        {{ errors.username || USERNAME_HINT }}
      </div>
    </div>

    <div class="sy-field">
      <div class="sy-label-row">
        <label for="sy-setup-pw" class="sy-label">密码</label>
        <a class="text-body-sm" role="button" tabindex="0" @click="generate" @keydown.enter.prevent="generate">帮我生成一个</a>
      </div>
      <a-input-password
        id="sy-setup-pw"
        v-model:value="model.password"
        v-model:icon-visible="showPassword"
        size="large"
        autocomplete="new-password"
        autofocus
        :status="errors.password ? 'error' : undefined"
        :aria-invalid="!!errors.password"
        aria-describedby="sy-setup-pw-hint"
      />
      <StrengthMeter :password="model.password" />
      <div v-if="errors.password || model.password.length < 8" id="sy-setup-pw-hint" class="text-caption" :class="errors.password ? 'sy-err' : 'sy-hint'">
        {{ errors.password || '至少 8 位' }}
      </div>
      <div v-if="generated" class="sy-gen">
        <CopyField label="生成的密码" :value="generated" />
        <div class="text-caption sy-gen-tip">
          请先把它存进密码管理器或记下来
        </div>
      </div>
    </div>

    <div class="sy-field">
      <label for="sy-setup-pw2" class="sy-label">确认密码</label>
      <a-input-password
        id="sy-setup-pw2"
        v-model:value="model.password2"
        v-model:icon-visible="showPassword"
        size="large"
        autocomplete="new-password"
        :status="errors.password2 ? 'error' : undefined"
        :aria-invalid="!!errors.password2"
      />
      <div v-if="errors.password2" class="text-caption sy-err">
        {{ errors.password2 }}
      </div>
    </div>

    <a-alert v-if="general" type="error" show-icon :title="wait > 0 ? `尝试次数太多，请 ${wait} 秒后再试` : general" />

    <a-button type="primary" html-type="submit" size="large" block :loading="busy" :disabled="wait > 0">
      创建账号并进入
    </a-button>
  </form>
</template>

<style scoped>
.sy-setup {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.sy-setup-head {
  margin-bottom: 4px;
  text-align: center;
}
.sy-setup-title {
  margin: 0 0 4px;
  color: var(--sy-fg);
}
.sy-setup-sub {
  margin: 0;
  color: var(--sy-muted);
}
.sy-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sy-label-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
}
.sy-label {
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-hint {
  color: var(--sy-faint);
}
.sy-err {
  color: var(--sy-bad);
}
.sy-gen {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 4px;
}
.sy-gen-tip {
  color: var(--sy-warn);
}
</style>
