<script setup lang="ts">
import type { Node } from '@antv/x6'
import type { GraphScene, View } from '@/utils/graphView'
import { FullscreenExitOutlined, FullscreenOutlined, MinusOutlined, PlusOutlined } from '@antdv-next/icons'
import { Edge, Graph } from '@antv/x6'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import {
  canvasHeight,
  clampView,
  fitView,
  homeView,
  nodeAttrs,
  nodeMarkup,
  nodeSignature,
  pathEnds,
  pinchView,
  READABLE_ZOOM,
  revealView,
  sameView,
  wheelPan,
  wheelZoomFactor,
  ZOOM_MAX,
  ZOOM_MIN,
  zoomAt,
  zoomText,
} from '@/utils/graphView'

/**
 * Pan / zoom canvas for the 配置拓扑 diagrams, drawn with AntV X6. The diagram's own layout gives
 * the geometry (scene); this component only renders it and moves the view:
 * drag (mouse, one finger) pans · Ctrl/⌘ + wheel, trackpad pinch or two fingers zoom ·
 * a plain wheel scrolls the graph like a scroll box (the page once the graph is at its edge) ·
 * keyboard: Tab between boxes, Enter / Space to open, arrows pan, + / − zoom, 0 resets, F fits.
 */
const props = withDefaults(defineProps<{
  scene: GraphScene
  /** accessible name of the diagram */
  label: string
  /** the opening scale never goes below this (labels stay readable; pan instead) */
  readable?: number
  /** the entry box: when the graph opens at the readable floor and it would be below the fold, the view centres on it */
  anchor?: string | null
  minHeight?: number
  maxHeight?: number
  /** at most this share of the window height … */
  maxVh?: number
  /** … less this many pixels (room for the page header / toolbar) */
  reserve?: number
  /** small toolbar, no hint (cards) */
  compact?: boolean
}>(), { readable: READABLE_ZOOM, anchor: null, minHeight: 220, maxHeight: 900, maxVh: 0.72, reserve: 0, compact: false })

const emit = defineEmits<{
  /** a button node was clicked or pressed (Enter / Space) */
  activate: [id: string]
  /** the mouse moved onto a node / off every node */
  hover: [id: string | null]
  /** keyboard focus entered a node / left the diagram's nodes */
  focusNode: [id: string | null]
  /** a click on the empty canvas */
  blank: []
  escape: []
}>()

const viewport = ref<HTMLElement | null>(null)
const host = ref<HTMLElement | null>(null)
const graph = shallowRef<Graph | null>(null)
const vpWidth = ref(0)
const winH = ref(typeof window === 'undefined' ? 800 : window.innerHeight)
const view = ref<View>({ s: 1, tx: 0, ty: 0 })
/** the user moved the view: a resize or a data refresh keeps it (clamped) instead of re-homing */
const userMoved = ref(false)
/** 全屏: the diagram alone over the whole window (until Esc / 退出全屏) */
const expanded = ref(false)
/** the window less the expanded frame: 12 px padding top and bottom, the toolbar and its gap */
const EXPANDED_CHROME = 12 * 2 + 30 + 6

const content = computed(() => ({ w: props.scene.width, h: props.scene.height }))
const height = computed(() => {
  if (expanded.value)
    return Math.max(props.minHeight, winH.value - EXPANDED_CHROME)
  const max = Math.max(props.minHeight, Math.min(props.maxHeight, Math.round(winH.value * props.maxVh - props.reserve)))
  return canvasHeight(content.value, vpWidth.value || 800, { min: props.minHeight, max, readable: props.readable })
})
const vpSize = () => ({ w: vpWidth.value, h: height.value })
const nodeById = computed(() => new Map(props.scene.nodes.map(n => [n.id, n])))

// ---------------------------------------------------------------------------
// X6 setup
// ---------------------------------------------------------------------------

