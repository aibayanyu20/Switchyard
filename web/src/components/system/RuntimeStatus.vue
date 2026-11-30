<script setup lang="ts">
import type { VersionInfo } from '@/api/types'
import { ReloadOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { upgradeApi } from '@/api'
import UpgradeDialog from '@/components/system/UpgradeDialog.vue'
import ApplyResultInline from '@/components/ui/ApplyResultInline.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useApplyStore } from '@/stores/apply'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'
import { applyTone } from '@/utils/status'
import { checkOutcome, modeLabel } from '@/utils/upgrade'

/** 运行状态: sing-box process, version, last config (ported from overview/SingboxCard). */
const statusStore = useStatusStore()
const applyStore = useApplyStore()
const stop = statusStore.poll(15_000)
onBeforeUnmount(stop)

const st = computed(() => statusStore.status)
const sb = computed(() => st.value?.singbox ?? null)
const runState = computed(() => {
  if (!sb.value)
    return { tone: 'neutral' as const, label: '状态未知' }
  if (!sb.value.available)
    return { tone: 'warn' as const, label: '没有找到 sing-box' }
  return sb.value.running ? { tone: 'ok' as const, label: '运行中' } : { tone: 'bad' as const, label: '没在运行' }
})
const lv = computed(() => st.value?.lastVersion ?? null)
const lvTone = computed(() => applyTone(lv.value))
const lvFailed = computed(() => !!lv.value && lv.value.status !== 'applied' && lv.value.status !== 'skipped')

// 检查版本 / 一键升级
const ver = ref<VersionInfo | null>(null)
const checking = ref(false)
const savingAuto = ref(false)
const dialogOpen = ref(false)
const dialogView = ref<'confirm' | 'command'>('confirm')
const newer = computed(() => ver.value?.newer ? ver.value.latest : '')

onMounted(() => {
  // cached on the server (re-checked when older than 6 h); fills the badge and the switch
  upgradeApi.version({ silent: true }).then(v => (ver.value = v)).catch(() => {})
})

function openFor(v: VersionInfo): boolean {
  const o = checkOutcome(v)
  if (o.kind === 'upgrade' || o.kind === 'command') {
    dialogView.value = o.kind === 'upgrade' ? 'confirm' : 'command'
    dialogOpen.value = true
    return true
  }
  return false
}

async function checkNow() {
  checking.value = true
  try {
    const v = await upgradeApi.check({ silent: true })
    ver.value = v
    if (openFor(v))
      return
    switch (checkOutcome(v).kind) {
      case 'latest':
        feedback.message.success(`已是最新版本（${v.current}）`)
        break
      case 'no-package':
        feedback.message.warning(`新版本 ${v.latest} 还没有这台服务器的安装包，请稍后再试`)
        break
      default:
        feedback.message.info(`当前是开发版本（${v.current}），没法比较；最新正式版是 ${v.latest}`)
    }
  }
  catch (e) {
    feedback.message.error(e instanceof Error ? e.message : String(e))
  }
  finally {
    checking.value = false
  }
}

async function setAuto(on: boolean) {
  savingAuto.value = true
  try {
    await upgradeApi.saveSettings(on)
    if (ver.value)
      ver.value = { ...ver.value, autoUpgrade: on }
    feedback.message.success(on ? '已开启自动升级' : '已关闭自动升级')
  }
  catch {}
  finally {
    savingAuto.value = false
  }
}

async function reapply() {
  try {
    await applyStore.reapply()
  }
  catch {}
  void statusStore.load()
}
</script>

<template>
  <SectionCard title="代理服务" :loading="statusStore.loading && !st">
    <template #extra>
      <a-button :loading="applyStore.reapplying" @click="reapply">
        <template #icon>
          <ReloadOutlined />
        </template>
        重新应用配置
      </a-button>
    </template>
    <dl class="sy-rt">
      <div>
        <dt>状态</dt>
        <dd><StatusBadge :tone="runState.tone" :label="runState.label" variant="dot" :pulse="runState.tone === 'ok'" /></dd>
      </div>
      <div>
        <dt>Switchyard 版本</dt>
        <dd class="sy-row flex-wrap sy-rt-ver">
          <span class="mono">{{ st?.version || '—' }}</span>
          <a-tag v-if="newer && ver" color="processing" class="sy-rt-new" role="button" tabindex="0" @click="openFor(ver)" @keydown.enter="openFor(ver)">
            有新版本 {{ newer }}
          </a-tag>
          <a-button size="small" :loading="checking" @click="checkNow">
            检查版本
          </a-button>
        </dd>
      </div>
      <div>
        <dt>sing-box 版本</dt>
        <dd class="mono">
          {{ sb?.version || '—' }}
        </dd>
      </div>
      <div>
        <dt>PID</dt>
        <dd class="mono">
          {{ sb?.running ? sb.pid : '—' }}
        </dd>
      </div>
      <div>
        <dt>启动于</dt>
        <dd class="mono">
          {{ sb?.running ? formatTime(sb.startedAt) : '—' }}
        </dd>
      </div>
      <div>
        <dt>最近一次配置</dt>
        <dd>
          <span v-if="lv" class="sy-row flex-wrap">
            <span class="mono">#{{ lv.id }}</span>
            <StatusBadge :tone="lvTone.tone" :label="lvTone.label" />
            <span class="text-caption sy-faint">{{ formatTime(lv.createdAt) }}</span>
          </span>
          <span v-else class="sy-faint">还没有生成</span>
        </dd>
      </div>
    </dl>
    <div class="sy-rt-auto">
      <a-switch :checked="!!ver?.autoUpgrade" :loading="savingAuto" :disabled="!ver" aria-label="自动升级" @change="(v: unknown) => setAuto(!!v)" />
      <div>
        <div class="sy-rt-auto-title">
          自动升级
        </div>
        <div class="text-caption sy-faint">
          每天凌晨 3–5 点检查到新版本就自动升级，只在一键安装（systemd）的服务器上生效。
          <template v-if="ver && ver.mode !== 'panel'">
            这台服务器是「{{ modeLabel(ver.mode) }}」，不会自动升级。
          </template>
        </div>
      </div>
    </div>
    <UpgradeDialog v-if="ver" v-model:open="dialogOpen" :info="ver" :view="dialogView" />
    <ApplyResultInline v-if="lvFailed && lv" class="mt-4" :version="lv" :busy="applyStore.reapplying" @retry="reapply" />
    <ApplyResultInline v-else-if="sb?.lastError" class="mt-4" :version="{ status: 'start_failed', error: sb.lastError }" :busy="applyStore.reapplying" @retry="reapply" />
  </SectionCard>
</template>

<style scoped>
.sy-rt {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 16px 24px;
  margin: 0;
}
.sy-rt dt {
  margin-bottom: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-rt dd {
  margin: 0;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--sy-fg);
}
.sy-faint {
  color: var(--sy-faint);
}
.sy-rt-ver {
  gap: 8px;
  align-items: center;
}
.sy-rt-new {
  cursor: pointer;
  margin-inline-end: 0;
}
.sy-rt-auto {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid var(--sy-line);
}
.sy-rt-auto-title {
  font-weight: 500;
  color: var(--sy-fg);
}
</style>
