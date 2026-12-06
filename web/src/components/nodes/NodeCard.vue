<script setup lang="ts">
import type { NodeChip } from './nodeUtils'
import type { Node } from '@/api/types'
import { EllipsisOutlined, ExclamationCircleFilled, LoadingOutlined } from '@antdv-next/icons'
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import ShareNodeModal from '@/components/servers/ShareNodeModal.vue'
import { useRelaysStore } from '@/stores/relays'
import { relativeTime } from '@/utils/cards'
import { confirm } from '@/utils/feedback'
import { formatTime, hostPort } from '@/utils/format'
import { relayStatusMeta } from '@/utils/relay'
import { NODE_LIVE_KEY, nodeRef } from '@/utils/traffic'
import { fitChipCount, latencyView, nodeMetaParts, routeChip, tileChips } from './nodeUtils'

/**
 * One node as a compact tile: three fixed lines, the same height in every state.
 *   1. checkbox · name (one line) · latency (click = test)          24px
 *   2. one chip line (the ones that do not fit go behind 「+N」) · ⋯   22px
 *   3. meta: 「N 台在用 · 今日 … · ↓ …」 or 「测于 …」 (one line, always reserved)  18px
 * Click opens the editor, the latency tests it, the checkbox selects for batch actions and ⋯
 * holds the rest. Colour means something only: the route, a problem, the rules link; protocol,
 * transport and security chips are neutral.
 */
const props = defineProps<{
  node: Node
  /** names of devices using this node */
  usedBy: string[]
  testing: boolean
  busy: boolean
  /** re-render tick for relative times */
  now: number
  /** show 「本节点专属规则（高级）」 */
  showRules?: boolean
  /** the name shown on the tile (grouped view: without the group's 「<label> · 」); default node.name */
  shortName?: string
}>()
const selected = defineModel<boolean>('selected', { default: false })
const emit = defineEmits<{
  edit: []
  remove: []
  toggle: [enabled: boolean]
  test: []
  copy: []
  rules: []
}>()

const relays = useRelaysStore()
// v0.16 live speed of this node (provided by NodesView; absent elsewhere)
const liveMap = inject(NODE_LIVE_KEY, null)
const live = computed(() => liveMap?.value?.[nodeRef(props.node.id)] ?? null)
const shown = computed(() => props.shortName || props.node.name)
const latencyTip = computed(() => {
  const at = props.node.latencyAt ? `测于 ${formatTime(props.node.latencyAt)}` : '还没有测速'
  return props.node.relayId && props.node.latencyAt ? `${at}（经中转机 ${relays.byId(props.node.relayId)?.name ?? `#${props.node.relayId}`} 测得）` : at
})
const testedAt = computed(() => relativeTime(props.node.latencyAt, props.now))
const nameTip = computed(() => `${props.node.name}\n${hostPort(props.node.server, props.node.port)}`)
const lat = computed(() => latencyView(props.node.latencyMs, { testing: props.testing, enabled: props.node.enabled }))
/** the global tone class (faint has none: neutral sets --tone to the faint colour) */
const latTone = computed(() => `sy-tone-${lat.value.tone === 'faint' ? 'neutral' : lat.value.tone}`)
const latTitle = computed(() => (props.node.enabled ? `${latencyTip.value}${testedAt.value ? `（${testedAt.value}）` : ''}，点击测速` : '节点已停用，启用后才能测速'))

// route chip (v0.30): 「经 X」 behind a relay (tone follows the relay's health), 「直连」 on the direct
// twin of such a node, nothing on the other nodes
const route = computed(() => {
  const r = props.node.relayId ? relays.byId(props.node.relayId) : undefined
  return routeChip(props.node, r, relays.loaded, r ? relayStatusMeta(r.status).label : '')
})
const ruleCount = computed(() => (props.node.rules ?? []).length)
const chips = computed(() => tileChips(props.node, route.value, props.showRules ? ruleCount.value : 0))
const CHIP_CLS: Record<NodeChip['tone'], string> = {
  neutral: '',
  plain: 'sy-chip-plain',
  accent: 'sy-chip-accent',
  warn: 'nt-chip-warn',
  bad: 'nt-chip-bad',
}

