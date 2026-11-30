<script setup lang="ts">
import type { SetupView } from '@/utils/authFlow'
import { CheckCircleFilled, LockOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError } from '@/api'
import SetupForm from '@/components/auth/SetupForm.vue'
import SetupLinkHelp from '@/components/auth/SetupLinkHelp.vue'
import BackupRestore from '@/components/system/BackupRestore.vue'
import AuthShell from '@/components/ui/AuthShell.vue'
import { useAuthStore } from '@/stores/auth'
import { setupViewFromCheck, setupViewFromCheckError, setupViewFromState } from '@/utils/authFlow'

/**
 * First-run setup. A: needs the installer's link (no / invalid token) · B: link expired ·
 * C: the form · D: already set up (409, or a token link opened after setup).
 * From C, 「从备份恢复」 restores a .sybak instead of creating an account (same token).
 */
const auth = useAuthStore()
const router = useRouter()
const view = ref<SetupView>('checking')
/** the setup token, kept in memory only (stripped from the address bar) */
const token = ref('')
const rechecking = ref(false)
/** view C: the 从备份恢复 path instead of the account form */
const restoring = ref(false)
/**
 * a restore was staged: the setup link is used up, so creating an account is no longer
 * possible — only the restart (BackupRestore shows how) finishes it
 */
const staged = ref(false)

function readTokenFromUrl(): string {
  const params = new URLSearchParams(window.location.search)
  const t = params.get('token')?.trim() ?? ''
  if (params.has('token')) {
    params.delete('token')
    const q = params.toString()
    // replaceState keeps vue-router's history.state; the router's own route still has the token, which is fine
    window.history.replaceState(window.history.state, '', `${window.location.pathname}${q ? `?${q}` : ''}${window.location.hash}`)
  }
  return t
}

// 429 on the token check: stay on 'need' and count down (never show the form for an unconfirmed token)
const wait = ref(0)
let timer: ReturnType<typeof setInterval> | undefined
function startCountdown(sec: number) {
  wait.value = Math.max(1, Math.ceil(sec))
  clearInterval(timer)
  timer = setInterval(() => {
    wait.value--
    if (wait.value <= 0)
      clearInterval(timer)
  }, 1000)
}
onBeforeUnmount(() => clearInterval(timer))

async function resolve(opts: { recheck?: boolean } = {}) {
  const fromUrl = readTokenFromUrl()
  // a recheck without a freshly pasted link must not resend a token already known to be bad
  if (fromUrl || opts.recheck)
    token.value = fromUrl
  let st
  try {
    st = await auth.refresh()
  }
  catch {
    view.value = 'offline'
    return
  }
  const next = setupViewFromState(st, token.value)
  if (next === 'home') {
    await router.replace('/')
    return
  }
  if (next === 'login') {
    await router.replace('/login')
    return
  }
  if (next !== 'check') {
    view.value = next
    return
  }
  try {
    view.value = setupViewFromCheck(await auth.setupCheck(token.value))
  }
  catch (e) {
    const v = setupViewFromCheckError(e instanceof ApiError ? e.status : -1)
    if (v === 'throttled') {
      startCountdown(e instanceof ApiError ? (e.retryAfter ?? 60) : 60)
      view.value = 'need'
    }
    else {
      view.value = v
    }
  }
}

async function recheck() {
  if (wait.value > 0)
    return
  rechecking.value = true
  try {
    await resolve({ recheck: true })
  }
  finally {
    rechecking.value = false
  }
}

onMounted(() => void resolve())

function onTokenProblem(code: 'token_invalid' | 'token_expired') {
  if (staged.value)
    return // the token was used by the staged restore: keep its restart instructions
  restoring.value = false
  view.value = code === 'token_expired' ? 'expired' : 'need'
}

async function onDone() {
  await router.replace({ path: '/', query: { welcome: '1' } })
}

const steps = computed(() => view.value === 'form' && !restoring.value ? ['创建账号', '开始使用'] : undefined)

function onClaimed() {
  restoring.value = false
  view.value = 'claimed'
}
</script>

