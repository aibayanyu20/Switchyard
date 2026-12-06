<script setup lang="ts">
import type { ConnHistory, ConnHistoryDay, ConnSettings } from '@/api/types'
import type { Tone } from '@/utils/status'
import { DeleteOutlined } from '@antdv-next/icons'
import { computed, ref, shallowRef, watch } from 'vue'
import { connectionsApi } from '@/api'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import {
  bytesText,
  dayLabel,
  diskText,
  HISTORY_DAYS,
  HISTORY_MB,
  historyProblems,
  historyState,
  keptText,
  lossText,
  shrinkWarning,
  usageText,
} from '@/utils/connections'
import { feedback } from '@/utils/feedback'

/**
 * v0.32 「记录设置」 of the 连接 page: 后台记录, 长期保存到硬盘 (day files of 已结束 / 请求日志 in the
 * data dir), 保留天数 / 最多占用, what is saved now, each saved day (删除) and 清空历史. The two
 * switches save at once (like the toolbar's 后台记录); the two limits with 「保存」. `changed`: the
 * page reloads the history (and takes the new 后台记录); `cleared`: everything was deleted, the
 * page drops its lists and goes back to today's live view.
 */
const props = defineProps<{ history: ConnHistory | null, mobile: boolean, recording?: boolean | null }>()
const emit = defineEmits<{ changed: [settings?: ConnSettings], cleared: [], deleted: [date: string] }>()
const open = defineModel<boolean>('open', { required: true })

const settings = shallowRef<ConnSettings | null>(null)
const days = ref<number | null>(HISTORY_DAYS.def)
const mb = ref<number | null>(HISTORY_MB.def)
const loadError = ref('')

function take(s: ConnSettings) {
  settings.value = s
  days.value = s.historyDays
  mb.value = s.historyMaxMB
}

watch(open, async (o) => {
  if (!o)
    return
  loadError.value = ''
  try {
    take(await connectionsApi.settings())
  }
  catch (e) {
    loadError.value = e instanceof Error ? e.message : String(e)
  }
}, { immediate: true })

// the toolbar's 后台记录 switch flipped while the drawer is open: this one follows
watch(() => props.recording, (r) => {
  const s = settings.value
  if (s && typeof r === 'boolean' && s.record !== r)
    settings.value = { ...s, record: r }
})

const h = computed(() => props.history)
const available = computed(() => h.value?.available !== false)
const state = computed(() => historyState(h.value))
const TONE: Record<string, Tone> = { ok: 'ok', off: 'neutral', warn: 'warn', bad: 'bad' }
const loss = computed(() => lossText(h.value))

// ---- the two switches (saved at once) ----
const savingRec = ref(false)
const savingHist = ref(false)
async function setRecord(v: boolean) {
  savingRec.value = true
  try {
    const s = await connectionsApi.saveSettings({ record: v })
    // the limits being typed stay as they are (they have their own 「保存」)
    settings.value = s
    feedback.message.success(s.record ? '已打开后台记录' : '已关闭后台记录：只在这个页面打开时记录')
    emit('changed', s)
  }
  catch {}
  finally {
    savingRec.value = false
  }
}
async function setHistory(v: boolean) {
  savingHist.value = true
  try {
    const s = await connectionsApi.saveSettings({ history: v })
    settings.value = s
    feedback.message.success(s.history ? '已打开长期保存' : '已关闭长期保存：已经保存的记录还留着')
    emit('changed', s)
  }
  catch {}
  finally {
    savingHist.value = false
  }
}

// ---- 保留天数 / 最多占用 ----
const problems = computed(() => historyProblems(days.value, mb.value))
const dirty = computed(() => !!settings.value && (days.value !== settings.value.historyDays || mb.value !== settings.value.historyMaxMB))
const shrink = computed(() => (h.value && dirty.value && !problems.value.length ? shrinkWarning(h.value, days.value, mb.value) : ''))
const savingLimits = ref(false)
async function saveLimits() {
  if (!dirty.value || problems.value.length)
    return
  savingLimits.value = true
  try {
    take(await connectionsApi.saveSettings({ historyDays: days.value!, historyMaxMB: mb.value! }))
    feedback.message.success('已保存')
    emit('changed', settings.value!)
  }
  catch {}
  finally {
    savingLimits.value = false
  }
}

// ---- 用量 ----
const percent = computed(() => {
  const x = h.value
  if (!x || !x.maxMB)
    return 0
  return Math.min(100, Math.round((x.usage.bytes / (x.maxMB * 1048576)) * 1000) / 10)
})
const saved = computed(() => h.value?.days ?? [])
/** a day file continues in the next one past this: 64 MB, an eighth of 最多占用 when that is small */
const partMB = (x: ConnHistory) => Math.max(1, Math.min(64, Math.floor(x.maxMB / 8)))