// ---- the chip line: one line; the chips that do not fit are listed behind 「+N」 ----
const chipRow = ref<HTMLElement | null>(null)
const hiddenKeys = ref<string[]>([])
/** 「+N」 sits right after the last chip that fits */
const moreLeft = ref(0)
/** room kept for 「+N」 while a chip is hidden (= .nt-chips-more padding-right) */
const MORE_ROOM = 36
const hiddenText = computed(() => chips.value.filter(c => hiddenKeys.value.includes(c.key)).map(c => c.text))
function measureChips() {
  const el = chipRow.value
  if (!el)
    return
  const items = Array.from(el.querySelectorAll<HTMLElement>('[data-chip]'))
  const cs = getComputedStyle(el)
  const gap = Number.parseFloat(cs.columnGap) || 4
  const widths = items.map(x => x.getBoundingClientRect().width)
  // the whole line (clientWidth includes the 「+N」 padding): the answer does not depend on it
  const fit = fitChipCount(widths, el.clientWidth, gap, MORE_ROOM)
  const keys = items.slice(fit).map(x => x.dataset.chip ?? '')
  if (keys.join('|') !== hiddenKeys.value.join('|'))
    hiddenKeys.value = keys
  moreLeft.value = widths.slice(0, fit).reduce((n, w, i) => n + w + (i ? gap : 0), 0) + (fit ? gap : 0)
}
let chipObserver: ResizeObserver | undefined
onMounted(() => {
  measureChips()
  if (typeof ResizeObserver !== 'undefined' && chipRow.value) {
    chipObserver = new ResizeObserver(() => measureChips())
    chipObserver.observe(chipRow.value)
  }
  // the chip widths change once the web font is in
  void document.fonts?.ready.then(() => measureChips())
})
onBeforeUnmount(() => chipObserver?.disconnect())
watch(() => chips.value.map(c => c.text).join('|'), () => void nextTick(measureChips))

// ---- the meta line ----
const meta = computed(() => nodeMetaParts(props.usedBy.length, live.value, props.node.latencyAt ? testedAt.value : ''))
const metaTip = computed(() => {
  const lines: string[] = []
  if (props.usedBy.length)
    lines.push(`谁在用：${props.usedBy.join('、')}`)
  if (meta.value.some(p => p.key === 'tested'))
    lines.push(latencyTip.value)
  return lines.join('\n')
})

// the tile: a click anywhere opens the editor, except on its own controls
function onTileClick(e: MouseEvent) {
  if ((e.target as HTMLElement | null)?.closest('button, a, .nt-check, .ant-dropdown, .nt-more-chip'))
    return
  emit('edit')
}

