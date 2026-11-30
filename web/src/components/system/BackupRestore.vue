<script setup lang="ts">
import type { BackupPendingRestore } from '@/api/types'
import type { RestoreEvent, RestorePhase } from '@/utils/backup'
import { CheckCircleFilled, CloseCircleFilled, FileOutlined, LoadingOutlined, WarningFilled } from '@antdv-next/icons'
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { ApiError, backupApi } from '@/api'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useUiStore } from '@/stores/ui'
import {
  BACKUP_EXT,
  backupError,
  checkBackupFile,
  fileSizeText,
  initialRestore,
  isAfterRestore,
  isBusyPhase,
  manifestRows,
  pendingRestoreText,
  restartCommand,
  restorePhaseText,
  restoreStep,
} from '@/utils/backup'
import { confirm } from '@/utils/feedback'

/**
 * 从备份恢复: pick a .sybak + its password → 检查备份 (manifest) → options + the current admin
 * password → 恢复 → follow the restart and reload into /login. A restore staged without a
 * restart stays pending: shown here with 取消恢复. With `setupToken` it is the first-run path
 * (SetupView): /auth/setup/{inspect,restore}, no options (the account always comes from the
 * backup); `staged` tells SetupView the setup link is used up.
 */
const props = defineProps<{ setupToken?: string }>()
const emit = defineEmits<{
  tokenProblem: [code: 'token_invalid' | 'token_expired']
  alreadySetup: []
  staged: []
}>()

const setupMode = computed(() => props.setupToken !== undefined)
const ui = useUiStore()

const st = ref(initialRestore())
function dispatch(ev: RestoreEvent) {
  st.value = restoreStep(st.value, ev)
}

const file = shallowRef<File | null>(null)
const password = ref('')
const adminPassword = ref('')
const fileError = ref('')
const opts = reactive({ keepLocal: true, keepAccount: true })
const inputRef = useTemplateRef<HTMLInputElement>('fileInput')

const phase = computed(() => st.value.phase)
const busy = computed(() => isBusyPhase(phase.value))
const locked = computed(() => busy.value || isAfterRestore(phase.value))
const inspect = computed(() => st.value.inspect)
const rows = computed(() => inspect.value ? manifestRows(inspect.value.manifest) : [])
const backupAccount = computed(() => setupMode.value || !opts.keepAccount)
const errorOn = (f: string) => st.value.error && st.value.errorField === f ? st.value.error : ''
const passwordError = computed(() => errorOn('password'))
const adminPasswordError = computed(() => errorOn('adminPassword'))
const fileProblem = computed(() => fileError.value || errorOn('file'))
const generalError = computed(() => st.value.error && !['password', 'file', 'adminPassword'].includes(st.value.errorField) ? st.value.error : '')

// ---- a restore staged earlier (manual restart, or another browser) ----
const pending = ref<BackupPendingRestore | null>(null)
const pendingText = computed(() => pendingRestoreText(pending.value))
const cancelling = ref(false)
const cancelError = ref('')
async function loadPending() {
  if (setupMode.value)
    return
  try {
    const last = await backupApi.last()
    pending.value = last.pending ? (last.pendingRestore ?? { stagedAt: '', from: '', appVersion: '', createdAt: '' }) : null
  }
  catch {} // older server / offline: nothing to show
}
onMounted(() => void loadPending())

async function cancelPending() {
  const ok = await confirm({
    title: '取消这次恢复？',
    content: '准备好的备份会被删除，本机数据保持不变。',
    okText: '取消恢复',
    cancelText: '不取消',
  })
  if (!ok)
    return
  cancelling.value = true
  cancelError.value = ''
  try {
    await backupApi.cancelPending()
    pending.value = null
    dialogOpen.value = false
    dispatch({ type: 'cancelled' })
  }
  catch (e) {
    cancelError.value = backupError(e instanceof ApiError ? e : { status: -1, code: '', message: '取消失败，请重试' }).text
  }
  finally {
    cancelling.value = false
  }
}

