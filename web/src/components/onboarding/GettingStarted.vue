<script setup lang="ts">
import type { Device, DeviceActivity, StatusResponse } from '@/api/types'
import type { GettingStartedState, StepKey } from './onboarding'
import { CheckCircleFilled, CheckOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useUndoToast } from '@/composables/useUndoToast'
import { useHealth } from '@/composables/useHealth'
import { useOnboardingStore } from '@/stores/onboarding'
import { useUiStore } from '@/stores/ui'
import { addressChoices, autoHost, checklistSteps, currentStep, deviceWorking, publicHostProblem } from './onboarding'

/**
 * 首页 「接下来做这几步就能用了」: (确认服务器地址) → 导入节点 → 添加第一台设备 → 检测能不能上网.
 * Done states come from the server. A single private IP is saved as the server address silently.
 */
const props = defineProps<{
  status: StatusResponse
  devices: Device[]
  activityOf: (username: string) => DeviceActivity | undefined
}>()
const emit = defineEmits<{ state: [state: GettingStartedState] }>()

const router = useRouter()
const ui = useUiStore()
const store = useOnboardingStore()
const { addresses, skipNodes, collapsed, dismissed, checked } = storeToRefs(store)
const { level } = useHealth()
const { apply } = useUndoToast()

onMounted(() => void store.loadAddresses())

// ---- server address -------------------------------------------------------
const publicHost = computed(() => props.status.proxy.publicHost.trim())
const auto = computed(() => addresses.value ? autoHost(addresses.value.addresses) : null)
const needsHost = computed(() => !!addresses.value && auto.value === null)
let autoTried = false
watch([auto, publicHost], async ([ip, host]) => {
  if (!ip || host || autoTried)
    return
  autoTried = true
  try {
    await store.savePublicHost(ip)
  }
  catch {}
}, { immediate: true })

const choices = computed(() => addressChoices(addresses.value?.addresses ?? [], window.location.hostname))
const editingHost = ref(false)
const hostInput = ref('')
const hostProblem = computed(() => publicHostProblem(hostInput.value))
const savingHost = ref(false)

async function saveHost(ip: string) {
  const prev = publicHost.value
  const next = ip.trim()
  if (!next || next === prev) {
    editingHost.value = false
    return
  }
  savingHost.value = true
  try {
    await apply(`服务器地址改为 ${next}`, () => store.savePublicHost(next), () => store.savePublicHost(prev))
    editingHost.value = false
    hostInput.value = ''
  }
  catch {}
  finally {
    savingHost.value = false
  }
}

// ---- steps ----------------------------------------------------------------
const working = computed(() => props.devices.some(d => deviceWorking(d, props.activityOf(d.username))))
const steps = computed(() => checklistSteps({
  needsHost: needsHost.value,
  publicHost: publicHost.value,
  nodes: props.status.counts.nodes,
  devices: props.status.counts.devices,
  checked: working.value || checked.value,
  skipNodes: skipNodes.value,
  blocked: level.value === 'bad',
}))
const cur = computed(() => currentStep(steps.value))
const doneCount = computed(() => steps.value.filter(s => s.done).length)
const left = computed(() => steps.value.length - doneCount.value)
const allDone = computed(() => cur.value === -1)

const state = computed<GettingStartedState>(() => {
  if (allDone.value)
    return dismissed.value ? 'hidden' : 'done'
  return collapsed.value ? 'strip' : 'full'
})
watch(state, s => emit('state', s), { immediate: true })

const TEXT: Record<StepKey, { title: string, desc: string }> = {
  host: { title: '确认服务器地址', desc: '设备用这个地址连到 Switchyard' },
  node: { title: '导入节点', desc: '节点就是代理线路。把机场给你的订阅链接或分享链接粘贴进来就行。' },
  device: { title: '添加第一台设备', desc: '手机、电脑、电视或虚拟机都行。' },
  check: { title: '检测能不能上网', desc: '在设备上按提示设置好，然后点检测。' },
}

/** device the 检测 step opens: the first one that does not work yet */
const target = computed(() => props.devices.find(d => d.enabled && !deviceWorking(d, props.activityOf(d.username))) ?? props.devices[0] ?? null)
function goCheck() {
  if (target.value)
    void router.push({ name: 'device', params: { id: target.value.id }, query: { tab: 'connect' } })
}
</script>

