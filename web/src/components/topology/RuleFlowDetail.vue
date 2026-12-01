<script setup lang="ts">
import type { ConfigGraphResponse, Finding } from '@/api/types'
import { computed, ref } from 'vue'
import { RouterLink } from 'vue-router'
import RiskFindingItem from '@/components/configcheck/RiskFindingItem.vue'
import { useConfigCheckStore } from '@/stores/configCheck'
import { applyInput, settingConfirm } from '@/utils/configCheck'
import {
  coveredBackup,
  dnsSentence,
  EXIT_KIND_LABEL,
  exitOf,
  findingsOfRule,
  GRAPH_LAYER_LABEL,
  HEALTH_LABEL,
  indexExits,
  isGroupKind,
  leavesOf,
  lineOf,
  ruleEditLink,
  ruleSentence,
} from '@/utils/configGraph'
import { confirm, feedback } from '@/utils/feedback'

/**
 * 规则走向 detail: one rule (sentence, route, DNS, findings, edit link) or one exit (who uses it).
 * `inDrawer` (phone): it already sits in a bottom drawer, so 一键开启 confirms inline instead of
 * opening a modal on top of it (one overlay, never nested).
 */
const props = defineProps<{ data: ConfigGraphResponse, rule: number | null, exit: string | null, inDrawer?: boolean }>()
const emit = defineEmits<{ selectRule: [n: number | null], refresh: [] }>()

const idx = computed(() => indexExits(props.data))
const r = computed(() => props.rule !== null ? (props.data.rules ?? []).find(x => x.n === props.rule) ?? null : null)
const findings = computed(() => r.value ? findingsOfRule(props.data, r.value) : [])
const link = computed(() => r.value ? ruleEditLink(props.data, r.value) : null)
const routes = (ref: string) => leavesOf(idx.value, ref).map(l => ({ ref: l.ref, label: l.label, route: lineOf(idx.value, l).route }))
const primaryRoutes = computed(() => r.value ? routes(r.value.exit) : [])
const primary = computed(() => r.value ? exitOf(idx.value, r.value.exit) : null)

const e = computed(() => !r.value && props.exit ? exitOf(idx.value, props.exit) : null)
const exitRoutes = computed(() => e.value ? routes(e.value.ref) : [])
// a backup already inside the rule's failover exit is listed under that failover box
const exitUsers = computed(() => e.value
  ? (props.data.rules ?? []).filter(x => x.exit === e.value!.ref || ((x.backups ?? []).includes(e.value!.ref) && !coveredBackup(idx.value, x, e.value!.ref)))
  : [])
const memberLabels = computed(() => (e.value?.members ?? []).map(m => exitOf(idx.value, m).label))

// ---- 一键开启 (same confirm as 风险检查) ----
const check = useConfigCheckStore()
const applying = ref('')
/** inDrawer: the finding waiting for the inline 确认开启 */
const pending = ref<Finding | null>(null)
const pendingText = computed(() => pending.value?.action?.type === 'setting' ? settingConfirm(pending.value.action.key, pending.value.action.label) : null)
async function apply(f: Finding) {
  const input = applyInput(f)
  if (!input || f.action?.type !== 'setting')
    return
  if (props.inDrawer) {
    pending.value = f
    return
  }
  const c = settingConfirm(f.action.key, f.action.label)
  if (!await confirm({ title: c.title, content: c.content, okText: c.okText }))
    return
  await run(f)
}
async function confirmPending() {
  const f = pending.value
  if (f)
    await run(f)
  pending.value = null
}
async function run(f: Finding) {
  const input = applyInput(f)
  if (!input)
    return
  applying.value = f.id
  try {
    await check.apply(input)
    feedback.message.success('已开启')
    emit('refresh')
  }
  catch {
    // the http client shows the error
  }
  finally {
    applying.value = ''
  }
}
</script>