// v0.9: nodes generated by 我的服务器 are managed there (no delete; share instead of copy link)
const managed = computed(() => !!props.node.serverId)
// v0.10: nodes of an external subscription are refreshed by it (rename / enable / rules only)
const external = computed(() => !!props.node.extSubId)
const shareOpen = ref(false)
const router = useRouter()
const sourceLabel = computed(() => managed.value
  ? `来自我的服务器「${relays.byId(props.node.serverId)?.name ?? props.node.serverName ?? `#${props.node.serverId}`}」`
  : external.value ? `来自外部订阅「${props.node.extSubName || `#${props.node.extSubId}`}」` : '')
const menuItems = computed(() => [
  // facts that are only in the hover tooltip on a desktop (touch has none)
  { key: 'info', label: `${hostPort(props.node.server, props.node.port)} · ${props.usedBy.length ? `${props.usedBy.length} 台在用：${props.usedBy.join('、')}` : '还没有设备用它'}`, disabled: true },
  ...(sourceLabel.value ? [{ key: 'source', label: `${sourceLabel.value} ›` }] : []),
  { type: 'divider' as const },
  { key: 'edit', label: props.node.directTwin || props.node.viaTwin ? '查看' : managed.value || external.value ? '改名' : '编辑' },
  { key: 'test', label: '测速', disabled: props.testing || !props.node.enabled },
  managed.value ? { key: 'share', label: '分享链接 / 二维码' } : { key: 'copy', label: '复制链接', disabled: !props.node.shareLink },
  ...(props.showRules ? [{ key: 'rules', label: ruleCount.value ? `本节点专属规则（${ruleCount.value} 条）` : '本节点专属规则（高级）' }] : []),
  { key: 'toggle', label: props.node.enabled ? '停用' : '启用' },
  { type: 'divider' as const },
  props.node.directTwin
    ? { key: 'remove', label: '删除（到服务器详情关掉「同时保留直连节点」）', disabled: true }
    : props.node.viaTwin
      ? { key: 'remove', label: '删除（经额外中转的节点：到服务器详情里去掉这条中转）', disabled: true }
      : managed.value
      ? { key: 'remove', label: '删除（请到「我的服务器」移除协议）', disabled: true }
      : external.value
        ? { key: 'remove', label: '删除（由外部订阅管理）', disabled: true }
        : { key: 'remove', label: '删除', danger: true },
])

async function onMenu({ key }: { key: string | number }) {
  if (props.busy)
    return
  switch (key) {
    case 'source':
      if (managed.value)
        return void router.push({ name: 'servers' })
      return void router.push({ name: 'subscriptions', query: { tab: 'external', ext: String(props.node.extSubId) } })
    case 'edit':
      return emit('edit')
    case 'test':
      return emit('test')
    case 'copy':
      return emit('copy')
    case 'share':
      shareOpen.value = true
      return
    case 'rules':
      return emit('rules')
    case 'toggle':
      return emit('toggle', !props.node.enabled)
    case 'remove': {
      const ok = await confirm({
        title: `删除节点「${props.node.name}」？`,
        content: props.usedBy.length ? `正被「${props.usedBy.join('、')}」使用，需先改掉它们的出口或规则，否则删除会失败。` : '删除后不能恢复。',
        okText: '删除',
        danger: true,
      })
      if (ok)
        emit('remove')
    }
  }
}
</script>

<template>
  <div
    class="nt"
    :class="{ 'nt-on': selected, 'nt-off': !node.enabled }"
    @click="onTileClick"
  >
    <!-- 1. checkbox · name · latency -->
    <div class="nt-head">
      <span class="nt-check" @click.stop>
        <a-checkbox
          :checked="selected"
          :aria-label="`选择 ${node.name}`"
          @change="(e: any) => (selected = !!e.target.checked)"
        />
      </span>
      <button type="button" class="nt-name" :title="nameTip" :aria-label="`编辑 ${node.name}`" @click.stop="emit('edit')">
        {{ shown }}
      </button>
      <button
        type="button"
        class="nt-lat sy-num"
        :class="[`nt-lat-${lat.state}`, latTone]"
        :disabled="testing || !node.enabled"
        :aria-label="node.enabled ? `测速 ${node.name}` : `${node.name} 已停用，启用后才能测速`"
        :title="latTitle"
        @click.stop="emit('test')"
      >
        <LoadingOutlined v-if="lat.state === 'testing'" aria-hidden="true" />
        <template v-else-if="lat.state === 'ms'">
          <span class="nt-lat-v">{{ lat.value }}</span><span class="nt-lat-u">ms</span>
        </template>
        <template v-else>
          {{ lat.value }}
        </template>
      </button>
    </div>

    <!-- 2. one chip line · ⋯ -->
    <div class="nt-sub">
      <div ref="chipRow" class="nt-chips" :class="{ 'nt-chips-more': hiddenKeys.length }">
        <template v-for="c in chips" :key="c.key">
          <button
            v-if="c.act"
            type="button"
            class="sy-chip nt-chip nt-chip-btn"
            :class="[CHIP_CLS[c.tone], { 'nt-chip-hidden': hiddenKeys.includes(c.key) }]"
            :data-chip="c.key"
            :title="c.title"
            :tabindex="hiddenKeys.includes(c.key) ? -1 : undefined"
            @click.stop="emit('rules')"
          >
            {{ c.text }}
          </button>
          <span v-else class="sy-chip nt-chip" :class="[CHIP_CLS[c.tone], { 'nt-chip-hidden': hiddenKeys.includes(c.key) }]" :data-chip="c.key" :title="c.title">
            <ExclamationCircleFilled v-if="c.tone === 'warn' || c.tone === 'bad'" class="nt-chip-i" aria-hidden="true" />{{ c.text }}
          </span>
        </template>
        <a-tooltip v-if="hiddenKeys.length" :trigger="['hover', 'focus']">
          <template #title>
            <div v-for="t in hiddenText" :key="t">
              {{ t }}
            </div>
          </template>
          <span
            class="sy-chip nt-more-chip"
            :style="{ left: `${moreLeft}px` }"
            tabindex="0"
            :aria-label="`另外 ${hiddenKeys.length} 个：${hiddenText.join('、')}`"
            @click.stop
          >+{{ hiddenKeys.length }}</span>
        </a-tooltip>
      </div>
      <a-dropdown :menu="{ items: menuItems, onClick: onMenu }" :trigger="['click']" :disabled="busy" placement="bottomRight">
        <button type="button" class="nt-more" aria-label="更多操作" title="更多操作" :disabled="busy" @click.stop>
          <LoadingOutlined v-if="busy" />
          <EllipsisOutlined v-else />
        </button>
      </a-dropdown>
    </div>

    <!-- 3. meta line (always reserved) -->
    <a-tooltip :title="metaTip || undefined" placement="bottomLeft" :mouse-enter-delay="0.4">
      <div class="nt-meta sy-num">
        <template v-for="(p, i) in meta" :key="p.key">
          <span v-if="i && !(p.key === 'up' && meta[i - 1]?.key === 'down')" class="nt-meta-sep" aria-hidden="true">·</span>
          <span v-if="p.key === 'down'" class="nt-meta-rate"><span class="nt-down" aria-hidden="true">↓</span><span class="sr-only">下载</span>{{ p.text }}</span>
          <span v-else-if="p.key === 'up'" class="nt-meta-rate"><span class="nt-up" aria-hidden="true">↑</span><span class="sr-only">上传</span>{{ p.text }}</span>
          <span v-else :class="{ 'nt-meta-use': p.key === 'use' }">{{ p.text }}</span>
        </template>
      </div>
    </a-tooltip>
  </div>
  <ShareNodeModal v-if="managed" v-model:open="shareOpen" :node-id="node.id" :node-name="node.name" />
</template>

<style scoped>
/*
 * Fixed structure (every state draws the same three lines; nothing wraps):
 *   padding 12 + head 24 + 4 + chips 22 + 4 + meta 18 + padding 12 + borders 2 = 98px
 * Hover: a stronger border; selected: the accent border (as 我的服务器); disabled: a muted name,
 * 「—」 for the latency and the 已停用 chip (no opacity, no stripe: the text keeps its contrast).
 */
.nt {
  position: relative;
  display: grid;
  grid-template-rows: 24px 22px 18px;
  row-gap: 4px;
  align-content: start;
  min-width: 0;
  padding: 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  cursor: pointer;
  transition: border-color .15s ease-out, box-shadow .15s ease-out;
}
.nt:hover {
  border-color: var(--sy-line-strong);
  box-shadow: var(--sy-e1);
}
.nt-on,
.nt-on:hover {
  border-color: var(--sy-accent);
  box-shadow: 0 0 0 1px var(--sy-accent) inset;
}
.nt :focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 1px; border-radius: 4px; }
/* the chip line clips at its 22px box: the ring goes inside the chip, or its top and bottom are cut */
.nt-chips :focus-visible { outline-offset: -2px; border-radius: var(--sy-radius-sm); }

