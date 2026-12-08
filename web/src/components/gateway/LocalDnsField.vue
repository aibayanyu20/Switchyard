<script setup lang="ts">
import type { LocalDnsRow } from '@/utils/localDns'
import { ArrowRightOutlined, DeleteOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, useId, useTemplateRef, watch } from 'vue'
import { checkLocalDnsRows, compactLocalDnsRows, LOCAL_DNS_MSG, MAX_LOCAL_DNS } from '@/utils/localDns'

/**
 * 本地解析 (v0.34): one row per name (域名 → 内网 IP, 备注). The page draft gets the rows as typed
 * minus the fully empty ones, so typing then clearing a row leaves the draft clean (like
 * NatPortsField). Problems show under their row: 「还没填」 once the row is left (or after a
 * save attempt, `touched`), format problems once the box was left, then live.
 */
const model = defineModel<LocalDnsRow[]>({ required: true })
const props = withDefaults(defineProps<{ /** a save was attempted: show every problem */ touched?: boolean, disabled?: boolean }>(), { touched: false, disabled: false })

type Field = 'domain' | 'ips' | 'note'
interface Row extends LocalDnsRow {
  key: number
  /** boxes left at least once */
  seen: Record<Field, boolean>
  /** focus left the whole row once */
  left: boolean
}

const id = useId()
const rowsEl = useTemplateRef<HTMLElement>('rowsEl')
const addEl = useTemplateRef<HTMLElement>('addEl')

let nextKey = 0
const withKeys = (list: readonly LocalDnsRow[]): Row[] => list.map(r => ({
  domain: r.domain,
  ips: r.ips,
  note: r.note,
  key: nextKey++,
  seen: { domain: false, ips: false, note: false },
  left: false,
}))
const rows = ref<Row[]>(withKeys(model.value))

const same = (a: readonly LocalDnsRow[], b: readonly LocalDnsRow[]) => JSON.stringify(a) === JSON.stringify(b)
watch(model, (m) => {
  // changed from outside (撤销修改, saved and reloaded)
  if (!same(m, compactLocalDnsRows(rows.value)))
    rows.value = withKeys(m)
})
function commit() {
  const next = compactLocalDnsRows(rows.value)
  if (!same(next, model.value))
    model.value = next
}

function setField(r: Row, f: Field, v: unknown) {
  r[f] = String(v ?? '')
  commit()
}
async function focusRow(i: number) {
  await nextTick()
  const row = rowsEl.value?.querySelectorAll('.sy-ldns-rec')[i]
  if (row)
    row.querySelector('input')?.focus()
  else addEl.value?.querySelector('button')?.focus()
}
function add() {
  if (rows.value.length >= MAX_LOCAL_DNS)
    return
  rows.value.push(...withKeys([{ domain: '', ips: '', note: '' }]))
  focusRow(rows.value.length - 1)
}
function remove(i: number) {
  rows.value.splice(i, 1)
  commit()
  focusRow(Math.min(i, rows.value.length - 1))
}
/** focus moved out of the row (not just to the next box of it) */
function onRowLeave(e: FocusEvent, r: Row) {
  const next = e.relatedTarget as Node | null
  if (!next || !(e.currentTarget as HTMLElement).contains(next))
    r.left = true
}

const checks = computed(() => checkLocalDnsRows(rows.value))
/** the problems / warning of row i that should show now */
function shown(i: number) {
  const r = rows.value[i]!
  const c = checks.value[i]!
  const all = props.touched || r.left
  const show = (problem: string, missing: boolean, f: Field) => (problem && (missing ? all : all || r.seen[f]) ? problem : '')
  const domain = c.duplicate ? c.domainProblem : show(c.domainProblem, c.domainMissing, 'domain')
  const ips = show(c.ipsProblem, c.ipsMissing, 'ips')
  const note = c.noteProblem
  const warning = all || r.seen.ips ? c.warning : ''
  // keyed by box, so a message that changes while typing updates its alert instead of a new one being announced
  const errors = ([['domain', domain], ['ips', ips], ['note', note]] as const).filter(([, m]) => m).map(([f, m]) => ({ f, m }))
  return { domain, ips, note, warning, errors, any: !!(domain || ips || note || warning) }
}
const shownRows = computed(() => rows.value.map((_, i) => shown(i)))
const filled = computed(() => checks.value.filter(c => !c.empty).length)
const full = computed(() => rows.value.length >= MAX_LOCAL_DNS)
const msgId = (r: Row) => `${id}-${r.key}-msg`
</script>