<template>
  <!-- 稍后再说 -->
  <button v-if="state === 'strip'" type="button" class="sy-gs-strip" @click="store.expand()">
    <span class="sy-gs-strip-dot" aria-hidden="true" />
    <span class="flex-1 text-left">还差 {{ left }} 步就能用</span>
    <span class="sy-gs-strip-go">继续</span>
  </button>

  <!-- 全部就绪 -->
  <section v-else-if="state === 'done'" class="sy-gs sy-gs--done">
    <CheckCircleFilled class="sy-gs-done-icon" aria-hidden="true" />
    <span class="text-title flex-1">全部就绪，你的设备已经可以上网了</span>
    <a-button @click="store.dismiss()">
      收起
    </a-button>
  </section>

  <section v-else-if="state === 'full'" class="sy-gs" aria-labelledby="sy-gs-title">
    <header class="sy-gs-head">
      <div class="min-w-0 flex-1">
        <h2 id="sy-gs-title" class="text-title m-0">
          接下来做这几步就能用了
        </h2>
        <div v-if="!needsHost && publicHost && !editingHost" class="text-caption sy-gs-host">
          服务器地址 <span class="mono">{{ publicHost }}</span> ·
          <a-button type="link" size="small" class="sy-gs-linkbtn" @click="editingHost = true">
            修改
          </a-button>
        </div>
      </div>
      <a-button type="text" size="small" @click="store.collapse()">
        稍后再说
      </a-button>
    </header>
    <div class="sy-gs-progress">
      <div class="sy-gs-bar" role="progressbar" :aria-valuenow="doneCount" aria-valuemin="0" :aria-valuemax="steps.length" aria-label="完成进度">
        <span :style="{ width: `${Math.round((doneCount / steps.length) * 100)}%` }" />
      </div>
      <span class="text-caption sy-gs-count">已完成 {{ doneCount }}/{{ steps.length }}</span>
    </div>

    <!-- inline address editor (修改) -->
    <div v-if="editingHost && !needsHost" class="sy-gs-hostedit">
      <div class="sy-gs-chips">
        <a-button v-for="c in choices" :key="c.value" size="small" :loading="savingHost" @click="saveHost(c.value)">
          <span class="mono">{{ c.label }}</span><span class="text-caption sy-gs-chip-hint">{{ c.hint }}</span>
        </a-button>
      </div>
      <div class="sy-gs-hostrow">
        <a-space-compact>
          <a-input v-model:value="hostInput" class="mono flex-1 min-w-0" placeholder="或手动填写 IP / 域名" allow-clear :status="hostProblem ? 'error' : undefined" @press-enter="!hostProblem && saveHost(hostInput)" />
          <a-button type="primary" :disabled="!hostInput.trim() || !!hostProblem" :loading="savingHost" @click="saveHost(hostInput)">
            保存
          </a-button>
        </a-space-compact>
        <a-button @click="editingHost = false">
          取消
        </a-button>
      </div>
      <div v-if="hostProblem" class="text-caption sy-gs-err">
        {{ hostProblem }}
      </div>
    </div>

    <ol class="sy-gs-steps">
      <li
        v-for="(s, i) in steps"
        :key="s.key"
        class="sy-gs-step"
        :class="{ 'sy-gs-step--done': s.done, 'sy-gs-step--cur': i === cur }"
        :aria-current="i === cur ? 'step' : undefined"
      >
        <span class="sy-gs-num" aria-hidden="true">
          <CheckOutlined v-if="s.done" />
          <template v-else>{{ i + 1 }}</template>
        </span>
        <div class="min-w-0 flex-1">
          <div class="sy-gs-step-title">
            {{ TEXT[s.key].title }}
            <span v-if="s.skipped" class="text-caption sy-gs-skipped">已跳过</span>
            <span v-if="s.key === 'host' && s.done" class="text-caption mono sy-gs-skipped">{{ publicHost }}</span>
          </div>
          <template v-if="i === cur">
            <p class="text-body-sm sy-gs-desc">
              {{ TEXT[s.key].desc }}
            </p>

            <div v-if="s.key === 'host'" class="grid gap-2">
              <div v-if="choices.length" class="sy-gs-chips">
                <a-button v-for="c in choices" :key="c.value" :loading="savingHost" @click="saveHost(c.value)">
                  <span class="mono">{{ c.label }}</span><span class="text-caption sy-gs-chip-hint">{{ c.hint }}</span>
                </a-button>
              </div>
              <div class="sy-gs-hostrow">
                <a-space-compact>
                  <a-input v-model:value="hostInput" class="mono flex-1 min-w-0" :placeholder="choices.length ? '或手动填写 IP / 域名' : '填写服务器的 IP 或域名，比如 192.168.1.10'" allow-clear :status="hostProblem ? 'error' : undefined" @press-enter="!hostProblem && saveHost(hostInput)" />
                  <a-button type="primary" :disabled="!hostInput.trim() || !!hostProblem" :loading="savingHost" @click="saveHost(hostInput)">
                    保存
                  </a-button>
                </a-space-compact>
              </div>
              <div v-if="hostProblem" class="text-caption sy-gs-err">
                {{ hostProblem }}
              </div>
            </div>

            <div v-else-if="s.key === 'node'" class="sy-gs-actions">
              <a-button type="primary" @click="ui.openAddNode('paste')">
                导入节点
              </a-button>
              <a-button type="link" @click="skipNodes = true">
                我还没有节点，先跳过
              </a-button>
            </div>

            <div v-else-if="s.key === 'device'" class="sy-gs-actions">
              <a-button type="primary" @click="ui.openAddDevice()">
                添加设备
              </a-button>
            </div>

            <div v-else class="sy-gs-actions">
              <a-button type="primary" :disabled="!target" @click="goCheck">
                去检测
              </a-button>
              <span v-if="level === 'bad'" class="text-caption sy-gs-err">先解决上面的问题，再检测</span>
            </div>
          </template>
          <a-button v-else-if="s.key === 'node' && s.skipped" type="link" size="small" class="sy-gs-linkbtn" @click="skipNodes = false">
            撤销跳过
          </a-button>
        </div>
      </li>
    </ol>
  </section>