// a different file or password invalidates the check
watch([file, password], () => dispatch({ type: 'reset' }))

function pick() {
  inputRef.value?.click()
}

function onFile(e: Event) {
  const input = e.target as HTMLInputElement
  const f = input.files?.[0] ?? null
  input.value = '' // picking the same file again still fires change
  if (!f)
    return
  file.value = f
  fileError.value = checkBackupFile(f)
}

/** setup path: token / already-set-up problems leave this flow */
function handOff(e: ApiError): boolean {
  if (!setupMode.value)
    return false
  if (e.code === 'token_invalid' || e.code === 'token_expired') {
    emit('tokenProblem', e.code)
    return true
  }
  if (e.status === 409 && e.code !== 'too_new') {
    emit('alreadySetup')
    return true
  }
  return false
}

function fail(e: unknown) {
  if (e instanceof ApiError && handOff(e))
    return
  dispatch({ type: 'error', error: e instanceof ApiError ? e : { status: -1, code: '', message: '操作失败，请重试' } })
}

async function runInspect() {
  fileError.value = checkBackupFile(file.value)
  if (fileError.value || !file.value)
    return
  if (!password.value) {
    st.value = { ...st.value, error: '请输入备份密码', errorField: 'password' }
    return
  }
  dispatch({ type: 'inspect' })
  try {
    const r = setupMode.value
      ? await backupApi.setupInspect(file.value, password.value, props.setupToken ?? '')
      : await backupApi.inspect(file.value, password.value)
    dispatch({ type: 'inspected', result: r })
  }
  catch (e) {
    fail(e)
  }
}

function warningContent() {
  return h('div', { class: 'sy-rs-confirm' }, [
    h('p', null, '本机现有的全部数据（服务器、节点、设备、规则、订阅用户和设置）会被这个备份替换。'),
    h('p', null, '旧数据会先保存在数据目录里的 before-restore 文件夹。Switchyard 会重启，所有人都要重新登录。'),
  ])
}

async function runRestore() {
  if (!file.value || !inspect.value?.compatible || locked.value)
    return
  if (!setupMode.value && !adminPassword.value) {
    st.value = { ...st.value, error: '请输入当前管理员密码', errorField: 'adminPassword' }
    return
  }
  const ok = await confirm({
    title: setupMode.value ? '用这个备份恢复？' : '确定用这个备份替换本机的全部数据？',
    content: warningContent(),
    okText: '恢复并重启',
    danger: true,
  })
  if (!ok)
    return
  dispatch({ type: 'restore' })
  try {
    const r = setupMode.value
      ? await backupApi.setupRestore(file.value, password.value, props.setupToken ?? '')
      : await backupApi.restore(file.value, password.value, { ...opts }, adminPassword.value)
    // from here on the restart ends the session: no offline screen, no /login redirect
    if (r.restarting)
      ui.setUpgrading(true)
    adminPassword.value = ''
    dispatch({ type: 'accepted', result: r, now: Date.now() })
    emit('staged')
    if (r.restarting)
      schedule(1500)
    else
      void loadPending()
  }
  catch (e) {
    fail(e)
  }
}

// ---- following the restart ----
let timer: ReturnType<typeof setTimeout> | undefined
function schedule(ms: number) {
  clearTimeout(timer)
  timer = setTimeout(tick, ms)
}

async function tick() {
  if (phase.value !== 'restarting')
    return
  let state = null
  try {
    state = await backupApi.probe()
  }
  catch {}
  dispatch({ type: 'poll', state, now: Date.now() })
  const next: RestorePhase = st.value.phase
  switch (next) {
    case 'back':
      // the session is gone either way: the login page, fresh
      setTimeout(() => location.assign('/login'), 1500)
      return
    case 'timeout':
      ui.setUpgrading(false)
      return
    case 'failed':
      ui.setUpgrading(false)
      void loadFailure()
      return
    case 'restarting':
      schedule(2000)
  }
}