<template>
  <div class="sy-ldns">
    <div v-if="!rows.length" ref="addEl" class="sy-ldns-empty">
      <div class="text-body">
        还没有本地解析。家里的服务用域名访问时，可以让局域网设备直接连到它的内网 IP。
      </div>
      <div class="text-body-sm text-sy-muted">
        例如 <span class="mono">git.example.com → 192.168.1.10</span>
      </div>
      <div class="text-body-sm text-sy-muted">
        适合：域名在外面能打开，在家里却打不开或很慢
      </div>
      <div>
        <a-button size="small" :disabled="disabled" @click="add">
          <template #icon>
            <PlusOutlined />
          </template>
          添加一条
        </a-button>
      </div>
    </div>

    <template v-else>
      <div class="sy-ldns-grid sy-ldns-head text-body-sm font-500" aria-hidden="true">
        <span class="sy-ldns-c-domain">域名</span>
        <span class="sy-ldns-c-arrow" />
        <span class="sy-ldns-c-ips">内网 IP</span>
        <span class="sy-ldns-c-note">备注</span>
      </div>
      <div ref="rowsEl" class="sy-ldns-rows">
        <div
          v-for="(r, i) in rows" :key="r.key" class="sy-ldns-rec" role="group" :aria-label="`第 ${i + 1} 条本地解析`"
          @focusout="(e: FocusEvent) => onRowLeave(e, r)"
        >
          <div class="sy-ldns-grid">
            <a-input
              :value="r.domain" :disabled="disabled" class="mono sy-ldns-c-domain" placeholder="git.example.com"
              :status="shownRows[i]!.domain ? 'error' : undefined" :aria-invalid="!!shownRows[i]!.domain || undefined"
              :aria-describedby="shownRows[i]!.any ? msgId(r) : undefined" :aria-label="`第 ${i + 1} 条域名`"
              autocapitalize="off" autocorrect="off" spellcheck="false" autocomplete="off"
              @update:value="(v: unknown) => setField(r, 'domain', v)" @blur="r.seen.domain = true"
            />
            <ArrowRightOutlined class="sy-ldns-c-arrow text-sy-muted" aria-hidden="true" />
            <a-input
              :value="r.ips" :disabled="disabled" class="mono sy-ldns-c-ips" placeholder="192.168.1.10"
              :status="shownRows[i]!.ips ? 'error' : shownRows[i]!.warning ? 'warning' : undefined" :aria-invalid="!!shownRows[i]!.ips || undefined"
              :aria-describedby="shownRows[i]!.any ? msgId(r) : undefined" :aria-label="`第 ${i + 1} 条内网 IP`"
              autocapitalize="off" autocorrect="off" spellcheck="false" autocomplete="off"
              @update:value="(v: unknown) => setField(r, 'ips', v)" @blur="r.seen.ips = true"
            />
            <a-input
              :value="r.note" :disabled="disabled" class="sy-ldns-c-note" placeholder="备注（可选）"
              :status="shownRows[i]!.note ? 'error' : undefined" :aria-invalid="!!shownRows[i]!.note || undefined"
              :aria-describedby="shownRows[i]!.any ? msgId(r) : undefined" :aria-label="`第 ${i + 1} 条备注`" autocomplete="off"
              @update:value="(v: unknown) => setField(r, 'note', v)" @blur="r.seen.note = true"
            />
            <a-button type="text" class="sy-ldns-c-del" :disabled="disabled" :aria-label="`删除第 ${i + 1} 条`" @click="remove(i)">
              <template #icon>
                <DeleteOutlined />
              </template>
            </a-button>
          </div>
          <div v-if="shownRows[i]!.any" :id="msgId(r)" class="sy-ldns-msgs">
            <span v-for="e in shownRows[i]!.errors" :key="e.f" role="alert" class="text-caption text-sy-bad">{{ e.m }}</span>
            <span v-if="shownRows[i]!.warning" class="text-caption text-sy-warn">{{ shownRows[i]!.warning }}</span>
          </div>
        </div>
      </div>
      <div class="sy-row flex-wrap">
        <a-button size="small" :disabled="disabled || full" @click="add">
          <template #icon>
            <PlusOutlined />
          </template>
          添加一条
        </a-button>
        <span v-if="full" class="text-caption text-sy-muted">最多 {{ MAX_LOCAL_DNS }} 条</span>
      </div>
      <span v-if="filled > MAX_LOCAL_DNS" role="alert" class="text-caption text-sy-bad">{{ LOCAL_DNS_MSG.tooMany }}</span>
      <span class="text-caption text-sy-muted">
        只对填的这个域名生效（不含子域名）；要包括所有子域名写 <span class="mono">*.example.com</span>，它不含 <span class="mono">example.com</span> 本身。几个 IP 用逗号或空格隔开。
      </span>
    </template>
  </div>
</template>

<style scoped>
.sy-ldns {
  display: grid;
  gap: 8px;
  min-width: 0;
}
.sy-ldns-empty {
  display: grid;
  gap: 6px;
  padding: 12px 14px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-ldns-rows {
  display: grid;
  gap: 8px;
}
.sy-ldns-rec {
  display: grid;
  gap: 4px;
  min-width: 0;
}
.sy-ldns-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) 16px minmax(0, 1fr) minmax(0, 0.8fr) 32px;
  grid-template-areas: 'domain arrow ips note del';
  align-items: center;
  gap: 8px;
}
.sy-ldns-head {
  color: var(--sy-muted);
}
.sy-ldns-c-domain { grid-area: domain; }
.sy-ldns-c-arrow { grid-area: arrow; }
.sy-ldns-c-ips { grid-area: ips; }
.sy-ldns-c-note { grid-area: note; }
.sy-ldns-c-del { grid-area: del; }
.sy-ldns-msgs {
  display: grid;
  gap: 2px;
}
/* below ~640px: one record per box, the boxes stacked (domain + delete / IPs / note) */
@media (max-width: 639px) {
  .sy-ldns-head { display: none; }
  .sy-ldns-rows { gap: 10px; }
  .sy-ldns-rec {
    padding: 10px;
    border: 1px solid var(--sy-line);
    border-radius: var(--sy-radius-md);
  }
  .sy-ldns-grid {
    grid-template-columns: minmax(0, 1fr) 32px;
    grid-template-areas: 'domain del' 'ips ips' 'note note';
  }
  .sy-ldns-c-arrow { display: none; }
}
</style>
