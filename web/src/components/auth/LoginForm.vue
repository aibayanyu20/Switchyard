<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useTemplateRef } from 'vue'
import { ApiError } from '@/api'
import { useAuthStore } from '@/stores/auth'
import { readLastUser } from '@/utils/authFlow'
import SetupLinkHelp from './SetupLinkHelp.vue'

/** 登录 Switchyard. Errors stay inline (never a toast); 429 counts down. Emits done after login. */
const emit = defineEmits<{ done: [] }>()

const auth = useAuthStore()
const username = ref(readLastUser())
const password = ref('')
const error = ref('')
const busy = ref(false)
const forgotOpen = ref(false)
const pwInput = useTemplateRef<{ focus: () => void }>('pwInput')

onMounted(() => pwInput.value?.focus())

const wait = ref(0)
let timer: ReturnType<typeof setInterval> | undefined
function startCountdown(sec: number) {
  wait.value = Math.max(1, Math.ceil(sec))
  clearInterval(timer)
  timer = setInterval(() => {
    wait.value--
    if (wait.value <= 0) {
      clearInterval(timer)
      error.value = ''
    }
  }, 1000)
}
onBeforeUnmount(() => clearInterval(timer))

async function submit() {
  if (wait.value > 0 || busy.value)
    return
  if (!password.value) {
    error.value = '请输入密码'
    return
  }
  error.value = ''
  busy.value = true
  try {
    const user = username.value.trim()
    await auth.login(user, password.value)
    emit('done')
  }
  catch (e) {
    if (e instanceof ApiError && e.status === 429) {
      startCountdown(e.retryAfter ?? 60)
      error.value = 'throttled'
    }
    else if (e instanceof ApiError && e.status === 401) {
      error.value = '用户名或密码不对'
      password.value = ''
      pwInput.value?.focus()
    }
    else if (e instanceof ApiError && e.status === 0) {
      error.value = '连不上服务器，请确认 Switchyard 正在运行'
    }
    else {
      error.value = e instanceof ApiError ? e.message : '登录失败，请重试'
    }
  }
  finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="sy-login" novalidate @submit.prevent="submit">
    <h1 class="text-page sy-login-title">
      登录 Switchyard
    </h1>

    <div class="sy-field">
      <label for="sy-login-user" class="sy-label">用户名</label>
      <a-input id="sy-login-user" v-model:value="username" size="large" autocomplete="username" autocapitalize="off" spellcheck="false" />
    </div>
    <div class="sy-field">
      <label for="sy-login-pw" class="sy-label">密码</label>
      <a-input-password id="sy-login-pw" ref="pwInput" v-model:value="password" size="large" autocomplete="current-password" />
    </div>

    <a-alert
      v-if="error"
      type="error"
      show-icon
      role="alert"
      :title="error === 'throttled' ? `尝试次数太多，请 ${wait} 秒后再试` : error"
    />

    <a-button type="primary" html-type="submit" size="large" block :loading="busy" :disabled="wait > 0">
      登录
    </a-button>

    <div class="sy-login-forgot">
      <a role="button" tabindex="0" class="text-body-sm" :aria-expanded="forgotOpen" @click="forgotOpen = !forgotOpen" @keydown.enter.prevent="forgotOpen = !forgotOpen">忘记密码？</a>
    </div>
    <SetupLinkHelp v-if="forgotOpen" mode="reset" />
  </form>
</template>

<style scoped>
.sy-login {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.sy-login-title {
  margin: 0 0 4px;
  text-align: center;
  color: var(--sy-fg);
}
.sy-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sy-label {
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-login-forgot {
  text-align: center;
}
</style>
