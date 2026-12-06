<script setup lang="ts">
import type { AlertActionKind, AlertLevel, ServerAlert } from '@/utils/serverAlerts'
import { CloseCircleFilled, InfoCircleFilled, WarningFilled } from '@antdv-next/icons'
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { useAlertAcks } from '@/composables/useAlertAcks'
import { alertActionDisabled, alertSig, alertsLabel, alertsPulse, topLevel } from '@/utils/serverAlerts'

/**
 * v0.31 the messages of one server behind one icon (card head, right of the name; the table's
 * name cell): ✕ circle = error (red), ! triangle = warning (amber), i circle = info, so colour is
 * never the only signal; a count when there is more than one. Errors and warnings pulse until the
 * list was opened once in this tab (sessionStorage, keyed by server id: the messages seen then; a
 * new or changed error pulses again, one that went away does not).
 *
 * Hover opens the list (read after it stayed open a moment); click / tap / Enter pins it open and
 * a second click closes it; Esc, a tap outside or Tab away close it. From the keyboard the focus
 * moves into the list (its links), and Tab past the last link goes on after the icon.
 */
const props = withDefaults(defineProps<{
  serverId: number
  alerts: ServerAlert[]
  /** render the list right after the icon (keeps the tab order); the table needs the body */
  inline?: boolean
  /** a job runs: the deploy / edit links are off, as on the card */
  busy?: boolean
  /** a check runs: 再检测一次 is off */
  testing?: boolean
}>(), { inline: false, busy: false, testing: false })
const emit = defineEmits<{ action: [kind: AlertActionKind] }>()

// ---- acknowledgements: one shared map per page load (the card and the table see the same) ----
const acks = useAlertAcks()
const sigs = computed(() => props.alerts.map(alertSig).join('\n'))
const top = computed(() => topLevel(props.alerts))
const pulse = computed(() => alertsPulse(props.alerts, acks.get(props.serverId)))
const label = computed(() => alertsLabel(props.alerts))

const ICON = { error: CloseCircleFilled, warning: WarningFilled, info: InfoCircleFilled } as const
const LEVEL_TEXT: Record<AlertLevel, string> = { error: '错误', warning: '注意', info: '提示' }

const open = ref(false)
/** how it was opened: hover closes on mouse-out; click / tap / Enter keeps it until closed */
const openedBy = ref<'hover' | 'click' | null>(null)
/** this opening counts as read (hover: after HOVER_READ_MS) */
const read = ref(false)
const wrap = ref<HTMLElement | null>(null)
const btn = ref<HTMLButtonElement | null>(null)
const pop = ref<HTMLElement | null>(null)
const descId = useId()
const popId = useId()
/** a mouse passing over the icon on its way elsewhere is not reading */
const HOVER_READ_MS = 600
let readTimer: ReturnType<typeof setTimeout> | undefined

function markRead() {
  clearTimeout(readTimer)
  read.value = true
  acks.set(props.serverId, props.alerts)
}
// a message that comes in while the list is open and read is seen too
watch(sigs, () => {
  if (open.value && read.value && props.alerts.length)
    acks.set(props.serverId, props.alerts)
})
function show(by: 'hover' | 'click') {
  open.value = true
  openedBy.value = by
  if (by === 'click')
    markRead()
  else if (!read.value)
    readTimer = setTimeout(() => open.value && markRead(), HOVER_READ_MS)
}
function close(refocus = false) {
  clearTimeout(readTimer)
  open.value = false
  openedBy.value = null
  read.value = false
  if (refocus)
    void nextTick(() => btn.value?.focus())
}
// no message left: the icon goes, and so does the list (it must not come back open by itself)
watch(() => props.alerts.length, (n) => {
  if (!n)
    close()
})