// ---- 删除 / 清空 ----
const deleting = ref('')
async function deleteDay(d: ConnHistoryDay) {
  const name = dayLabel(d.date, h.value?.today ?? '')
  const ok = await feedback.confirm({
    title: `删除${name}的记录？`,
    content: `这一天的「已结束」和「请求日志」（${bytesText(d.bytes)}）都会删除，不能恢复。`,
    okText: '删除',
    danger: true,
  })
  if (!ok)
    return
  deleting.value = d.date
  try {
    const r = await connectionsApi.clearHistory(d.date)
    feedback.message.success(`已删除 ${bytesText(r.bytes)} 的记录`)
    emit('deleted', d.date)
    emit('changed')
  }
  catch {}
  finally {
    deleting.value = ''
  }
}

const clearing = ref(false)
async function clearAll() {
  const x = h.value
  if (!x)
    return
  const ok = await feedback.confirm({
    title: '清空全部连接记录？',
    content: `会删除硬盘上保存的 ${x.usage.days} 天记录（${bytesText(x.usage.bytes)}），页面上的「已结束」和「请求日志」也会清空。删除后不能恢复。`,
    okText: '清空',
    danger: true,
  })
  if (!ok)
    return
  clearing.value = true
  try {
    const r = await connectionsApi.clearHistory()
    feedback.message.success(`已清空 ${bytesText(r.bytes)} 的记录`)
    emit('cleared')
    emit('changed')
  }
  catch {}
  finally {
    clearing.value = false
  }
}

const PRIVACY = '这些记录就是家里每台设备的上网记录（访问过哪些网站、什么时候）。它们只存在这台机器的数据目录里，不会放进备份，也不会发到别处；不需要时随时清空。'
</script>

