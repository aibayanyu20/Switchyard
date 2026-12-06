import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

// An input with a unit (GB, %, 天) or a button glued to it is an <a-space-compact> group, with
// <a-space-addon> for a text unit: addon-before / addon-after draw the unit as a separate box with
// mismatched corners and heights.

const root = fileURLToPath(new URL('../src', import.meta.url))

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory())
      walk(p, out)
    else if (p.endsWith('.vue'))
      out.push(p)
  }
  return out
}

const read = (rel: string) => readFileSync(join(root, rel), 'utf8')

test('no addon-before / addon-after anywhere in the UI', () => {
  const hits: string[] = []
  for (const f of walk(root)) {
    readFileSync(f, 'utf8').split('\n').forEach((l, i) => {
      if (/addon-?(?:before|after)\b|#addon(?:Before|After)\b/i.test(l))
        hits.push(`${f.slice(root.length + 1)}:${i + 1}`)
    })
  }
  assert.deepEqual(hits, [], `use <a-space-compact> + <a-space-addon> instead:\n${hits.join('\n')}`)
})

test('<a-space-addon> resolves (components.d.ts) and the grouped inputs use it', () => {
  assert.match(read('components.d.ts'), /ASpaceAddon: typeof import\('antdv-next'\)\['SpaceAddon'\]/)
  assert.match(read('components.d.ts'), /ASpaceCompact: typeof import\('antdv-next'\)\['SpaceCompact'\]/)
  const unit = (rel: string, u: string) => assert.match(read(rel), new RegExp(`<a-space-addon[^>]*>\\s*${u}\\s*</a-space-addon>`), `${rel}: ${u}`)
  unit('components/subscriptions/SubscriberEditForm.vue', 'GB')
  unit('components/subscriptions/RenewForm.vue', '天')
  unit('components/subscriptions/RenewForm.vue', 'GB')
  unit('components/traffic/TrafficQuotaForm.vue', 'GB')
  unit('components/traffic/TrafficQuotaForm.vue', '%')
  unit('components/device/ConnectGuide.vue', '网络名称')
  // 提醒阈值: [如 90][%][添加] is one group
  assert.match(read('components/traffic/TrafficQuotaForm.vue'), /<a-space-compact size="small">\s*<a-input-number[\s\S]*?<a-space-addon>%<\/a-space-addon>\s*<a-button[\s\S]*?添加\s*<\/a-button>\s*<\/a-space-compact>/)
  for (const rel of ['components/system/SettingsGeneral.vue', 'components/system/SettingsAdvanced.vue', 'components/onboarding/GettingStarted.vue'])
    assert.match(read(rel), /<a-space-compact[^>]*>\s*<a-(?:input|select)\b[\s\S]*?<a-button[\s\S]*?<\/a-space-compact>/, rel)
})
