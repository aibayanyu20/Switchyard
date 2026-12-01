// v0.18 订阅用户 edit / 续期 forms and the 设为默认出口 node pick: pure helpers shared by the
// modal and the inline (drawer / wizard) versions. No Vue / API imports (tests/subscriberForm.test.ts).

import type { Subscriber, SubscriberInput, SubscriberRenewInput } from '../api/types.ts'
import { bytesToGb, endOfLocalDay, gbToBytes, localDate } from './subscriptions.ts'

export interface SubscriberFormState {
  name: string
  note: string
  /** 0 = none, -1 = let the server pick / create the first profile */
  ruleProfileId: number
  allServers: boolean
  serverIds: number[]
  quotaGb: number | null
  quotaResetDay: number
  /** local YYYY-MM-DD, '' = never */
  expiresAt: string
  includeExternal: boolean
  enabled: boolean
}

/** form state for editing `s`, or for a new user (`firstProfileId` = the first rule profile, if any) */
export function subscriberFormState(s: Subscriber | null, firstProfileId?: number): SubscriberFormState {
  return {
    name: s?.name ?? '',
    note: s?.note ?? '',
    ruleProfileId: s ? (s.ruleProfileId ?? 0) : (firstProfileId ?? -1),
    allServers: s ? s.allServers : true,
    serverIds: [...(s?.serverIds ?? [])],
    quotaGb: s?.quotaBytes ? bytesToGb(s.quotaBytes) : null,
    quotaResetDay: s ? s.quotaResetDay : 1,
    expiresAt: localDate(s?.expiresAt),
    includeExternal: s?.includeExternal ?? false,
    enabled: s?.enabled ?? true,
  }
}

export function subscriberFormProblems(f: SubscriberFormState): string[] {
  const p: string[] = []
  const n = f.name.trim()
  if (!n)
    p.push('请填写名字')
  else if ([...n].length > 64)
    p.push('名字最多 64 个字')
  if (!f.allServers && !f.serverIds.length)
    p.push('请至少选一台服务器，或选「全部服务器」')
  return p
}

export function subscriberFormInput(f: SubscriberFormState): SubscriberInput {
  return {
    name: f.name.trim(),
    note: f.note.trim(),
    ...(f.ruleProfileId >= 0 ? { ruleProfileId: f.ruleProfileId } : {}),
    allServers: f.allServers,
    serverIds: f.allServers ? [] : [...f.serverIds],
    quotaBytes: gbToBytes(f.quotaGb),
    quotaResetDay: f.quotaGb ? f.quotaResetDay : 0,
    expiresAt: f.expiresAt ? endOfLocalDay(f.expiresAt) : '',
    includeExternal: f.includeExternal,
    enabled: f.enabled,
  }
}

/** true when the form differs from what `s` (or an empty new user) would show */
export function subscriberFormDirty(f: SubscriberFormState, s: Subscriber | null, firstProfileId?: number): boolean {
  const a = subscriberFormInput(f)
  const b = subscriberFormInput(subscriberFormState(s, firstProfileId))
  return JSON.stringify(a) !== JSON.stringify(b)
}

// ---- 续期 ----

export interface RenewFormState {
  days: number | null
  addGb: number | null
  resetUsage: boolean
}

/** defaults: 30 more days when the user has an expiry, nothing otherwise */
export function renewFormState(s: { expiresAt: string | null } | null): RenewFormState {
  return { days: s?.expiresAt ? 30 : null, addGb: null, resetUsage: false }
}

export function renewValid(f: RenewFormState): boolean {
  return (f.days ?? 0) > 0 || (f.addGb ?? 0) > 0 || f.resetUsage
}

export function renewInput(f: RenewFormState): SubscriberRenewInput {
  const body: SubscriberRenewInput = {}
  if (f.days && f.days > 0)
    body.days = f.days
  const add = gbToBytes(f.addGb)
  if (add)
    body.addBytes = add
  if (f.resetUsage)
    body.resetUsage = true
  return body
}

// ---- 设为设备默认出口 ----

/** the generated node to preselect: lowest measured delay (failed / untested last), else the first id */
export function fastestNodeId(ids: number[], nodes: { id: number, latencyMs?: number | null }[]): number | undefined {
  const score = (ms: number | null | undefined) => (typeof ms === 'number' && ms >= 0 ? ms : Number.POSITIVE_INFINITY)
  let best: number | undefined
  let bestMs = Number.POSITIVE_INFINITY
  for (const id of ids) {
    const n = nodes.find(x => x.id === id)
    if (!n)
      continue
    const ms = score(n.latencyMs)
    if (best === undefined || ms < bestMs) {
      best = id
      bestMs = ms
    }
  }
  return best ?? ids[0]
}