let registered = false
function registerShapes() {
  if (registered)
    return
  registered = true
  Graph.registerNode('sy-node', { markup: [{ tagName: 'g', selector: 'body' }], attrs: {} }, true)
  // inherit the bare Edge, not the 'edge' shape (its #333 stroke and arrowhead would leak in)
  Graph.registerEdge('sy-edge', { inherit: Edge, markup: [{ tagName: 'path', selector: 'line' }], attrs: { line: { connection: true, fill: 'none' } } }, true)
  // the layouts route every edge themselves: the connector just returns their path
  Graph.registerConnector('sy-raw', (_s, _t, _r, args) => String((args as { d?: string }).d ?? ''), true)
}

/** last applied (signature, attrs) per cell: unchanged cells are not touched at all */
const applied = new Map<string, { sig: string, attrs: string }>()

function focusedCellId(): string | null {
  const a = document.activeElement
  if (!a || !host.value?.contains(a))
    return null
  return a.closest('[data-cell-id]')?.getAttribute('data-cell-id') ?? null
}

function applyScene(scene: GraphScene) {
  const g = graph.value
  if (!g)
    return
  const refocus = focusedCellId()
  const want = new Set<string>()
  g.batchUpdate(() => {
    for (const n of scene.nodes) {
      want.add(n.id)
      const sig = nodeSignature(n)
      const attrs = nodeAttrs(n)
      const attrsKey = JSON.stringify(attrs)
      const prev = applied.get(n.id)
      const cell = g.getCellById(n.id) as Node | null
      if (!cell) {
        g.addNode({ id: n.id, shape: 'sy-node', x: n.x, y: n.y, width: n.w, height: n.h, zIndex: n.z ?? 3, markup: nodeMarkup(n), attrs })
      }
      else {
        const p = cell.getPosition()
        if (p.x !== n.x || p.y !== n.y)
          cell.setPosition(n.x, n.y)
        const sz = cell.getSize()
        if (sz.width !== n.w || sz.height !== n.h)
          cell.resize(n.w, n.h)
        if (prev?.sig !== sig) {
          cell.setMarkup(nodeMarkup(n))
          cell.setAttrs(attrs, { overwrite: true })
        }
        else if (prev.attrs !== attrsKey) {
          cell.setAttrs(attrs)
        }
        if ((cell.getZIndex() ?? 0) !== (n.z ?? 3))
          cell.setZIndex(n.z ?? 3)
      }
      applied.set(n.id, { sig, attrs: attrsKey })
    }
    for (const e of scene.edges) {
      want.add(e.id)
      const attrs = { line: { 'class': e.cls, 'stroke-width': e.width ?? null } }
      const attrsKey = JSON.stringify(attrs)
      const prev = applied.get(e.id)
      const cell = g.getCellById(e.id) as Edge | null
      const ends = pathEnds(e.d)
      if (!cell) {
        g.addEdge({ id: e.id, shape: 'sy-edge', source: ends.source, target: ends.target, connector: { name: 'sy-raw', args: { d: e.d } }, attrs, zIndex: e.z ?? 1 })
      }
      else {
        if (prev?.sig !== e.d) {
          cell.setSource(ends.source)
          cell.setTarget(ends.target)
          cell.setConnector({ name: 'sy-raw', args: { d: e.d } })
        }
        if (prev?.attrs !== attrsKey)
          cell.setAttrs(attrs)
        if ((cell.getZIndex() ?? 0) !== (e.z ?? 1))
          cell.setZIndex(e.z ?? 1)
      }
      applied.set(e.id, { sig: e.d, attrs: attrsKey })
    }
    for (const c of g.getCells()) {
      if (!want.has(c.id)) {
        applied.delete(c.id)
        c.remove()
      }
    }
  })
  // a re-rendered node loses keyboard focus: give it back
  if (refocus && !focusedCellId())
    focusNode(refocus)
}