</template>

<style scoped>
.sy-gs {
  padding: 20px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
}
.sy-gs--done {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  border-color: color-mix(in srgb, var(--sy-ok) 30%, var(--sy-line));
  background: var(--sy-ok-soft);
}
.sy-gs-done-icon {
  color: var(--sy-ok);
  font-size: 20px;
}
.sy-gs-head {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}
.sy-gs-host {
  margin-top: 2px;
  color: var(--sy-muted);
}
.sy-gs-linkbtn {
  height: auto;
  padding: 0;
  font-size: inherit;
}
.sy-gs-progress {
  display: flex;
  align-items: center;
  gap: 12px;
  margin: 12px 0 8px;
}
.sy-gs-bar {
  flex: 1;
  height: 6px;
  border-radius: 999px;
  background: var(--sy-sunken);
  overflow: hidden;
}
.sy-gs-bar > span {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--sy-accent);
  transition: width .2s ease-out;
}
.sy-gs-count {
  flex: none;
  color: var(--sy-muted);
}
.sy-gs-hostedit {
  display: grid;
  gap: 8px;
  margin: 8px 0 12px;
  padding: 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-gs-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.sy-gs-chip-hint {
  margin-inline-start: 6px;
  color: var(--sy-muted);
}
.sy-gs-hostrow {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  max-width: 480px;
}
.sy-gs-hostrow > :first-child {
  flex: 1 1 180px;
  min-width: 0;
}
.sy-gs-err {
  color: var(--sy-bad);
}
.sy-gs-steps {
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
}
.sy-gs-step {
  display: flex;
  gap: 12px;
  padding: 12px 0;
  border-top: 1px solid var(--sy-line);
}
.sy-gs-step:first-child {
  border-top: 0;
}
.sy-gs-num {
  flex: none;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 999px;
  border: 1.5px solid var(--sy-line-strong);
  font-size: 12px;
  font-weight: 600;
  color: var(--sy-muted);
}
.sy-gs-step--cur .sy-gs-num {
  border-color: var(--sy-accent);
  background: var(--sy-accent);
  color: var(--sy-on-accent);
}
.sy-gs-step--done .sy-gs-num {
  border-color: var(--sy-ok);
  background: var(--sy-ok-soft);
  color: var(--sy-ok);
}
.sy-gs-step-title {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px;
  line-height: 24px;
  font-weight: 500;
  color: var(--sy-muted);
}
.sy-gs-step--cur .sy-gs-step-title {
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-gs-step--done .sy-gs-step-title {
  color: var(--sy-muted);
}
.sy-gs-skipped {
  color: var(--sy-faint);
  font-weight: 400;
}
.sy-gs-desc {
  margin: 2px 0 12px;
  color: var(--sy-muted);
}
.sy-gs-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.sy-gs-strip {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 12px 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  cursor: pointer;
  transition: box-shadow .15s ease-out;
}
.sy-gs-strip:hover {
  box-shadow: var(--sy-e1);
}
.sy-gs-strip-dot {
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--sy-accent);
}
.sy-gs-strip-go {
  color: var(--sy-accent);
  font-weight: 500;
}
@media (max-width: 767px) {
  .sy-gs { padding: 16px; }
}
</style>