/* 1. head */
.nt-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  height: 24px;
}
.nt-check { display: inline-flex; flex: none; }
.nt-name {
  flex: 1;
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  text-align: left;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--sy-fg);
  cursor: pointer;
}
.nt-name:hover { color: var(--sy-accent); }
.nt-off .nt-name { color: var(--sy-muted); }
/* the latency: the number toned, a small untoned 「ms」; the words (超时 / 未测速 / —) on the same
   line height, right-aligned; min-width keeps the spinner from moving the name */
.nt-lat {
  display: inline-flex;
  align-items: baseline;
  justify-content: flex-end;
  flex: none;
  gap: 2px;
  min-width: 40px;
  height: 24px;
  padding: 0;
  border: 0;
  background: none;
  font-family: var(--sy-font-body);
  line-height: 24px;
  color: var(--tone);
  cursor: pointer;
}
.nt-lat-v { font-size: 16px; font-weight: 600; }
.nt-lat-u { font-size: 12px; font-weight: 400; color: var(--sy-faint); }
.nt-lat-bad { font-size: 14px; font-weight: 600; }
.nt-lat-none,
.nt-lat-off { font-size: 13px; color: var(--sy-faint); }
.nt-lat-testing { align-items: center; font-size: 14px; }
.nt-lat:disabled { cursor: default; }
/* light theme: the amber / green / red tokens are under 4.5:1 as text on white; the number is
   drawn a step darker (the same hue, mixed with fg). Dark theme keeps the tokens (all ≥ 4.5:1). */