function focusNode(id: string): boolean {
  const el = host.value?.querySelector<SVGGElement>(`[data-cell-id="${CSS.escape(id)}"] [tabindex]`)
  if (!el)
    return false
  el.focus({ preventScroll: true })
  return true
}

function setView(v: View) {
  view.value = v
  graph.value?.matrix({ a: v.s, b: 0, c: 0, d: v.s, e: v.tx, f: v.ty })
}
function userView(v: View) {
  userMoved.value = true
  setView(clampView(v, content.value, vpSize()))
}

/** 全屏 opens the whole graph enlarged to fill the window, up to this scale */
const EXPANDED_MAX_SCALE = 1.5
function home() {
  userMoved.value = false
  if (expanded.value) {
    setView(fitView(content.value, vpSize(), undefined, EXPANDED_MAX_SCALE))
    return
  }
  const a = props.anchor ? nodeById.value.get(props.anchor) : undefined
  setView(homeView(content.value, vpSize(), props.readable, undefined, a ? { y: a.y, h: a.h } : null))
}
function fit() {
  userMoved.value = true
  setView(fitView(content.value, vpSize(), undefined, expanded.value ? EXPANDED_MAX_SCALE : 1))
}
function zoomBy(f: number) {
  const vp = vpSize()
  userView(zoomAt(view.value, view.value.s * f, vp.w / 2, vp.h / 2))
}
/** pan the least so node `id` is in view */
function reveal(id: string) {
  const n = nodeById.value.get(id)
  if (!n)
    return
  const next = revealView(view.value, { x: n.x, y: n.y, w: n.w, h: n.h }, vpSize())
  if (!sameView(next, view.value))
    userView(next)
}
function setExpanded(on: boolean) {
  if (expanded.value === on)
    return
  expanded.value = on
  // the new size opens at its own home view (the whole graph, when it now fits)
  userMoved.value = false
  document.documentElement.classList.toggle('sy-graph-locked', on)
  if (on)
    viewport.value?.focus({ preventScroll: true })
}
function onWinKeydown(e: KeyboardEvent) {
  if (expanded.value && e.key === 'Escape') {
    e.preventDefault()
    setExpanded(false)
  }
}
defineExpose({ reveal, fit, home, focusNode })

let ro: ResizeObserver | undefined
function onWinResize() {
  winH.value = window.innerHeight
}
onMounted(() => {
  registerShapes()
  const vp = viewport.value!
  vpWidth.value = vp.clientWidth
  graph.value = new Graph({
    container: host.value!,
    width: vpWidth.value,
    height: height.value,
    autoResize: false,
    background: false,
    grid: false,
    async: false,
    panning: false,
    mousewheel: false,
    interacting: false,
    preventDefaultBlankAction: false,
    preventDefaultMouseDown: false,
    preventDefaultContextMenu: false,
    scaling: { min: ZOOM_MIN, max: ZOOM_MAX },
  })
  applyScene(props.scene)
  home()
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(() => {
      if (vp.clientWidth !== vpWidth.value)
        vpWidth.value = vp.clientWidth
    })
    ro.observe(vp)
  }
  window.addEventListener('resize', onWinResize)
  window.addEventListener('keydown', onWinKeydown)
})
onBeforeUnmount(() => {
  clearTimeout(pressTimer)
  ro?.disconnect()
  window.removeEventListener('resize', onWinResize)
  window.removeEventListener('keydown', onWinKeydown)
  document.documentElement.classList.remove('sy-graph-locked')
  graph.value?.dispose()
  graph.value = null
  applied.clear()
})

watch(() => props.scene, s => applyScene(s))
// a new size (window, data) re-homes the view unless the user moved it; then it is only kept in reach
watch([vpWidth, height, () => content.value.w, () => content.value.h], () => {
  graph.value?.resize(vpWidth.value, height.value)
  if (userMoved.value)
    setView(clampView(view.value, content.value, vpSize()))
  else
    home()
})

