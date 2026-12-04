// Pure helpers for 「连接方式」 (v0.27): the SSH login to a server goes through another one of
// 我的服务器. No Vue, no API calls (unit-tested in tests/ssh-via.test.ts). Mirrors
// internal/api/sshvia.go where noted.

import type { Relay, RelayProbeFail } from '../api/types.ts'
import type { FetchServerOption } from './fetchVia.ts'
import { fetchServerUnusable } from './fetchVia.ts'
import { hasRelayRole, isExitServer } from './servers.ts'

export const SSH_DIRECT_LABEL = '直接连接'
export const SSH_VIA_HELP = '国内连不上这台机器时，选一台能连上它的服务器，登录和安装都从那台走'

/** A relay is dialled from home whatever its 连接方式 says. */
export const SSH_VIA_RELAY_NOTE = '经由别的服务器只用于登录和安装。上网时仍然从家里直接连这台中转机，家里连不上它，它就不能当中转机。'

type ViaServer = Pick<Relay, 'id' | 'name' | 'host' | 'sshPort' | 'hasCredentials' | 'hostKeyFingerprint' | 'sshViaId'>

/** The machine being connected to (id = its record, when there is one). */
export interface SshViaSelf {
  id?: number
  host: string
  sshPort: number
}

/** A failed probe and the server it went through (0 = direct). */
export type ProbeFailure = RelayProbeFail & { via: number }

export function sameMachine(a: Pick<Relay, 'host' | 'sshPort'>, b: Pick<Relay, 'host' | 'sshPort'>): boolean {
  return a.host.trim().toLowerCase() === b.host.trim().toLowerCase() && a.sshPort === b.sshPort
}

/** Why no login can go through a server ('' = it can; mirrors sshViaUnusable). */
export function sshViaUnusable(r: Pick<Relay, 'hasCredentials' | 'hostKeyFingerprint' | 'sshViaId'>): string {
  return r.sshViaId ? '它自己也要经由别的服务器连接' : fetchServerUnusable(r)
}

const isSelf = (r: ViaServer, self: SshViaSelf) => r.id === self.id || sameMachine(r, self)

/**
 * Options of 「连接方式」: 直接连接 first, then every other server; unusable ones are disabled with
 * the reason. The current value is always listed, so the form shows what is chosen.
 */
export function sshViaOptions(servers: readonly ViaServer[], self: SshViaSelf, current = 0): FetchServerOption[] {
  const out: FetchServerOption[] = [{ label: SSH_DIRECT_LABEL, value: 0, disabled: false, hint: '' }]
  for (const s of servers) {
    const me = isSelf(s, self)
    if (me && s.id !== current)
      continue
    const hint = me ? '就是这台机器自己' : sshViaUnusable(s)
    out.push({ label: `经由 ${s.name}`, value: s.id, disabled: !!hint && s.id !== current, hint })
  }
  return out
}

/** Names of the servers logged in to through server id. */
export function sshViaUsers(servers: readonly Pick<Relay, 'id' | 'name' | 'sshViaId'>[], id: number): string[] {
  return servers.filter(s => s.id !== id && s.sshViaId === id).map(s => s.name)
}

/**
 * What to do when a server logged in to through another one (jump) cannot be reached from here:
 * '' = nothing special, the usual 安全组 / 端口映射 advice applies. Mirrors relay.OpenPortsHint.
 */
export function sshViaUnreachable(
  r: Pick<Relay, 'sshViaId' | 'viaRelayId' | 'inbounds'>,
  jump: Pick<Relay, 'name' | 'roleRelay' | 'inbounds'> | null | undefined,
): string {
  if (!r.sshViaId)
    return ''
  if (!isExitServer(r))
    return SSH_VIA_RELAY_NOTE
  if (r.viaRelayId)
    return ''
  const why = '这台服务器是经由另一台连接的，从家里多半直接连不上它。'
  if (!jump)
    return `${why}请在它的详情页「经过哪台中转」里选一台中转机。`
  return hasRelayRole(jump)
    ? `${why}请在它的详情页「经过哪台中转」里选「${jump.name}」。`
    : `${why}请先到「${jump.name}」的页面打开「中转功能」并重新部署，再在这台服务器的详情页「经过哪台中转」里选它。`
}

/** Saving this edit of r drops its saved login or its trusted fingerprint (mirrors handleUpdateRelay). */
export function sshViaLost(
  r: Pick<Relay, 'host' | 'sshPort' | 'sshUser' | 'authType' | 'hasCredentials'>,
  form: Pick<Relay, 'host' | 'sshPort' | 'sshUser' | 'authType'> & { saveCredentials: boolean },
  newCredentials: boolean,
): boolean {
  if (!sameMachine(r, form))
    return true
  const sameLogin = r.sshUser === form.sshUser.trim() && r.authType === form.authType
  return !form.saveCredentials || (!newCredentials && !(r.hasCredentials && sameLogin))
}

/**
 * The server to offer after a direct probe could not reach the machine (null = none): relay role
 * first (the nodes can use it too), then 运行中.
 */
export function sshViaOffer<T extends ViaServer & Pick<Relay, 'status' | 'roleRelay' | 'inbounds'>>(
  fail: Pick<ProbeFailure, 'code' | 'via'> | null,
  servers: readonly T[],
  self: SshViaSelf,
): T | null {
  if (!fail || fail.via || !['ssh_dns', 'ssh_timeout', 'ssh_refused'].includes(fail.code))
    return null
  const score = (s: T) => (hasRelayRole(s) ? 2 : 0) + (s.status === 'ready' ? 1 : 0)
  return servers.filter(s => !isSelf(s, self) && !sshViaUnusable(s)).sort((a, b) => score(b) - score(a))[0] ?? null
}