:root[data-theme='light'] .nt-lat-ms,
:root[data-theme='light'] .nt-lat-bad { color: color-mix(in srgb, var(--tone) 80%, var(--sy-fg)); }
.nt-lat:hover:not(:disabled) .nt-lat-v,
.nt-lat-none:hover:not(:disabled),
.nt-lat-bad:hover:not(:disabled) { text-decoration: underline; text-underline-offset: 3px; }

/* 2. one chip line */
.nt-sub {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  height: 22px;
}
.nt-chips {
  position: relative;
  display: flex;
  flex: 1;
  flex-wrap: nowrap;
  gap: 4px;
  min-width: 0;
  height: 22px;
  overflow: hidden;
}
.nt-chips-more { padding-right: 36px; } /* = MORE_ROOM */
.nt-chip { flex: none; max-width: 144px; }
/* behind 「+N」: still laid out (measured), not drawn, not focusable, not read twice */
.nt-chip-hidden { visibility: hidden; }
/* a problem: the tinted ground and the icon carry the hue, the text stays fg (readable in light) */
.nt-chip-warn { background: var(--sy-warn-soft); color: var(--sy-fg); }
.nt-chip-bad { background: var(--sy-bad-soft); color: var(--sy-fg); }
.nt-chip-warn .nt-chip-i { color: var(--sy-warn); }
.nt-chip-bad .nt-chip-i { color: var(--sy-bad); }
.nt-chip-i { font-size: 12px; }
.nt-chip-btn {
  border: 0;
  font-family: inherit;
  cursor: pointer;
}
.nt-chip-btn:hover { text-decoration: underline; text-underline-offset: 3px; }
.nt-more-chip {
  position: absolute;
  top: 0;
  cursor: default;
}
.nt-more {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: none;
  color: var(--sy-muted);
  cursor: pointer;
}
.nt-more:disabled { cursor: default; }
.nt-more:hover:not(:disabled) { background: var(--sy-sunken); color: var(--sy-fg); }

/* 3. meta line: one line, always reserved */
.nt-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 18px;
  overflow: hidden;
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
  color: var(--sy-faint);
}
.nt-meta > span { flex: none; }
.nt-meta > span:last-child { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.nt-meta-use { color: var(--sy-muted); }
.nt-meta-rate { color: var(--sy-muted); }
.nt-down { color: var(--sy-down); margin-inline-end: 2px; }
.nt-up { color: var(--sy-up); margin-inline-end: 2px; }
:root[data-theme='light'] .nt-up { color: color-mix(in srgb, var(--sy-up) 80%, var(--sy-fg)); }
</style>