/** first run: the server came back unclaimed — ask it why (best effort) */
async function loadFailure() {
  try {
    const r = await backupApi.setupLastRestore()
    if (!r.ok && r.error)
      dispatch({ type: 'failure', error: r.error })
  }
  catch {}
}

function startOver() {
  // a new setup link is needed (the old one was used up): the setup page explains how
  location.assign('/setup')
}

function waitAgain() {
  ui.setUpgrading(true)
  dispatch({ type: 'restarted', now: Date.now() })
  schedule(500)
}

function toLogin() {
  location.assign('/login')
}

onBeforeUnmount(() => {
  clearTimeout(timer)
  if (phase.value === 'restarting')
    ui.setUpgrading(false)
})

const dialogOpen = ref(false)
watch(phase, (p) => {
  if (isAfterRestore(p))
    dialogOpen.value = true
})
// only the manual / timeout / failed results can be put away
function beforeClose(): boolean {
  return phase.value === 'manual' || phase.value === 'timeout' || phase.value === 'failed'
}
const phaseText = computed(() => restorePhaseText(st.value, { backupAccount: backupAccount.value }))
const command = computed(() => st.value.result ? restartCommand(st.value.result.mode) : '')
</script>

<template>
  <div class="sy-rs">
    <a-alert v-if="pending && !setupMode" type="warning" show-icon :title="pendingText.title" class="sy-rs-pending">
      <template #description>
        <div class="sy-rs-pending-body">
          <span>{{ pendingText.detail }}</span>
          <span v-if="cancelError" class="sy-err" role="alert">{{ cancelError }}</span>
        </div>
      </template>
      <template #action>
        <div class="sy-rs-pending-actions">
          <a-button v-if="(phase === 'manual' || phase === 'timeout') && !dialogOpen" size="small" @click="dialogOpen = true">
            查看
          </a-button>
          <a-button size="small" danger :loading="cancelling" @click="cancelPending">
            取消恢复
          </a-button>
        </div>
      </template>
    </a-alert>

    <ol class="sy-rs-steps">
      <!-- 1: file + password -->
      <li class="sy-rs-step">
        <div class="sy-rs-step-title">
          <span class="sy-rs-num">1</span>选择备份文件
        </div>
        <div class="sy-field">
          <input ref="fileInput" type="file" :accept="BACKUP_EXT" class="sy-rs-file" tabindex="-1" aria-hidden="true" @change="onFile">
          <div class="sy-rs-picked">
            <a-button :disabled="locked" @click="pick">
              {{ file ? '换一个文件' : '选择 .sybak 文件' }}
            </a-button>
            <span v-if="file" class="text-body-sm sy-rs-fname">
              <FileOutlined aria-hidden="true" />
              {{ file.name }}<span class="sy-hint">（{{ fileSizeText(file.size) }}）</span>
            </span>
          </div>
          <div v-if="fileProblem" class="text-caption sy-err" role="alert">
            {{ fileProblem }}
          </div>
        </div>
        <div class="sy-field">
          <label for="sy-rs-pw" class="sy-label">备份密码</label>
          <a-input-password
            id="sy-rs-pw"
            v-model:value="password"
            autocomplete="off"
            :disabled="locked"
            :status="passwordError ? 'error' : undefined"
            @press-enter="runInspect"
          />
          <div class="text-caption" :class="passwordError ? 'sy-err' : 'sy-hint'">
            {{ passwordError || '导出备份时设置的密码' }}
          </div>
        </div>
        <div>
          <a-button :type="inspect ? 'default' : 'primary'" :loading="phase === 'inspecting'" :disabled="locked || !file" @click="runInspect">
            检查备份
          </a-button>
        </div>
      </li>

      <!-- 2: what is in it -->
      <li v-if="inspect" class="sy-rs-step">
        <div class="sy-rs-step-title">
          <span class="sy-rs-num">2</span>备份内容
        </div>
        <dl class="sy-rs-manifest">
          <template v-for="r in rows" :key="r.label">
            <dt>{{ r.label }}</dt>
            <dd>{{ r.value }}</dd>
          </template>
        </dl>
        <a-alert v-if="!inspect.compatible" type="error" show-icon title="这个备份不能在这里恢复" :description="inspect.problem || '版本不兼容'" />
      </li>

      <!-- 3: options + restore -->
      <li v-if="inspect?.compatible" class="sy-rs-step">
        <div class="sy-rs-step-title">
          <span class="sy-rs-num">3</span>恢复
        </div>
        <template v-if="!setupMode">
          <div class="sy-rs-opt">
            <a-checkbox v-model:checked="opts.keepLocal" :disabled="locked">
              保留本机的网络设置（监听地址、对外地址、订阅地址、旁路由网卡和网段、自动升级）
            </a-checkbox>
            <div class="text-caption sy-hint sy-rs-opt-note">
              新机器的 IP、网卡和网段一般和原来那台不一样。保留本机的设置，恢复后面板和订阅地址照样能打开；只有在同一台机器上原地恢复时才需要取消。
            </div>
          </div>
          <div class="sy-rs-opt">
            <a-checkbox v-model:checked="opts.keepAccount" :disabled="locked">
              保留当前登录账号
            </a-checkbox>
            <div class="text-caption sy-hint sy-rs-opt-note">
              {{ opts.keepAccount ? '恢复后继续用现在的用户名和密码登录。' : '恢复后要用备份里的管理员账号和密码登录。' }}
            </div>
          </div>
        </template>
        <p v-else class="text-body-sm sy-rs-setup-note">
          恢复后用备份里的管理员账号登录。
        </p>

        <a-alert type="warning" show-icon title="恢复会替换本机全部数据">
          <template #description>
            <ul class="sy-rs-warn">
              <li>本机现有的服务器、节点、设备、规则、订阅用户和设置都会换成备份里的。</li>
              <li>旧数据会保存在数据目录里的 before-restore 文件夹，需要时可以找回。</li>
              <li>如果原来那台还在运行，不要让两台同时管理同一批「我的服务器」，否则部署会互相覆盖。</li>
            </ul>
          </template>
        </a-alert>

        <div v-if="!setupMode" class="sy-field">
          <label for="sy-rs-admin-pw" class="sy-label">当前管理员密码</label>
          <a-input-password
            id="sy-rs-admin-pw"
            v-model:value="adminPassword"
            autocomplete="current-password"
            :disabled="locked"
            :status="adminPasswordError ? 'error' : undefined"
            @press-enter="runRestore"
          />
          <div class="text-caption" :class="adminPasswordError ? 'sy-err' : 'sy-hint'">
            {{ adminPasswordError || '恢复会替换管理员账号和全部数据，需要再确认一次密码' }}
          </div>
        </div>

        <div>
          <a-button type="primary" danger :loading="phase === 'restoring'" :disabled="locked" @click="runRestore">
            恢复这个备份
          </a-button>
        </div>
      </li>
    </ol>

    <a-alert v-if="generalError" type="error" show-icon :title="generalError" />
    <a-alert
      v-if="(phase === 'manual' || phase === 'timeout' || phase === 'failed') && !dialogOpen && !(pending && !setupMode)"
      type="warning"
      show-icon
      :title="phaseText"
    >
      <template #action>
        <a-button size="small" @click="dialogOpen = true">
          查看
        </a-button>
      </template>
    </a-alert>

    <ResponsiveDialog v-model:open="dialogOpen" title="从备份恢复" :width="520" :before-close="beforeClose">
      <div class="sy-rs-progress" aria-live="polite">
        <div class="sy-rs-phase" :class="{ 'sy-rs-bad': phase === 'timeout' || phase === 'failed' }">
          <CheckCircleFilled v-if="phase === 'back'" class="sy-rs-ok" />
          <CloseCircleFilled v-else-if="phase === 'timeout' || phase === 'failed'" class="sy-rs-bad" />
          <WarningFilled v-else-if="phase === 'manual'" class="sy-rs-warn-icon" />
          <LoadingOutlined v-else />
          <span>{{ phaseText }}</span>
        </div>
        <p v-if="phase === 'restarting'" class="text-caption sy-hint">
          Switchyard 正在用备份的数据重启，设备的连接会断开一会儿。请不要关闭这个页面，恢复好后会自动跳到登录页。
        </p>
        <template v-if="phase === 'manual'">
          <p class="text-body-sm sy-rs-fg">
            这台 Switchyard 没有被系统服务管理，不能自己重启。请到服务器上重启 Switchyard{{ command ? '：' : '（停止后重新运行）' }}
          </p>
          <pre v-if="command" class="sy-rs-pre mono">{{ command }}</pre>
          <p class="text-caption sy-hint">
            重启后{{ backupAccount ? '用备份里的管理员账号' : '用现在的账号' }}登录。
          </p>
        </template>
        <p v-if="phase === 'timeout'" class="text-caption sy-hint">
          恢复失败时 Switchyard 会自动回到原来的数据；服务恢复后登录就能看到结果。
        </p>
        <template v-if="phase === 'failed'">
          <p v-if="st.failure" class="text-body-sm sy-rs-fg">
            原因：{{ st.failure }}
          </p>
          <p class="text-caption sy-hint">
            Switchyard 启动时没能用这个备份，已经回到恢复前的初始状态，数据没有变化。原来的设置链接已经用过，要再试一次（或改为创建新账号），需要新的设置链接：
          </p>
          <pre class="sy-rs-pre mono">sudo switchyard setup-link</pre>
        </template>
      </div>
      <template #footer>
        <template v-if="phase === 'manual' || phase === 'timeout'">
          <a-button @click="toLogin">
            去登录页
          </a-button>
          <a-button type="primary" @click="waitAgain">
            {{ phase === 'manual' ? '我已经重启了' : '继续等待' }}
          </a-button>
        </template>
        <a-button v-else-if="phase === 'back'" type="primary" @click="toLogin">
          去登录
        </a-button>
        <a-button v-else-if="phase === 'failed'" type="primary" @click="startOver">
          重新开始
        </a-button>
      </template>
    </ResponsiveDialog>
  </div>
