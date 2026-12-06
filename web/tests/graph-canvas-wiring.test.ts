// 配置拓扑 diagrams on AntV X6: wiring the unit tests of the pure scene / view code cannot see.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const read = (rel: string) => readFileSync(join(root, rel), 'utf8')
const template = (src: string) => src.slice(src.indexOf('<template>'), src.lastIndexOf('</template>'))

const CANVASES = ['TopologyCanvas', 'RuleFlowCanvas', 'RouteSimulator'] as const

test('@antv/x6 is a dependency, imported by the one canvas component', () => {
  const pkg = JSON.parse(read('package.json'))
  assert.match(pkg.dependencies['@antv/x6'], /^\^3\./)
  const canvas = read('src/components/graph/GraphCanvas.vue')
  assert.match(canvas, /import \{ Edge, Graph \} from '@antv\/x6'/)
  // X6 3.x imports tslib but only lists it as a devDependency: pnpm must add it
  assert.match(read('pnpm-workspace.yaml'), /packageExtensions:\n {2}'@antv\/x6':\n {4}dependencies:\n {6}tslib: \^2/)
  // edges inherit the bare Edge (no default #333 stroke / arrowhead)
  assert.match(canvas, /registerEdge\('sy-edge', \{ inherit: Edge,/)
  // the pure helpers stay X6-free (node:test runs them without a DOM)
  for (const f of ['src/utils/graphView.ts', 'src/utils/graphScenes.ts'])
    assert.doesNotMatch(read(f), /@antv\/x6/, f)
})

test('every diagram draws through GraphCanvas, none hand-writes its SVG any more', () => {
  for (const c of CANVASES) {
    const src = read(`src/components/topology/${c}.vue`)
    assert.match(template(src), /<GraphCanvas\b/, c)
    assert.doesNotMatch(template(src), /<svg\b/, `${c}: no hand-written <svg>`)
    assert.doesNotMatch(template(src), /overflow-(x-)?auto/, `${c}: no scroll box around the graph`)
  }
  // the cards embed the canvas directly (no max-h scroll box)
  for (const f of ['TopologyCard', 'DeviceRouteMap']) {
    const t = template(read(`src/components/topology/${f}.vue`))
    assert.match(t, /<TopologyCanvas\b[^>]*\bcompact\b/, f)
    assert.doesNotMatch(t, /max-h-\[320px\] overflow-auto/, f)
  }
})

test('X6 cells are styled through :deep (they are not part of the component template)', () => {
  for (const c of CANVASES) {
    const src = read(`src/components/topology/${c}.vue`)
    const css = src.slice(src.indexOf('<style'))
    for (const cls of { TopologyCanvas: ['.topo-edge', '.topo-rect', '.topo-label'], RuleFlowCanvas: ['.cg-edge', '.cg-rect', '.cg-dns'], RouteSimulator: ['.sim-path', '.sim-rect', '.sim-swatch'] }[c])
      assert.ok(css.includes(`:deep(${cls}`), `${c}: ${cls} is :deep`)
  }
})

test('GraphCanvas: pan / zoom by mouse, touch and keyboard; 适应画布 and 重置 buttons', () => {
  const src = read('src/components/graph/GraphCanvas.vue')
  const t = template(src)
  for (const ev of ['@pointerdown', '@pointermove', '@pointerup', '@pointercancel', '@wheel', '@keydown', '@click'])
    assert.ok(t.includes(ev), ev)
  assert.match(t, /tabindex="0"/)
  assert.match(t, /role="toolbar"/)
  for (const label of ['适应画布', '重置', 'aria-label="缩小"', 'aria-label="放大"'])
    assert.ok(t.includes(label), label)
  // the canvas owns touch gestures (pinch, one-finger pan); X6's own panning / wheel are off
  assert.match(src, /touch-action: none;/)
  assert.match(src, /panning: false,\s*mousewheel: false,\s*interacting: false,/)
  // keys: Enter / Space open a box, arrows pan, + - zoom, 0 resets, F fits, Esc clears
  for (const k of [`'Enter'`, `' '`, `'ArrowLeft'`, `'+'`, `'-'`, `'0'`, `'f'`, `'Escape'`])
    assert.ok(src.includes(k), k)
  // a drag is never a click; focus from a press does not pan the view
  assert.match(src, /if \(suppressClick\) \{/)
  assert.match(src, /if \(!pressFocus\)\s*reveal\(id\)/)
  // the canvas never forces a horizontal scroll bar (phones: 390 px)
  assert.match(src, /\.sy-graph \{[^}]*max-width: 100%;/)
  assert.match(src, /\.sy-graph-viewport \{[^}]*overflow: hidden;/)
})

test('opening zoom: readable floor everywhere, the 线路 map anchored on its entry and taller on desktop', () => {
  const canvas = read('src/components/graph/GraphCanvas.vue')
  assert.match(canvas, /readable: READABLE_ZOOM,/)
  assert.doesNotMatch(canvas, /openFit/, 'cards open by the same rule (fit when readable, else the floor)')
  for (const c of CANVASES)
    assert.doesNotMatch(read(`src/components/topology/${c}.vue`), /:readable=/, `${c} uses the default floor`)
  const topo = read('src/components/topology/TopologyCanvas.vue')
  assert.match(topo, /:anchor="entryId"/)
  assert.match(topo, /b\.kind === 'inbound'/)
  assert.match(topo, /:max-vh="compact \? 0\.5 : phone \? 0\.65 : 1"/)
  assert.match(topo, /:reserve="compact \|\| phone \? 0 : 96"/)
})

test('phones can switch 线路 and 规则走向 to the graph', () => {
  const topo = read('src/views/TopologyView.vue')
  assert.match(topo, /<a-segmented v-if="!phone" v-model:value="shownView"/)
  // on phones the header extras fold into a menu: the switch sits on the card
  assert.match(topo, /<a-segmented v-if="phone" v-model:value="shownView"/)
  assert.doesNotMatch(topo, /showList = computed\(\(\) => phone\.value \|\|/)
  const flow = read('src/components/topology/RuleFlowView.vue')
  assert.match(flow, /<a-segmented v-if="phone" v-model:value="phoneView"/)
  assert.match(flow, /<RuleFlowList v-if="phone && phoneView === 'list'"/)
})