<template>
  <a-drawer v-model:open="open" title="记录设置" :placement="mobile ? 'bottom' : 'right'" :size="mobile ? '85%' : 420" class="sy-hd-drawer">
    <div class="sy-hd">
      <!-- 1. state -->
      <section class="sy-hd-sec" aria-label="保存状态">
        <div class="sy-hd-state">
          <StatusBadge :tone="TONE[state.tone] ?? 'neutral'" :label="state.title" />
        </div>
        <p v-if="state.detail" class="sy-hd-help text-body-sm">
          {{ state.detail }}
        </p>
        <p v-for="t in loss" :key="t" class="sy-hd-warn text-body-sm" role="status">
          {{ t }}
        </p>
        <p v-if="loadError" class="sy-hd-warn text-body-sm" role="alert">
          读不到设置：{{ loadError }}
        </p>
      </section>

      <!-- 2. 后台记录 -->
      <section class="sy-hd-sec">
        <label class="sy-hd-row">
          <span class="sy-hd-label">后台记录</span>
          <a-switch :checked="!!settings?.record" :loading="savingRec" :disabled="!settings" @change="(v: any) => setRecord(!!v)" />
        </label>
        <p class="sy-hd-help text-caption">
          没打开这个页面时也记下「已结束」和「请求日志」。关掉后只在这个页面打开时记录。
        </p>
      </section>

      <!-- 3. 长期保存到硬盘 -->
      <section class="sy-hd-sec">
        <label class="sy-hd-row">
          <span class="sy-hd-label">长期保存到硬盘</span>
          <a-switch :checked="!!settings?.history" :loading="savingHist" :disabled="!settings || !available" @change="(v: any) => setHistory(!!v)" />
        </label>
        <p class="sy-hd-help text-caption">
          把「已结束」和「请求日志」按天存到硬盘，重启后还在，可以在「日期」里翻看以前的记录。只保存被记下的记录（后台记录关掉时，只有打开这个页面期间的）。
        </p>
        <p v-if="settings && !settings.history" class="sy-hd-note text-caption">
          关掉后不再写入硬盘；已经保存的记录会留着，过了保留天数或超出上限时自动删除，也可以点「清空历史」马上删掉。
        </p>
      </section>

      <!-- 4. limits -->
      <section class="sy-hd-sec">
        <div class="sy-hd-fields">
          <div class="sy-hd-field">
            <label class="sy-hd-label" for="sy-hd-days">保留天数</label>
            <a-space-compact block>
              <a-input-number
                id="sy-hd-days"
                v-model:value="days"
                :min="HISTORY_DAYS.min"
                :max="HISTORY_DAYS.max"
                :precision="0"
                :disabled="!settings || !available"
                class="flex-1 min-w-0"
              />
              <a-space-addon>天</a-space-addon>
            </a-space-compact>
            <div class="sy-hd-help text-caption">
              包括今天；更早的自动删除
            </div>
          </div>
          <div class="sy-hd-field">
            <label class="sy-hd-label" for="sy-hd-mb">最多占用</label>
            <a-space-compact block>
              <a-input-number
                id="sy-hd-mb"
                v-model:value="mb"
                :min="HISTORY_MB.min"
                :max="HISTORY_MB.max"
                :step="HISTORY_MB.step"
                :precision="0"
                :disabled="!settings || !available"
                class="flex-1 min-w-0"
              />
              <a-space-addon>MB</a-space-addon>
            </a-space-compact>
            <div class="sy-hd-help text-caption">
              所有记录文件加起来的上限；超出时先删最早的
            </div>
          </div>
        </div>
        <p v-for="p in problems" :key="p" class="sy-hd-bad text-caption" role="alert">
          {{ p }}
        </p>
        <a-alert v-if="shrink" type="warning" show-icon :title="shrink" class="sy-hd-alert" />
        <div>
          <a-button type="primary" size="small" :auto-insert-space="false" :disabled="!dirty || !!problems.length" :loading="savingLimits" @click="saveLimits">
            保存
          </a-button>
        </div>
      </section>

      <!-- 5. usage -->
      <section v-if="h && available" class="sy-hd-sec" aria-label="用量">
        <div class="sy-hd-usage">
          <span class="sy-hd-label sy-num">{{ usageText(h) }}</span>
          <span class="sy-hd-muted text-caption">{{ keptText(h) }}</span>
        </div>
        <a-progress :percent="percent" :show-info="false" size="small" class="m-0!" :aria-label="usageText(h)" />
        <p class="sy-hd-help text-caption sy-num">
          {{ diskText(h) }}
        </p>
        <p v-if="h.dir" class="sy-hd-help text-caption">
          保存在 <span class="sy-break">{{ h.dir }}</span>。已结束和请求日志每天各一个文件（超过 {{ partMB(h) }} MB 接着写下一个），过了当天会压缩。
        </p>
      </section>

      <!-- 6. per day -->
      <section v-if="saved.length" class="sy-hd-sec" aria-label="按天">
        <div class="sy-hd-label">
          按天
        </div>
        <ul class="sy-hd-days">
          <li v-for="d in saved" :key="d.date" class="sy-hd-day">
            <div class="min-w-0 flex-1">
              <div class="sy-hd-dayname">
                <span>{{ dayLabel(d.date, h!.today) }}</span>
                <span class="sy-hd-muted sy-num">· {{ bytesText(d.bytes) }}</span>
                <span v-if="d.compressed" class="sy-chip">已压缩</span>
              </div>
              <div class="sy-hd-muted text-caption sy-num">
                已结束 {{ bytesText(d.closedBytes) }} · 请求日志 {{ bytesText(d.requestsBytes) }}
              </div>
            </div>
            <a-button type="link" size="small" danger :loading="deleting === d.date" :aria-label="`删除${dayLabel(d.date, h!.today)}的记录`" @click="deleteDay(d)">
              删除
            </a-button>
          </li>
        </ul>
      </section>

      <!-- 7. privacy -->
      <section class="sy-hd-sec">
        <div class="sy-hd-label">
          隐私
        </div>
        <p class="sy-hd-help text-caption">
          {{ PRIVACY }}
        </p>
      </section>

      <!-- 8. 清空历史 -->
      <section class="sy-hd-sec">
        <div>
          <a-button danger :loading="clearing" :disabled="!h?.usage.files" @click="clearAll">
            <template #icon>
              <DeleteOutlined />
            </template>
            清空历史
          </a-button>
        </div>
        <p class="sy-hd-help text-caption">
          {{ h?.usage.files ? '删除硬盘上保存的全部记录，页面上的「已结束」和「请求日志」也会清空' : '现在没有保存的记录' }}
        </p>
      </section>
    </div>
  </a-drawer>
</template>

<style scoped>
.sy-hd {
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.sy-hd-sec {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.sy-hd-sec + .sy-hd-sec {
  padding-top: 16px;
  border-top: 1px solid var(--sy-line);
}
.sy-hd-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  cursor: pointer;
}
.sy-hd-label {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-hd-help {
  margin: 0;
  color: var(--sy-muted);
}
.sy-hd-note {
  margin: 0;
  color: var(--sy-fg);
}
.sy-hd-warn {
  margin: 0;
  color: var(--sy-warn);
}
.sy-hd-bad {
  margin: 0;
  color: var(--sy-bad);
}
.sy-hd-muted { color: var(--sy-muted); }
.sy-hd-alert { margin: 0; }
.sy-hd-fields {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.sy-hd-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.sy-hd-usage {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px 12px;
}
.sy-hd-days {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-hd-day {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 6px 0;
}
.sy-hd-day + .sy-hd-day { border-top: 1px solid var(--sy-line); }
.sy-hd-dayname {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 6px;
  font-size: 14px;
  line-height: 22px;
  color: var(--sy-fg);
}
</style>