<template>
  <div class="grid gap-3 text-body-sm min-w-0">
    <template v-if="r">
      <div class="sy-row flex-wrap gap-2">
        <span class="text-title font-600">第 {{ r.n }} 条</span>
        <span class="sy-chip">{{ GRAPH_LAYER_LABEL[r.layer] }}<template v-if="r.layer !== 'default' && r.layer !== 'final'"> #{{ r.layerIndex + 1 }}</template></span>
        <span v-if="r.dead" class="sy-chip">不会生效</span>
      </div>
      <p class="m-0 sy-break">
        {{ ruleSentence(idx, r) }}
      </p>
      <div v-if="r.dead" class="text-caption color-ant-text-secondary sy-break">
        前面的规则已经把这些请求接走了，这条规则永远轮不到。看下面的问题说明，决定删掉它还是把它挪到前面。
      </div>
      <div v-if="primary && primary.health !== 'ok' && HEALTH_LABEL[primary.health]" class="text-caption color-[var(--sy-bad)] sy-break">
        出口「{{ primary.label }}」{{ HEALTH_LABEL[primary.health] }}。
      </div>

      <div class="grid gap-1">
        <div class="text-caption color-ant-text-tertiary">
          线路
        </div>
        <div v-for="l in primaryRoutes" :key="l.ref" class="text-caption sy-break">
          <template v-if="isGroupKind(primary!.kind)">
            {{ l.label }}：
          </template>{{ l.route }}
        </div>
      </div>

      <div v-if="r.dns" class="grid gap-1">
        <div class="text-caption color-ant-text-tertiary">
          DNS
        </div>
        <div class="text-caption sy-break" :class="r.dns.leak ? 'color-[var(--sy-warn)]' : ''">
          {{ dnsSentence(r.dns) }}
        </div>
      </div>

      <div v-if="findings.length" class="grid gap-2">
        <div class="text-caption color-ant-text-tertiary">
          发现的问题
        </div>
        <template v-for="f in findings" :key="f.id">
          <RiskFindingItem :finding="f" no-graph :applying="applying === f.id" @apply="apply" />
          <div v-if="pending?.id === f.id && pendingText" class="cg-confirm grid gap-2" role="group" :aria-label="pendingText.title">
            <div class="text-body-sm font-500">
              {{ pendingText.title }}
            </div>
            <div class="text-caption color-ant-text-secondary sy-break">
              {{ pendingText.content }}
            </div>
            <div class="sy-row gap-2">
              <a-button size="small" type="primary" :loading="applying === f.id" @click="confirmPending">
                确认开启
              </a-button>
              <a-button size="small" :disabled="applying === f.id" @click="pending = null">
                取消
              </a-button>
            </div>
          </div>
        </template>
      </div>
      <div v-else class="text-caption color-ant-text-tertiary">
        这条规则没发现问题。
      </div>

      <RouterLink v-if="link" :to="link.to" class="text-body-sm">
        {{ link.text }} →
      </RouterLink>
    </template>

    <template v-else-if="e">
      <div class="sy-row flex-wrap gap-2">
        <span class="text-title font-600 sy-break">{{ e.label }}</span>
        <span class="sy-chip">{{ EXIT_KIND_LABEL[e.kind] }}</span>
        <span v-if="e.health !== 'ok' && HEALTH_LABEL[e.health]" class="sy-chip" :class="e.health === 'disabled' ? '' : 'sy-chip-bad'">{{ HEALTH_LABEL[e.health] }}</span>
        <span v-if="e.latencyMs" class="text-caption color-ant-text-tertiary">{{ e.latencyMs }} ms</span>
      </div>
      <div v-if="e.detail" class="text-caption color-ant-text-secondary sy-break">
        {{ e.detail }}
      </div>
      <div v-if="memberLabels.length" class="text-caption sy-break">
        <span class="color-ant-text-tertiary">{{ e.kind === 'failover' ? '按顺序尝试：' : '包含：' }}</span>{{ memberLabels.join(e.kind === 'failover' ? ' → ' : '、') }}
      </div>
      <div class="grid gap-1">
        <div class="text-caption color-ant-text-tertiary">
          线路
        </div>
        <div v-for="l in exitRoutes" :key="l.ref" class="text-caption sy-break">
          {{ l.route }}
        </div>
      </div>
      <div class="grid gap-1">
        <div class="text-caption color-ant-text-tertiary">
          用到它的规则（{{ exitUsers.length }}）
        </div>
        <button v-for="x in exitUsers" :key="x.n" type="button" class="cg-link text-caption sy-break" @click="emit('selectRule', x.n)">
          {{ x.n }}. {{ x.layer === 'default' || x.layer === 'final' ? '其余流量' : x.summary }}<template v-if="x.exit !== e.ref">（备用）</template>
        </button>
      </div>
    </template>

    <div v-else class="text-body-sm color-ant-text-tertiary">
      点一条规则，看它的流量走哪、DNS 在哪解析、有没有问题。
    </div>
  </div>
</template>

<style scoped>
.cg-link {
  background: none;
  border: 0;
  padding: 2px 0;
  text-align: left;
  color: var(--sy-accent);
  cursor: pointer;
}
.cg-link:hover { text-decoration: underline; }
.cg-confirm {
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
</style>
