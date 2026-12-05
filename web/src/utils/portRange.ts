// 放行的端口区间 (v0.29): the ports the user opened in the cloud firewall once, e.g. 30000-30100.
// The ports the panel picks itself (转发端口, 订阅中转, new protocols, the relay port) come from it.
// Pure helpers, no Vue (unit-tested in tests/portRange.test.ts). Mirrors internal/relay/portrange.go.

import type { Relay } from '../api/types.ts'
import { isNat } from './natPorts.ts'

/** the panel only picks ports from here up */
const MIN_PICK_PORT = 1024
const MAX_SPANS = 32

export interface PortSpan { from: number, to: number }

/** Reads 「30000-30100, 40000」 (also ，、; or spaces between parts, ~ or : for the dash); parts sorted and merged. */
export function parsePortRange(text: string): { spans: PortSpan[], problem: string } {
  const parts = text
    .replace(/[，、;；]/g, ',')
    .replace(/[~～—–:：]/g, '-')
    .replace(/\s*-\s*/g, '-')
    .split(/[\s,]+/)
    .filter(Boolean)
  const fail = (problem: string) => ({ spans: [], problem })
  if (parts.length > MAX_SPANS)
    return fail(`端口区间最多写 ${MAX_SPANS} 段`)
  const spans: PortSpan[] = []
  for (const part of parts) {
    const m = /^(\d+)(?:-(\d+))?$/.exec(part)
    if (!m)
      return fail(`「${part}」不是端口号，请写成 30000-30100 这样`)
    const from = Number(m[1])
    const to = m[2] === undefined ? from : Number(m[2])
    for (const p of [from, to]) {
      if (p < 1 || p > 65535)
        return fail(`端口 ${p} 无效，端口号在 1-65535 之间`)
    }
    if (from > to)
      return fail(`「${part}」写反了：开始的端口要比结束的小，比如 ${to}-${from}`)
    spans.push({ from, to })
  }
  spans.sort((a, b) => a.from - b.from)
  const merged: PortSpan[] = []
  for (const sp of spans) {
    const last = merged[merged.length - 1]
    if (last && sp.from <= last.to + 1)
      last.to = Math.max(last.to, sp.to)
    else
      merged.push({ ...sp })
  }
  if (merged.length && rangeSize(merged) === 0)
    return fail(`端口区间里没有 ${MIN_PICK_PORT} 以上的端口：面板只会自动选 ${MIN_PICK_PORT}-65535 的端口`)
  return { spans: merged, problem: '' }
}

/** how many ports of spans the panel may pick (from 1024 up) */
export function rangeSize(spans: readonly PortSpan[]): number {
  return spans.reduce((n, sp) => n + (sp.to >= MIN_PICK_PORT ? sp.to - Math.max(sp.from, MIN_PICK_PORT) + 1 : 0), 0)
}

/** The normal way to write it (what the server stores): 「30000-30100, 40000」. */
export function formatPortRange(spans: readonly PortSpan[]): string {
  return spans.map(sp => (sp.from === sp.to ? String(sp.from) : `${sp.from}-${sp.to}`)).join(', ')
}

/** The typed text as the server will store it ('' when it has a problem). */
export function normalizePortRange(text: string): string {
  const { spans, problem } = parsePortRange(text)
  return problem ? '' : formatPortRange(spans)
}

/** The range applies to r (set, and not a NAT machine, which has its own list). */
export function hasPortRange(r: Pick<Relay, 'portRange' | 'natPorts'> | null | undefined): boolean {
  return !!r?.portRange && !isNat(r)
}

/** One line for the 中转 / 概况 cards, e.g. 「放行的端口区间：30000-30100（还有 95 个空闲）」; '' = none. */
export function portRangeSummary(r: Pick<Relay, 'portRange' | 'natPorts' | 'portRangeFree'>): string {
  if (!hasPortRange(r))
    return ''
  const free = r.portRangeFree ?? -1
  return `放行的端口区间：${r.portRange}${free >= 0 ? `（还有 ${free} 个空闲）` : ''}`
}

/** The gentle hint about ports clients already use outside the range ('' = none). */
export function outsideRangeHint(r: Pick<Relay, 'portRange' | 'natPorts' | 'portsOutsideRange'>): string {
  const list = r.portsOutsideRange ?? []
  if (!hasPortRange(r) || !list.length)
    return ''
  return `这些端口不在放行的端口区间里：${list.join('、')}。它们已经在用，面板不会自动改动（改了客户端就要重新导入）。`
    + '如果安全组里没有单独放行它们，可以在「出口协议」里把端口改成区间里的一个（中转端口：点「重新部署」，勾选「同时更换中转端口」并让端口留空，会自动从区间里选一个），然后重新部署、更新订阅。'
}