</template>

<style scoped>
.sy-rs {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}
.sy-rs-steps {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.sy-rs-step {
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-width: 560px;
}
.sy-rs-step-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-rs-num {
  display: inline-grid;
  place-items: center;
  width: 20px;
  height: 20px;
  border-radius: 999px;
  background: var(--sy-accent-soft, var(--sy-line));
  color: var(--sy-accent, var(--sy-fg));
  font-size: 12px;
  line-height: 1;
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
.sy-hint {
  color: var(--sy-faint);
}
.sy-err {
  color: var(--sy-bad);
}
.sy-rs-file {
  display: none;
}
.sy-rs-picked {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  min-width: 0;
}
.sy-rs-fname {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--sy-fg);
}
.sy-rs-manifest {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 6px 16px;
  margin: 0;
  padding: 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-code-bg);
}
.sy-rs-manifest dt {
  color: var(--sy-faint);
}
.sy-rs-manifest dd {
  margin: 0;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--sy-fg);
}
.sy-rs-opt {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.sy-rs-opt-note {
  padding-left: 24px;
}
.sy-rs-setup-note,
.sy-rs-fg {
  margin: 0;
  color: var(--sy-fg);
}
.sy-rs-warn {
  margin: 0;
  padding-left: 18px;
}
.sy-rs-pending-body {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.sy-rs-pending-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.sy-rs-progress {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.sy-rs-progress p {
  margin: 0;
}
.sy-rs-phase {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-rs-ok {
  color: var(--sy-ok);
}
.sy-rs-bad {
  color: var(--sy-bad);
}
.sy-rs-warn-icon {
  color: var(--sy-warn);
}
.sy-rs-pre {
  margin: 0;
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-code-bg);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 20px;
  color: var(--sy-fg);
}
</style>