// ---------------------------------------------------------------------------
// pointer: drag to pan, two fingers to pinch; a drag is never a click
// ---------------------------------------------------------------------------

const pointers = new Map<number, { x: number, y: number }>()
let drag: { x: number, y: number, v: View, moved: boolean } | null = null
let pinch: { d: number, m: { x: number, y: number }, v: View } | null = null
let suppressClick = false
/** focus that comes with a press (mouse / touch) does not pan the view; Tab focus does */
let pressFocus = false
let pressTimer: ReturnType<typeof setTimeout> | undefined
const dragging = ref(false)

function local(e: PointerEvent) {
  const r = viewport.value!.getBoundingClientRect()
  return { x: e.clientX - r.left, y: e.clientY - r.top }
}
function twoFinger() {
  const [a, b] = [...pointers.values()]
  return { d: Math.hypot(a!.x - b!.x, a!.y - b!.y), m: { x: (a!.x + b!.x) / 2, y: (a!.y + b!.y) / 2 } }
}
function onPointerDown(e: PointerEvent) {
  if (e.pointerType === 'mouse' && e.button !== 0)
    return
  pressFocus = true
  clearTimeout(pressTimer)
  pointers.set(e.pointerId, local(e))
  if (pointers.size === 1) {
    const p = local(e)
    drag = { x: p.x, y: p.y, v: view.value, moved: false }
  }
  else if (pointers.size === 2) {
    const t = twoFinger()
    pinch = { d: t.d, m: t.m, v: view.value }
    drag = null
    suppressClick = true
  }
}
function onPointerMove(e: PointerEvent) {
  if (!pointers.has(e.pointerId))
    return
  const p = local(e)
  pointers.set(e.pointerId, p)
  if (pinch && pointers.size >= 2) {
    const t = twoFinger()
    userView(pinchView(pinch.v, pinch.d, t.d, pinch.m, t.m))
    return
  }
  if (!drag)
    return
  const dx = p.x - drag.x
  const dy = p.y - drag.y
  if (!drag.moved) {
    if (Math.hypot(dx, dy) < 4)
      return
    drag.moved = true
    dragging.value = true
    try {
      viewport.value?.setPointerCapture(e.pointerId)
    }
    catch {}
  }
  userView({ s: drag.v.s, tx: drag.v.tx + dx, ty: drag.v.ty + dy })
}
function onPointerEnd(e: PointerEvent) {
  if (!pointers.delete(e.pointerId))
    return
  if (drag?.moved)
    suppressClick = true
  if (pointers.size === 1 && pinch) {
    // one finger left after a pinch: keep panning from here
    const [p] = [...pointers.values()]
    drag = { x: p!.x, y: p!.y, v: view.value, moved: true }
    pinch = null
    return
  }
  if (pointers.size === 0) {
    pressTimer = setTimeout(() => { pressFocus = false }, 0)
    drag = null
    pinch = null
    dragging.value = false
    if (suppressClick)
      setTimeout(() => { suppressClick = false }, 0)
  }
}

function cellIdOf(target: EventTarget | null): string | null {
  const el = target instanceof Element ? target.closest('[data-cell-id]') : null
  return el && host.value?.contains(el) ? el.getAttribute('data-cell-id') : null
}
function onClick(e: MouseEvent) {
  if (suppressClick) {
    suppressClick = false
    return
  }
  const id = cellIdOf(e.target)
  const n = id ? nodeById.value.get(id) : undefined
  if (n?.button)
    emit('activate', n.id)
  else if (!n)
    emit('blank')
}

// ---- hover (mouse only: a tap must not leave a sticky preview) ----
let hovered: string | null = null
function setHover(id: string | null) {
  if (id === hovered)
    return
  hovered = id
  emit('hover', id)
}
function onPointerOver(e: PointerEvent) {
  if (e.pointerType !== 'mouse' || dragging.value)
    return
  const id = cellIdOf(e.target)
  setHover(id && nodeById.value.get(id) && !nodeById.value.get(id)!.inert ? id : null)
}