/** hover in / out (a list pinned by a click stays) */
function onOpenChange(v: boolean) {
  if (v) {
    if (!open.value)
      show('hover')
  }
  else if (openedBy.value !== 'click') {
    close()
  }
}
/** click / tap / Enter: pin it open, or close a pinned list; from the keyboard go into it */
function onClick(e: MouseEvent) {
  if (open.value && openedBy.value === 'click')
    return close()
  show('click')
  if (e.detail === 0)
    void focusInto()
}
async function focusInto() {
  await nextTick()
  for (let i = 0; i < 20; i++) {
    const el = pop.value
    if (el && el.offsetParent !== null) {
      const first = tabbables(el)[0]
      ;(first ?? el).focus({ preventScroll: true })
      return
    }
    await new Promise(r => requestAnimationFrame(r))
  }
}

const TABBABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
function tabbables(root: ParentNode): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(TABBABLE)).filter(x => x.offsetParent !== null || x === document.activeElement)
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && open.value) {
    e.stopPropagation()
    close(true)
  }
}
/**
 * Tab inside a list in the body (the table): Shift+Tab off the first link goes back to the icon,
 * Tab off the last one closes the list and goes on after the icon, as if the list sat there.
 */
function onPopKey(e: KeyboardEvent) {
  onKey(e)
  if (e.key !== 'Tab' || props.inline || !pop.value || !btn.value)
    return
  const items = tabbables(pop.value)
  const at = document.activeElement as HTMLElement | null
  if (e.shiftKey) {
    if (!items.length || at === items[0] || at === pop.value) {
      e.preventDefault()
      btn.value.focus()
    }
    return
  }
  if (!items.length || at === items.at(-1)) {
    e.preventDefault()
    const all = tabbables(document).filter(x => !pop.value!.contains(x))
    const next = all[all.indexOf(btn.value) + 1]
    close()
    ;(next ?? btn.value).focus()
  }
}
/** the focus left the icon and the list (Tab away): close */
function onFocusOut(e: FocusEvent) {
  const to = e.relatedTarget as Node | null
  if (!open.value || !to || wrap.value?.contains(to) || pop.value?.contains(to))
    return
  close()
}
// touch: a tap outside closes the list (hover-out does not happen there)
function onDocDown(e: PointerEvent) {
  const t = e.target as Node | null
  if (!t || btn.value?.contains(t) || pop.value?.contains(t))
    return
  close()
}
watch(open, (o) => {
  if (o)
    document.addEventListener('pointerdown', onDocDown, true)
  else document.removeEventListener('pointerdown', onDocDown, true)
})
onBeforeUnmount(() => {
  clearTimeout(readTimer)
  document.removeEventListener('pointerdown', onDocDown, true)
})

function off(a: ServerAlert): boolean {
  return !!a.action && alertActionDisabled(a.action.kind, { busy: props.busy, testing: props.testing })
}
function act(a: ServerAlert) {
  if (!a.action || off(a))
    return
  close()
  emit('action', a.action.kind)
}

function container(trigger: HTMLElement): HTMLElement {
  return props.inline ? (wrap.value ?? trigger.parentElement ?? document.body) : document.body
}
</script>

