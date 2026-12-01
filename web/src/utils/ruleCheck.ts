// v0.11 规则体检: wording for findings. Pure (tests/ruleCheck.test.ts).

import type { RuleCheckFinding } from '../api/types.ts'
import { panelSeverity, severityRank } from './configCheck.ts'

export interface FindingText {
  /** 「全局规则 #3 不会生效」 */
  title: string
  /** 「前面的前置全局规则 #1 已经把它的流量接走了（走 拦截）」 */
  detail: string
  /** what to do */
  hint: string
  /** v0.19: danger (red) / warn (orange) / info (grey) */
  tone: 'danger' | 'warn' | 'info'
}

/**
 * true when a covering rule sits in a layer that always comes first (e.g. a 前置 global rule
 * above a device or profile rule): the user cannot move the later rule in front of it.
 */
export function crossLayer(f: RuleCheckFinding): boolean {
  return f.by.some(b => b.layer !== f.rule.layer)
}

/** describe one finding; out() turns an outbound / target key into a label */
export function findingText(f: RuleCheckFinding, out: (key: string) => string): FindingText {
  const by = f.by.map(b => b.label).join('、') || '前面的规则'
  const byOut = [...new Set(f.by.map(b => out(b.out)))].join(' / ')
  const sample = (f.items ?? []).slice(0, 5).join('、')
  // v0.19: the server words its own findings (new kinds have no local wording)
  if (f.title) {
    return {
      title: f.title,
      detail: f.detail ?? '',
      hint: f.fix ?? '',
      tone: panelSeverity(f),
    }
  }
  const t = describe(f, by, byOut, sample)
  if (f.severity)
    t.tone = panelSeverity(f)
  if (!f.sameOutcome && crossLayer(f)) {
    const pre = f.by.some(b => b.layer === 'pre')
    t.hint = pre
      ? `${by} 排在它前面，没法把它移过去：可以让这台设备 / 本方案「不用」那条前置规则，或者到「分流规则」页修改它。`
      : `它和 ${by} 不在同一个列表里，没法直接调整顺序：改掉其中一条，或者在那边去掉这些条目。`
  }
  return t
}

function describe(f: RuleCheckFinding, by: string, byOut: string, sample: string): FindingText {
  switch (f.kind) {
    case 'duplicate':
      return {
        title: `${f.rule.label} 和 ${by} 条件完全一样`,
        detail: f.sameOutcome ? '出口也一样，这条是多余的。' : `它永远不会生效：流量都按 ${by} 走（${byOut}）。`,
        hint: f.sameOutcome ? '可以删掉这条。' : `如果想让它生效，把它移到 ${by} 前面。`,
        tone: f.sameOutcome ? 'info' : 'warn',
      }
    case 'shadowed':
      return {
        title: `${f.rule.label} 不会生效`,
        detail: `它的条件${f.total > 1 ? `（${f.total} 条）` : ''}都已被 ${by} 接走${f.sameOutcome ? '，而且出口一样' : `（走 ${byOut}）`}${sample ? `：${sample}${f.covered > 5 ? '…' : ''}` : ''}。`,
        hint: f.sameOutcome ? '这条是多余的，可以删掉。' : `想让它生效，把它移到 ${by} 前面，或在那边去掉这些条目。`,
        tone: f.sameOutcome ? 'info' : 'warn',
      }
    default:
      return {
        title: `${f.rule.label} 有 ${f.covered} / ${f.total} 个条目不会生效`,
        detail: `这些条目已被 ${by} 接走${f.sameOutcome ? '（出口一样）' : `（走 ${byOut}）`}：${sample}${f.covered > 5 ? '…' : ''}。`,
        hint: f.sameOutcome ? '重复的条目可以删掉。' : '如果这些条目应该按这条规则走，把它移到前面。',
        tone: f.sameOutcome ? 'info' : 'warn',
      }
  }
}

/** danger first, then findings that change routing (different outcome), then the harmless ones */
export function sortFindings(list: readonly RuleCheckFinding[]): RuleCheckFinding[] {
  return [...list].sort((a, b) => severityRank(panelSeverity(a)) - severityRank(panelSeverity(b)) || Number(a.sameOutcome) - Number(b.sameOutcome) || a.rule.effective - b.rule.effective)
}