<template>
  <AuthShell :steps="steps" :current="0">
    <div v-if="view === 'checking'" class="sy-setup-wait">
      <a-spin />
    </div>

    <div v-else-if="view === 'form' && restoring" class="sy-setup-restore">
      <header class="sy-setup-head">
        <h1 class="text-page sy-setup-title">
          从备份恢复
        </h1>
        <p class="text-body-sm sy-setup-body">
          从另一台 Switchyard 搬过来？用它导出的 .sybak 备份恢复全部数据，之后用备份里的管理员账号登录。
        </p>
      </header>
      <BackupRestore :setup-token="token" @token-problem="onTokenProblem" @already-setup="onClaimed" @staged="staged = true" />
      <p v-if="staged" class="text-caption sy-setup-note">
        设置链接已经用于这次恢复，不能再创建新账号；恢复在 Switchyard 重启后生效。
      </p>
      <a v-else class="text-body-sm sy-setup-switch" role="button" tabindex="0" @click="restoring = false" @keydown.enter.prevent="restoring = false">
        不恢复了，创建新账号
      </a>
    </div>

    <template v-else-if="view === 'form'">
      <SetupForm
        :token="token || undefined"
        @done="onDone"
        @token-problem="onTokenProblem"
        @already-setup="view = 'claimed'"
      />
      <div class="sy-setup-alt">
        <span class="text-caption sy-setup-note">从另一台 Switchyard 搬过来？</span>
        <a class="text-body-sm" role="button" tabindex="0" @click="restoring = true" @keydown.enter.prevent="restoring = true">从备份恢复</a>
      </div>
    </template>

    <div v-else-if="view === 'need' || view === 'expired'" class="sy-setup-state">
      <span class="sy-setup-icon sy-tone-info" aria-hidden="true">
        <LockOutlined />
      </span>
      <h1 class="text-page sy-setup-title">
        {{ view === 'expired' ? '设置链接已过期' : '需要安装时给出的设置链接' }}
      </h1>
      <p class="text-body-sm sy-setup-body">
        为了防止别人抢先设置，首次设置必须用安装完成时终端里显示的链接打开。
      </p>
      <SetupLinkHelp mode="setup" />
      <a-alert v-if="wait > 0" type="warning" show-icon :title="`尝试次数太多，请 ${wait} 秒后再试`" />
      <a-button block size="large" :loading="rechecking" :disabled="wait > 0" @click="recheck">
        我已运行，重新检查
      </a-button>
      <p class="text-caption sy-setup-note">
        拿到链接后，把它粘贴到浏览器地址栏打开即可。
      </p>
    </div>

    <div v-else-if="view === 'claimed'" class="sy-setup-state">
      <span class="sy-setup-icon sy-tone-ok" aria-hidden="true">
        <CheckCircleFilled />
      </span>
      <h1 class="text-page sy-setup-title">
        管理员账号已经创建好了
      </h1>
      <p class="text-body-sm sy-setup-body">
        这个设置链接已经用过，直接登录即可。
      </p>
      <p class="text-caption sy-setup-note">
        不记得创建过？可以在服务器上运行 sudo switchyard admin-password 重新设置账号密码。
      </p>
      <a-button type="primary" block size="large" @click="router.replace('/login')">
        去登录
      </a-button>
    </div>

    <div v-else class="sy-setup-state">
      <h1 class="text-page sy-setup-title">
        连不上 Switchyard 服务
      </h1>
      <p class="text-body-sm sy-setup-body">
        检查服务是否在运行：sudo systemctl status switchyard（Docker：docker compose ps）
      </p>
      <a-button type="primary" block size="large" :loading="rechecking" @click="recheck">
        重试
      </a-button>
    </div>

    <template v-if="view === 'form' && !restoring" #footer>
      忘了密码可以在服务器上运行 switchyard admin-password 重置
    </template>
  </AuthShell>
</template>

<style scoped>
.sy-setup-wait {
  display: grid;
  place-items: center;
  min-height: 200px;
}
.sy-setup-state {
  display: flex;
  flex-direction: column;
  gap: 16px;
  text-align: center;
}
.sy-setup-icon {
  align-self: center;
  display: grid;
  place-items: center;
  width: 56px;
  height: 56px;
  border-radius: 999px;
  background: var(--tone-soft);
  color: var(--tone);
  font-size: 26px;
}
.sy-setup-title {
  margin: 0;
  color: var(--sy-fg);
}
.sy-setup-body {
  margin: 0;
  color: var(--sy-muted);
}
.sy-setup-note {
  margin: 0;
  color: var(--sy-faint);
}
.sy-setup-restore {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.sy-setup-head {
  text-align: center;
}
.sy-setup-head .sy-setup-title {
  margin-bottom: 4px;
}
.sy-setup-switch {
  align-self: center;
}
.sy-setup-alt {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  align-items: baseline;
  gap: 4px 8px;
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid var(--sy-line);
}
</style>
