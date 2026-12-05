// Pure helpers for 下载订阅经由 (download a subscription through one of 我的服务器 with its saved
// SSH login) and 节点经由中转机 (where the imported nodes connect). No Vue, no API calls
// (unit-tested in tests/fetch-via.test.ts). Mirrors internal/api/fetchvia.go where noted.

import type { ExternalSub, ExternalSubInput, Relay } from '../api/types.ts'

/** The two choices side by side; 0 = 直接下载 / 不经过中转. */
export interface ViaChoice {
  fetchServerId: number
  nodesRelayId: number
}

export const FETCH_DIRECT_LABEL = '直接下载（从面板所在机器）'
export const NODES_DIRECT_LABEL = '不经过中转（节点直接连接）'

/** One-line help shown under the two selects. */
export const VIA_HELP = '「下载订阅经由」只影响面板拿到节点列表这一步（订阅网址在本机打不开时用）；「节点经由中转机」影响以后每次使用这些节点上网，订阅链接里的外部节点不带中转。'

type FetchServer = Pick<Relay, 'id' | 'name' | 'hasCredentials' | 'hostKeyFingerprint'>

/** Why a server cannot carry downloads ('' = it can; mirrors fetchServerUnusable). */
export function fetchServerUnusable(r: Pick<Relay, 'hasCredentials' | 'hostKeyFingerprint'>): string {
  if (!r.hasCredentials)
    return '没有保存 SSH 凭据'
  if (!r.hostKeyFingerprint)
    return '还没有确认主机指纹'
  return ''
}

export interface FetchServerOption {
  label: string
  value: number
  disabled: boolean
  /** why it is disabled ('' when usable) */
  hint: string
}

/**
 * Options of 「下载订阅经由」: 直接下载 first, then every server (any role); servers without
 * saved credentials / host key are listed but disabled with the reason. The current value stays
 * selectable even when it became unusable, so the form still shows what is saved.
 */
export function fetchServerOptions(servers: FetchServer[], current = 0): FetchServerOption[] {
  const out: FetchServerOption[] = [{ label: FETCH_DIRECT_LABEL, value: 0, disabled: false, hint: '' }]
  for (const s of servers) {
    const hint = fetchServerUnusable(s)
    out.push({ label: s.name, value: s.id, disabled: !!hint && s.id !== current, hint })
  }
  return out
}

/** Whether any server can carry downloads (else the select only offers 直接下载). */
export function anyFetchServer(servers: Pick<Relay, 'hasCredentials' | 'hostKeyFingerprint'>[]): boolean {
  return servers.some(s => !fetchServerUnusable(s))
}

function nameOf(servers: Pick<Relay, 'id' | 'name'>[], id: number): string {
  return servers.find(s => s.id === id)?.name ?? `#${id}`
}

/** Chips for an external subscription: 「经 X 下载」「节点经 X」 (none when both are direct). */
export function viaChips(sub: Pick<ExternalSub, 'fetchServerId' | 'nodesRelayId'>, servers: Pick<Relay, 'id' | 'name'>[]): string[] {
  const out: string[] = []
  if (sub.fetchServerId)
    out.push(`经 ${nameOf(servers, sub.fetchServerId)} 下载`)
  if (sub.nodesRelayId)
    out.push(`节点经 ${nameOf(servers, sub.nodesRelayId)}`)
  return out
}

/** Form values of an existing subscription (or the defaults for a new one). */
export function viaChoiceOf(sub?: Pick<ExternalSub, 'fetchServerId' | 'nodesRelayId'> | null): ViaChoice {
  return { fetchServerId: sub?.fetchServerId ?? 0, nodesRelayId: sub?.nodesRelayId ?? 0 }
}

/**
 * The ExternalSubInput fields for the choices: only changed ones are sent when editing (absent =
 * keep), 0 becomes null (= direct). A new subscription sends only non-direct choices.
 */
export function viaPatch(next: ViaChoice, prev?: ViaChoice | null): Pick<ExternalSubInput, 'fetchServerId' | 'nodesRelayId'> {
  const out: Pick<ExternalSubInput, 'fetchServerId' | 'nodesRelayId'> = {}
  const base = prev ?? { fetchServerId: 0, nodesRelayId: 0 }
  if (next.fetchServerId !== base.fetchServerId)
    out.fetchServerId = next.fetchServerId || null
  if (next.nodesRelayId !== base.nodesRelayId)
    out.nodesRelayId = next.nodesRelayId || null
  return out
}
