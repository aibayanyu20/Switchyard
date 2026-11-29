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
