// v0.16 live device speed: formatting and the tiny sparkline. Pure, no Vue: unit-tested with node:test.

import type { DeviceActivity } from '../api/types.ts'
import { formatBytes } from './gateway.ts'

/** one sample of the device page's speed history (bytes/s) */
export interface SpeedSample {
  up: number
  down: number
  /** server polledAt (ISO) of this sample */
  at: string
}

/** bytes/s → '12.4 KB/s' (1024-based); 0 / negative / non-finite → '0 B/s' */
export function formatSpeed(bps: number | undefined | null): string {
  const n = typeof bps === 'number' && Number.isFinite(bps) && bps > 0 ? bps : 0
  return `${formatBytes(n)}/s`
}

/** header / card text for one device; null when unknown or offline (nothing to show) */
export function speedPair(a?: DeviceActivity | null): { up: string, down: string, idle: boolean } | null {
  if (!a || !a.online)
    return null
  const up = a.upRate ?? 0
  const down = a.downRate ?? 0
  return { up: formatSpeed(up), down: formatSpeed(down), idle: !(up > 0) && !(down > 0) }
}

/** the compact list line shows only while something is going on */
export function speedActive(a?: DeviceActivity | null): boolean {
  if (!a || !a.online)
    return false
  return (a.connections ?? 0) > 0 || (a.upRate ?? 0) > 0 || (a.downRate ?? 0) > 0
}

/**
 * SVG polyline `points` for one series, scaled to the max of both series (at least 1 KB/s so an
 * idle device draws a flat line at the bottom instead of noise at full height).
 * x spreads the samples over the full width; y = 0 is the top.
 */
export function sparkPath(samples: readonly SpeedSample[], w: number, h: number, key: 'up' | 'down'): string {
  if (samples.length < 2)
    return ''
  let max = 1024
  for (const s of samples)
    max = Math.max(max, finite(s.up), finite(s.down))
  const step = w / (samples.length - 1)
  const pad = 1
  return samples.map((s, i) => {
    const x = round(i * step)
    const y = round(pad + (h - 2 * pad) * (1 - finite(s[key]) / max))
    return `${x},${y}`
  }).join(' ')
}

function finite(n: number): number {
  return Number.isFinite(n) && n > 0 ? n : 0
}
function round(n: number): number {
  return Math.round(n * 10) / 10
}