<template>
  <span v-if="alerts.length" ref="wrap" class="sy-sa" @focusout="onFocusOut" @keydown="onKey">
    <a-popover
      :open="open"
      :trigger="['hover']"
      placement="bottom"
      :mouse-enter-delay="0.15"
      :mouse-leave-delay="0.2"
      :get-popup-container="container"
      :styles="{ root: { maxWidth: 'min(364px, 100vw)', paddingInline: '12px' } }"
      @open-change="onOpenChange"
    >
      <template #content>
        <div :id="popId" ref="pop" class="sy-sa-pop" role="dialog" :aria-label="label" tabindex="-1" @keydown="onPopKey" @focusout="onFocusOut">
          <ul class="sy-sa-list">
            <li v-for="a in alerts" :key="a.key" class="sy-sa-item" :class="`sy-sa-${a.level}`">
              <component :is="ICON[a.level]" class="sy-sa-i" aria-hidden="true" />
              <div class="sy-sa-body">
                <div class="sy-sa-title">
                  <span class="sr-only">{{ LEVEL_TEXT[a.level] }}：</span>{{ a.title }}
                </div>
                <div class="sy-sa-text sy-break">
                  {{ a.text }}
                </div>
                <a-button v-if="a.action" type="link" size="small" class="sy-sa-act" :disabled="off(a)" @click="act(a)">
                  {{ a.action.label }}
                </a-button>
              </div>
            </li>
          </ul>
        </div>
      </template>
      <button
        ref="btn"
        type="button"
        class="sy-sa-btn"
        :class="[`sy-sa-btn-${top}`, { 'sy-sa-pulse': pulse }]"
        :aria-label="label"
        aria-haspopup="dialog"
        :aria-expanded="open"
        :aria-controls="open ? popId : undefined"
        :aria-describedby="descId"
        @click="onClick"
      >
        <component :is="ICON[top!]" class="sy-sa-btn-i" aria-hidden="true" />
        <span v-if="alerts.length > 1" class="sy-sa-n sy-num" aria-hidden="true">{{ alerts.length }}</span>
      </button>
    </a-popover>
    <!-- the whole list for screen readers without opening it -->
    <span :id="descId" class="sr-only">{{ alerts.map(a => `${LEVEL_TEXT[a.level]}：${a.title}，${a.text}`).join('；') }}</span>
  </span>
</template>

<style scoped>
.sy-sa {
  flex: none;
  display: inline-flex;
  align-items: center;
}
.sy-sa-btn {
  position: relative;
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 22px;
  min-width: 22px;
  padding: 0 4px;
  border: 0;
  border-radius: 11px;
  background: transparent;
  font: inherit;
  font-size: 14px;
  line-height: 1;
  cursor: pointer;
}
.sy-sa-btn:hover { background: var(--sy-neutral-soft); }
.sy-sa-btn-error { color: var(--sy-bad); }
.sy-sa-btn-warning { color: var(--sy-warn); }
.sy-sa-btn-info { color: var(--sy-faint); }
.sy-sa-btn-i { position: relative; z-index: 1; }
.sy-sa-n {
  position: relative;
  z-index: 1;
  font-size: 11px;
  line-height: 14px;
  font-weight: 600;
  color: var(--sy-fg);
}
/* the pulse: a soft ring that grows and fades (transform + opacity only), about every 2 s */
.sy-sa-pulse::before {
  content: '';
  position: absolute;
  top: 50%;
  left: 4px;
  width: 14px;
  height: 14px;
  margin-top: -7px;
  border-radius: 50%;
  background: currentColor;
  opacity: 0;
  pointer-events: none;
  animation: sy-sa-ring 2s ease-out infinite;
}
.sy-sa-pulse .sy-sa-btn-i { animation: sy-sa-blink 2s ease-in-out infinite; }
@keyframes sy-sa-ring {
  0% { transform: scale(1); opacity: .45; }
  70%, 100% { transform: scale(2.2); opacity: 0; }
}
@keyframes sy-sa-blink {
  0%, 100% { opacity: 1; }
  50% { opacity: .55; }
}
@media (prefers-reduced-motion: reduce) {
  .sy-sa-pulse::before { animation: none; display: none; }
  .sy-sa-pulse .sy-sa-btn-i { animation: none; }
}

/* the list */
.sy-sa-pop { max-width: 100%; outline: none; }
.sy-sa-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-sa-item {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
}
.sy-sa-i {
  flex: none;
  margin-top: 3px;
  font-size: 14px;
}
.sy-sa-error .sy-sa-i { color: var(--sy-bad); }
.sy-sa-warning .sy-sa-i { color: var(--sy-warn); }
.sy-sa-info .sy-sa-i { color: var(--sy-faint); }
.sy-sa-body { min-width: 0; }
.sy-sa-title {
  font-size: 13px;
  line-height: 20px;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-sa-text {
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-muted);
}
.sy-sa-act {
  height: 22px;
  padding: 0 !important;
  font-size: 12px;
}
</style>