// ---- wheel ----
function onWheel(e: WheelEvent) {
  const vp = vpSize()
  if (e.ctrlKey || e.metaKey) {
    e.preventDefault()
    const r = viewport.value!.getBoundingClientRect()
    userView(zoomAt(view.value, view.value.s * wheelZoomFactor(e.deltaY, e.deltaMode, vp.h), e.clientX - r.left, e.clientY - r.top))
    return
  }
  const unit = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? vp.h : 1
  let dx = e.deltaX * unit
  let dy = e.deltaY * unit
  if (e.shiftKey && !dx) {
    dx = dy
    dy = 0
  }
  const next = wheelPan(view.value, dx, dy, content.value, vp)
  if (next) {
    e.preventDefault()
    userMoved.value = true
    setView(next)
  }
}

// ---- keyboard ----
const PAN = 80
function onKeydown(e: KeyboardEvent) {
  const id = cellIdOf(e.target)
  const n = id ? nodeById.value.get(id) : undefined
  if (n?.button && (e.key === 'Enter' || e.key === ' ')) {
    e.preventDefault()
    emit('activate', n.id)
    return
  }
  if (e.key === 'Escape') {
    if (expanded.value)
      return // the window listener closes 全屏 first
    emit('escape')
    return
  }
  if (e.altKey || e.ctrlKey || e.metaKey)
    return
  const step = e.shiftKey ? PAN * 3 : PAN
  const v = view.value
  switch (e.key) {
    case 'ArrowLeft': userView({ ...v, tx: v.tx + step }); break
    case 'ArrowRight': userView({ ...v, tx: v.tx - step }); break
    case 'ArrowUp': userView({ ...v, ty: v.ty + step }); break
    case 'ArrowDown': userView({ ...v, ty: v.ty - step }); break
    case '+':
    case '=': zoomBy(1.25); break
    case '-':
    case '_': zoomBy(0.8); break
    case '0': home(); break
    case 'f':
    case 'F': fit(); break
    default: return
  }
  e.preventDefault()
}
function onFocusIn(e: FocusEvent) {
  const id = cellIdOf(e.target)
  if (!id)
    return
  // Tab onto a box that is out of view: bring it in
  if (!pressFocus)
    reveal(id)
  emit('focusNode', id)
}
function onFocusOut(e: FocusEvent) {
  if (cellIdOf(e.target) && !cellIdOf(e.relatedTarget))
    emit('focusNode', null)
}

/** touch screens get the finger gestures, mouse / trackpad users the wheel */
const coarse = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches
const hint = coarse ? '单指拖动平移 · 双指缩放' : '拖动平移 · Ctrl + 滚轮缩放（触控板可双指捏合）'
const keysHelp = '方向键平移，加号和减号缩放，0 重置，F 适应画布，Esc 退出全屏'
const zoomLabel = computed(() => zoomText(view.value.s))
/** the dot grid moves and scales with the graph (kept between 10 and 40 px apart) */
const gridStyle = computed(() => {
  const v = view.value
  let g = 20 * v.s
  while (g < 10)
    g *= 2
  while (g > 40)
    g /= 2
  return { height: `${height.value}px`, backgroundSize: `${g}px ${g}px`, backgroundPosition: `${v.tx}px ${v.ty}px` }
})
</script>

