// v0.11 前置 / 后置 global rules. Pure (tests/ruleStages.test.ts).

import type { Rule } from '../api/types.ts'
import { rulesSnapshot } from './layers.ts'

/** the global list as the server returns it → 前置 (stage 'pre') and 后置 (everything else), order kept */
export function splitStages(rules: readonly Rule[]): { pre: Rule[], post: Rule[] } {
  const pre: Rule[] = []
  const post: Rule[] = []
  for (const r of rules)
    (r.stage === 'pre' ? pre : post).push(r)
  return { pre, post }
}

/** one list for PUT /api/rules/global: 前置 first (stage 'pre'), then 后置 (no stage); ids are kept */
export function joinStages(pre: readonly Rule[], post: readonly Rule[]): Rule[] {
  return [
    ...pre.map(r => ({ ...r, stage: 'pre' as const })),
    ...post.map((r) => {
      const { stage: _, ...rest } = r
      return rest as Rule
    }),
  ]
}

const sig = (r: Rule) => rulesSnapshot([r])
const matchSig = (r: Rule) => rulesSnapshot([{ ...r, enabled: true, outbound: 'direct', backups: undefined, note: '' }])

/**
 * JSON editing has no ids: give each parsed rule the id of an unused earlier rule that is
 * the same (first exactly, then with the same conditions), so per-device exclusions keep
 * pointing at it. Rules with no match stay new (id 0). `pool` order breaks ties.
 * A rule not saved yet gets its `replaces` back the same way.
 */
export function keepRuleIds(next: readonly Rule[], pool: readonly Rule[]): Rule[] {
  const seen = new Set<number>()
  const free = pool.filter(r => r.id > 0 && !seen.has(r.id) && seen.add(r.id))
  const used = new Set<number>()
  const out = next.map(r => ({ ...r, id: 0 }))
  for (const key of [sig, matchSig]) {
    for (const r of out) {
      if (r.id)
        continue
      const k = key(r)
      const hit = free.find(p => !used.has(p.id) && key(p) === k)
      if (hit) {
        r.id = hit.id
        used.add(hit.id)
      }
    }
  }
  const heirs = pool.filter(r => !r.id && r.replaces)
  for (const r of heirs.length ? out : []) {
    const hit = !r.id && heirs.find(p => matchSig(p) === matchSig(r))
    if (hit)
      r.replaces = hit.replaces
  }
  return out
}

/**
 * Before saving both stages: rules that lost their id (JSON editing in the other stage
 * after a move, …) get back the id of an unused saved rule that is the same, so exclusions
 * keep working. Ids already carried by a rule are never given twice.
 */
export function fillMissingIds(next: readonly Rule[], saved: readonly Rule[]): Rule[] {
  const taken = new Set(next.filter(r => r.id > 0).map(r => r.id))
  const pool = saved.filter(r => r.id > 0 && !taken.has(r.id))
  const missing = next.filter(r => !(r.id > 0))
  const filled = keepRuleIds(missing, pool)
  let k = 0
  return next.map(r => (r.id > 0 ? r : { ...r, id: filled[k++]!.id }))
}
