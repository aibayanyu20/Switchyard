<script setup lang="ts">
import type { UpgradePoll, UpgradeProgress } from '@/utils/upgrade'
import type { VersionInfo } from '@/api/types'
import { CheckCircleFilled, CloseCircleFilled, LoadingOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ApiError, upgradeApi } from '@/api'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useUiStore } from '@/stores/ui'
import { feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'
import { isFinalPhase, modeHint, phaseText, startProgress, stepProgress, UPGRADE_TARGET_KEY } from '@/utils/upgrade'

/**
 * 检查版本 → 发现新版本: release notes + 立即升级 (view "confirm"), or the command to run on
 * the server when the panel cannot upgrade itself (view "command"). 立即升级 asks the
 * root helper (install.sh --upgrade-from-panel) and follows it through the restart.
 */
const props = defineProps<{
  info: VersionInfo
  view: 'confirm' | 'command'
  /** view "command": what to run (defaults to info.command) */
  command?: string
}>()
const open = defineModel<boolean>('open', { required: true })

const ui = useUiStore()
const starting = ref(false)
const progress = ref<UpgradeProgress | null>(null)
/** set when POST /api/system/upgrade says the panel cannot upgrade after all */
const forced = ref<{ command: string, hint: string } | null>(null)

const title = computed(() => {
  const i = props.info
  if (progress.value)
    return `升级到 ${progress.value.target}`
  return i.newer ? `发现新版本 ${i.latest}（当前 ${i.current}）` : '升级方法'
})
const commandView = computed(() => forced.value !== null || props.view === 'command')
const cmd = computed(() => forced.value?.command || props.command || props.info.command)
const hint = computed(() => forced.value?.hint || modeHint(props.info.mode))
const final = computed(() => !!progress.value && isFinalPhase(progress.value.phase))
const bad = computed(() => progress.value?.phase === 'failed' || progress.value?.phase === 'timeout')

watch(open, (v) => {
  if (v && !progress.value)
    forced.value = null
})

let timer: ReturnType<typeof setTimeout> | undefined

function stopPolling() {
  if (timer)
    clearTimeout(timer)
  timer = undefined
}

async function pollOnce(): Promise<UpgradePoll> {
  try {
    return { ok: true, status: await upgradeApi.status({ silent: true, noAuthRedirect: true }) }
  }
  catch (e) {
    return { ok: false, unauthorized: e instanceof ApiError && e.status === 401 }
  }
}

async function tick() {
  if (!progress.value)
    return
  const r = await pollOnce()
  if (!progress.value)
    return
  progress.value = stepProgress(progress.value, r, Date.now())
  const p = progress.value
  switch (p.phase) {
    case 'done':
      feedback.message.success(`已升级到 ${p.target}`)
      setTimeout(() => location.reload(), 1200)
      return
    case 'relogin':
      // confirm the version after logging in again (useUpgradeNotice)
      try {
        sessionStorage.setItem(UPGRADE_TARGET_KEY, p.target)
      }
      catch {}
      feedback.message.info('服务已重启，请重新登录确认升级结果')
      setTimeout(() => location.reload(), 1500)
      return
    case 'failed':
    case 'timeout':
      ui.setUpgrading(false)
      return
  }
  timer = setTimeout(tick, 2000)
}

function follow(target: string, baseline: { at: string } | null) {
  progress.value = startProgress(target, baseline)
  ui.setUpgrading(true)
  stopPolling()
  timer = setTimeout(tick, 1000)
}

async function start() {
  starting.value = true
  try {
    const res = await upgradeApi.start(props.info.latest || undefined, { silent: true })
    follow(res.version === 'latest' ? props.info.latest : res.version, res.status)
  }
  catch (e) {
    if (e instanceof ApiError && e.code === 'upgrade_unsupported') {
      const mode = (e.body.mode as VersionInfo['mode']) ?? 'manual'
      forced.value = { command: String(e.body.command ?? ''), hint: modeHint(mode) }
    }
    else if (e instanceof ApiError && e.code === 'upgrade_busy') {
      // already running (another tab, or auto-upgrade): follow it
      follow(props.info.latest, null)
    }
    else {
      feedback.message.error(e instanceof Error ? e.message : String(e))
    }
  }
  finally {
    starting.value = false
  }
}

function close() {
  open.value = false
}

function afterResult() {
  progress.value = null
  close()
}

// cannot be closed while the upgrade runs
function beforeClose(): boolean {
  if (progress.value && !final.value)
    return false
  if (progress.value)
    progress.value = null
  return true
}

onBeforeUnmount(() => {
  stopPolling()
  if (progress.value && !final.value)
    ui.setUpgrading(false)
})
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="640" :before-close="beforeClose">
    <!-- progress -->
    <div v-if="progress" class="sy-up-progress" aria-live="polite">
      <div class="sy-up-phase" :class="{ 'sy-up-bad': bad }">
        <CloseCircleFilled v-if="bad" class="sy-up-icon-bad" />
        <CheckCircleFilled v-else-if="final" class="sy-up-icon-ok" />
        <LoadingOutlined v-else />
        <span>{{ phaseText(progress) }}</span>
      </div>
      <p v-if="!final" class="sy-up-note">
        升级时 Switchyard 会重启，设备的连接会断开几秒。请不要关闭这个页面。
      </p>
      <template v-if="bad && progress.log">
        <div class="sy-up-label">
          升级日志（最后一部分）
        </div>
        <pre class="sy-up-pre mono">{{ progress.log }}</pre>
      </template>
    </div>

    <!-- the panel cannot upgrade this install: the command to run -->
    <div v-else-if="commandView" class="sy-up-body">
      <p class="sy-up-hint">
        {{ hint }}
      </p>
      <CodeBlock inline :code="cmd" what="命令" aria-label="升级命令" />
      <template v-if="info.newer && info.notes">
        <div class="sy-up-label">
          更新说明
        </div>
        <pre class="sy-up-pre">{{ info.notes }}</pre>
      </template>
    </div>

    <!-- confirm -->
    <div v-else class="sy-up-body">
      <div v-if="info.publishedAt" class="sy-up-meta">
        发布于 {{ formatTime(info.publishedAt) }}
        <a v-if="info.url" :href="info.url" target="_blank" rel="noopener noreferrer">查看发布页</a>
      </div>
      <div class="sy-up-label">
        更新说明
      </div>
      <pre class="sy-up-pre">{{ info.notes || '（这个版本没有写更新说明）' }}</pre>
      <p class="sy-up-note">
        升级会下载新版本并校验，然后重启 Switchyard（设备的连接会断开几秒），之后需要重新登录。新版本没能启动会自动回滚到当前版本。
      </p>
    </div>

    <template #footer>
      <template v-if="progress">
        <a-button v-if="final" type="primary" @click="afterResult">
          知道了
        </a-button>
      </template>
      <a-button v-else-if="commandView" type="primary" @click="close">
        知道了
      </a-button>
      <template v-else>
        <a-button @click="close">
          取消
        </a-button>
        <a-button type="primary" :loading="starting" @click="start">
          立即升级
        </a-button>
      </template>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-up-body,
.sy-up-progress {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.sy-up-meta {
  display: flex;
  gap: 12px;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-up-label {
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-up-pre {
  margin: 0;
  max-height: 40vh;
  overflow: auto;
  padding: 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-code-bg);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 13px;
  line-height: 20px;
  color: var(--sy-fg);
}
.sy-up-hint,
.sy-up-note {
  margin: 0;
  color: var(--sy-fg);
}
.sy-up-note {
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-up-phase {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-up-icon-ok {
  color: var(--sy-ok);
}
.sy-up-icon-bad {
  color: var(--sy-bad);
}
</style>
