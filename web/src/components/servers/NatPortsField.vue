<script setup lang="ts">
import type { NatRow } from '@/utils/natPorts'
import { ArrowRightOutlined, DeleteOutlined, PlusOutlined, SwapOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, useId, useTemplateRef, watch } from 'vue'
import { natPortsTextProblem, natRows, natRowsText, natUsable, parseNatPorts, pastedNatRows, swapNatRows } from '@/utils/natPorts'

/**
 * NAT 机器 (v0.21): 「只有部分端口能用」 switch + the forwarded ports, one group (外网端口 → 内网端口)
 * per row. The model stays text (30001-30010, 30001:443 = 外网:内网); a pasted list fills the rows.
 * Used by the add wizards and the server page.
 */
const nat = defineModel<boolean>('nat', { required: true })
const text = defineModel<string>('text', { required: true })
const props = withDefaults(defineProps<{ sshPort: number, disabled?: boolean, /** show problems of an empty field too */ touched?: boolean }>(), { disabled: false, touched: false })

const id = useId()
const rowsEl = useTemplateRef<HTMLElement>('rowsEl')

interface Row extends NatRow { key: number }
let nextKey = 0
const withKeys = (list: NatRow[]): Row[] => (list.length ? list : [{ public: '', local: '' }]).map(r => ({ ...r, key: nextKey++ }))
const rows = ref<Row[]>(withKeys(natRows(text.value)))

watch(text, (t) => {
  // changed from outside (another server, 撤销修改)
  if (t !== natRowsText(rows.value))
    rows.value = withKeys(natRows(t))
})
function commit() {
  text.value = natRowsText(rows.value)
}

/** Kept as typed: a character that does not belong there is reported, never dropped (80:80 is not 8080). */
function setPort(r: Row, side: keyof NatRow, v: unknown) {
  r[side] = String(v ?? '')
  commit()
}
async function focusRow(i: number) {
  await nextTick()
  rowsEl.value?.querySelectorAll('.sy-nat-row')[i]?.querySelector('input')?.focus()
}
/** 「30001:443, 30002:8443」 or a copied table: one group each */
function onPaste(e: ClipboardEvent, i: number) {
  const list = pastedNatRows(e.clipboardData?.getData('text') ?? '')
  if (!list)
    return
  e.preventDefault()
  const r = rows.value[i]!
  const at = r.public || r.local ? i + 1 : i
  rows.value.splice(at, at === i ? 1 : 0, ...withKeys(list))
  commit()
  focusRow(at + list.length - 1)
}
function add() {
  rows.value.push(...withKeys([]))
  focusRow(rows.value.length - 1)
}
function remove(i: number) {
  rows.value.splice(i, 1)
  if (!rows.value.length)
    rows.value = withKeys([])
  commit()
  focusRow(Math.min(i, rows.value.length - 1))
}
function swap() {
  rows.value = withKeys(swapNatRows(natRows(text.value)))
  commit()
}

const parsed = computed(() => parseNatPorts(text.value))
const problem = computed(() => (nat.value && (text.value.trim() || props.touched) ? natPortsTextProblem(text.value, props.sshPort) : ''))
const usable = computed(() => parsed.value.ports.filter(p => natUsable(p, props.sshPort)).length)
const canSwap = computed(() => natRows(text.value).some(r => r.local && r.local !== r.public))
const summary = computed(() => {
  const n = parsed.value.ports.length
  return n ? `共 ${n} 个端口，${usable.value} 个可以用${usable.value < n ? '（SSH 端口除外）' : ''}` : ''
})
</script>

<template>
  <div class="sy-nat">
    <div class="sy-row items-start gap-3">
      <a-switch v-model:checked="nat" :disabled="disabled" :aria-labelledby="`${id}-t`" />
      <div class="min-w-0">
        <div :id="`${id}-t`" class="text-body font-500">
          这是 NAT 机器（只有几个端口能用）
        </div>
        <div class="text-caption text-sy-muted">
          服务商只给了一个域名（或共享 IP）和几个端口时打开
        </div>
      </div>
    </div>
    <div v-if="nat" class="grid gap-2 min-w-0">
      <div class="sy-nat-grid text-body-sm" aria-hidden="true">
        <div>
          <div class="font-500">
            外网端口
          </div>
          <div class="text-caption text-sy-muted">
            从外面连的
          </div>
        </div>
        <span />
        <div>
          <div class="font-500">
            内网端口
          </div>
          <div class="text-caption text-sy-muted">
            这台机器自己的
          </div>
        </div>
      </div>
      <div ref="rowsEl" class="grid gap-2">
        <div v-for="(r, i) in rows" :key="r.key" class="sy-nat-grid sy-nat-row" role="group" :aria-label="`第 ${i + 1} 组端口`">
          <a-input
            :value="r.public" :disabled="disabled" class="mono" inputmode="text" autocomplete="off" placeholder="30001"
            :aria-label="`第 ${i + 1} 组外网端口`" @update:value="(v: unknown) => setPort(r, 'public', v)" @paste="(e: ClipboardEvent) => onPaste(e, i)"
          />
          <ArrowRightOutlined class="text-sy-muted" aria-hidden="true" />
          <a-input
            :value="r.local" :disabled="disabled" class="mono" inputmode="text" autocomplete="off" :placeholder="r.public || '和外网一样'"
            :aria-label="`第 ${i + 1} 组内网端口`" @update:value="(v: unknown) => setPort(r, 'local', v)" @paste="(e: ClipboardEvent) => onPaste(e, i)"
          />
          <a-button type="text" :disabled="disabled || (rows.length === 1 && !r.public && !r.local)" :aria-label="`删除第 ${i + 1} 组`" @click="remove(i)">
            <template #icon>
              <DeleteOutlined />
            </template>
          </a-button>
        </div>
      </div>
      <div class="flex flex-wrap gap-2">
        <a-button size="small" :disabled="disabled" @click="add">
          <template #icon>
            <PlusOutlined />
          </template>
          添加一组
        </a-button>
        <a-button v-if="canSwap" size="small" :disabled="disabled" @click="swap">
          <template #icon>
            <SwapOutlined />
          </template>
          内外网对调
        </a-button>
      </div>
      <span v-if="problem" role="alert" class="text-caption text-sy-bad nat-problem">{{ problem }}</span>
      <span v-else-if="summary" class="text-caption text-sy-ok">{{ summary }}</span>
      <span class="text-caption text-sy-muted">
        <template v-if="sshPort !== 22">分不清时看 SSH：你填的 {{ sshPort }} 是外网端口，它对应的内网端口一般是 22。</template>
        内网端口和外网一样时可以不填；连续的端口写成 <span class="mono">30001-30010</span>。
      </span>
    </div>
  </div>
</template>

<style scoped>
.sy-nat {
  display: grid;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  min-width: 0;
}
.sy-nat-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 16px minmax(0, 1fr) 32px;
  align-items: center;
  gap: 8px;
  max-width: 460px;
}
</style>