<template>
  <div class="sy-graph" :class="{ 'is-compact': compact && !expanded, 'is-expanded': expanded }">
    <div class="sy-graph-bar">
      <span class="sy-graph-hint text-caption" aria-hidden="true">{{ hint }}</span>
      <div class="sy-graph-tools" role="toolbar" :aria-label="`${label}：缩放和位置`">
        <a-button size="small" aria-label="缩小" :disabled="view.s <= ZOOM_MIN + 1e-3" @click="zoomBy(0.8)">
          <template #icon>
            <MinusOutlined />
          </template>
        </a-button>
        <span class="sy-graph-zoom text-caption" :aria-label="`当前缩放 ${zoomLabel}`">{{ zoomLabel }}</span>
        <a-button size="small" aria-label="放大" :disabled="view.s >= ZOOM_MAX - 1e-3" @click="zoomBy(1.25)">
          <template #icon>
            <PlusOutlined />
          </template>
        </a-button>
        <a-button size="small" title="把整张图放进画布（F）" @click="fit">
          适应画布
        </a-button>
        <a-button size="small" title="回到打开时的大小和位置（0）" @click="home">
          重置
        </a-button>
        <a-button
          size="small"
          :title="expanded ? '退出全屏（Esc）' : '全屏查看，只看这张图'"
          :aria-label="expanded ? '退出全屏' : '全屏查看'"
          :aria-pressed="expanded"
          @click="setExpanded(!expanded)"
        >
          <template #icon>
            <FullscreenExitOutlined v-if="expanded" />
            <FullscreenOutlined v-else />
          </template>
        </a-button>
      </div>
    </div>
    <div
      ref="viewport"
      class="sy-graph-viewport"
      :class="{ 'is-dragging': dragging }"
      :style="gridStyle"
      tabindex="0"
      role="group"
      :aria-label="`${label}。${keysHelp}`"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="onPointerEnd"
      @pointercancel="onPointerEnd"
      @pointerover="onPointerOver"
      @pointerleave="setHover(null)"
      @click="onClick"
      @wheel="onWheel"
      @keydown="onKeydown"
      @focusin="onFocusIn"
      @focusout="onFocusOut"
    >
      <div ref="host" class="sy-graph-host" />
    </div>
  </div>
</template>

<style scoped>
.sy-graph {
  position: relative;
  min-width: 0;
  max-width: 100%;
}
.sy-graph-viewport {
  position: relative;
  overflow: hidden;
  width: 100%;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background-color: var(--sy-sunken);
  background-image: radial-gradient(var(--sy-line) 1px, transparent 1px);
  background-size: 20px 20px;
  cursor: grab;
  touch-action: none;
  user-select: none;
  -webkit-user-select: none;
  outline: none;
}
.sy-graph-viewport.is-dragging { cursor: grabbing; }
.sy-graph-viewport:focus-visible {
  border-color: var(--sy-accent);
  box-shadow: 0 0 0 2px var(--sy-accent-soft);
}
.sy-graph-host { position: absolute; inset: 0; }
.sy-graph-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px 12px;
  margin-bottom: 6px;
}
.sy-graph-hint {
  min-width: 0;
  color: var(--sy-muted);
}
.sy-graph-tools {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
}
.sy-graph-zoom {
  min-width: 40px;
  text-align: center;
  color: var(--sy-muted);
  font-variant-numeric: tabular-nums;
}
.is-compact .sy-graph-hint { display: none; }
/* 全屏: fixed over the page (no teleport: the diagrams' scoped :deep styles hang off this root) */
.sy-graph.is-expanded {
  position: fixed;
  inset: 0;
  z-index: 1000;
  max-width: none;
  padding: 12px;
  background: var(--sy-bg, var(--sy-surface));
}
.sy-graph.is-expanded .sy-graph-bar { min-height: 30px; }
:global(html.sy-graph-locked),
:global(html.sy-graph-locked body) { overflow: hidden; }

/* X6 cells: the diagrams style their own classes; these are shared */
.sy-graph-host :deep(.x6-node) { cursor: inherit; }
.sy-graph-host :deep(.x6-node .sy-gnode.is-button) { cursor: pointer; }
.sy-graph-host :deep(.x6-node .sy-gnode.is-inert),
.sy-graph-host :deep(.x6-edge) { pointer-events: none; }
.sy-graph-host :deep(.sy-gnode:focus) { outline: none; }
.sy-graph-host :deep(text) { user-select: none; }
</style>
