import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

// Arbitrary font sizes (text-[13px]) are banned in .vue files: use the text-caption /
// text-body-sm / text-body / text-title / text-page / text-display shortcuts (uno.config.ts).
// STRICT: any offender fails the test.
const STRICT = true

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

test('no arbitrary text-[Npx] font sizes in .vue files', () => {
  const hits: string[] = []
  for (const f of walk(root)) {
    const lines = readFileSync(f, 'utf8').split('\n')
    lines.forEach((l, i) => {
      if (/text-\[\d/.test(l))
        hits.push(`${f.slice(root.length + 1)}:${i + 1}`)
    })
  }
  if (hits.length) {
    const msg = `${hits.length} arbitrary font size(s):\n  ${hits.join('\n  ')}`
    if (STRICT)
      throw new Error(msg)
    console.warn(`[warn] ${msg}`)
  }
})
