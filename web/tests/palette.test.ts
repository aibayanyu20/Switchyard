import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { palette } from '../src/theme/palette.ts'

const css = readFileSync(new URL('../src/styles/global.css', import.meta.url), 'utf8')

function block(selector: string): Record<string, string> {
  const i = css.indexOf(`${selector} {`)
  assert.ok(i >= 0, `missing ${selector} block`)
  const body = css.slice(i, css.indexOf('}', i))
  const out: Record<string, string> = {}
  for (const m of body.matchAll(/--sy-([\w-]+):\s*([^;]+);/g))
    out[m[1]!] = m[2]!.trim().toLowerCase()
  return out
}

test('global.css :root matches palette.light', () => {
  const vars = block(':root')
  for (const [k, v] of Object.entries(palette.light))
    assert.equal(vars[k], v.toLowerCase(), `--sy-${k}`)
})

test('global.css dark block matches palette.dark', () => {
  const vars = block(':root[data-theme="dark"]')
  for (const [k, v] of Object.entries(palette.dark))
    assert.equal(vars[k], v.toLowerCase(), `--sy-${k} (dark)`)
})

test('code-bg is an alias of sunken', () => {
  assert.equal(palette.light['code-bg'], palette.light.sunken)
  assert.equal(palette.dark['code-bg'], palette.dark.sunken)
})

test('font stacks in global.css match palette.ts and name no unloaded web fonts', async () => {
  const { fontBody, fontMono } = await import('../src/theme/palette.ts')
  const root = css.slice(css.indexOf(':root {'), css.indexOf('}', css.indexOf(':root {')))
  assert.ok(root.includes(`--sy-font-body: ${fontBody};`), '--sy-font-body')
  assert.ok(root.includes(`--sy-font-mono: ${fontMono};`), '--sy-font-mono')
  for (const f of [fontBody, fontMono])
    assert.doesNotMatch(f, /IBM Plex|JetBrains/)
})

test('live traffic tokens: down = accent, up = signal (both themes)', () => {
  for (const p of [palette.light, palette.dark]) {
    assert.equal(p.down, p.accent)
    assert.equal(p.up, p.signal)
  }
})

// WCAG relative luminance contrast
function contrast(a: string, b: string): number {
  const lum = (h: string) => {
    const [r, g, bl] = [1, 3, 5].map(i => Number.parseInt(h.slice(i, i + 2), 16) / 255).map(v => v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
    return 0.2126 * r! + 0.7152 * g! + 0.0722 * bl!
  }
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x)
  return (hi! + 0.05) / (lo! + 0.05)
}

test('faint text stays readable (AA 4.5:1) on surface, bg and sunken', () => {
  for (const p of [palette.light, palette.dark]) {
    for (const bg of [p.surface, p.bg, p.sunken])
      assert.ok(contrast(p.faint, bg) >= 4.5, `faint ${p.faint} on ${bg}: ${contrast(p.faint, bg).toFixed(2)}`)
  }
})
