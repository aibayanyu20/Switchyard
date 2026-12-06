// Pure helpers for 添加节点 › 我的服务器 (v0.31): add one protocol to a server, or one more relay
// route to an exit. No Vue, no API calls (unit-tested in tests/addNode.test.ts). The dialog only
// uses the existing endpoints: PUT /api/servers/{id} (inbounds / viaRelayId / viaExtraIds) and
// POST /api/servers/{id}/deploy.

import type { CatalogEntry, InboundInput, Node, Relay } from '../api/types.ts'
import { assignNatPorts, isNat, natPortProblems } from './natPorts.ts'
import { hasPortRange } from './portRange.ts'
import { catalogIdOf, cloneSpec, extraRelayChoices, hasRelayRole, inboundLabel, isExitServer, portProblems, specProblems, toInboundInput, viaCandidates } from './servers.ts'

// ---- 在我的服务器上加一个协议 ----

type ProtoServer = Pick<Relay, 'inbounds' | 'natPorts' | 'portRange' | 'sshPort' | 'roleRelay' | 'listenPort'>

/** Catalog entries the server does not have yet (one per catalog id), recommended ones first. */
export function missingProtocols<E extends Pick<CatalogEntry, 'id' | 'recommended'>>(s: Pick<Relay, 'inbounds'>, entries: readonly E[]): E[] {
  const have = new Set((s.inbounds ?? []).map(ib => catalogIdOf(ib)))
  const out = entries.filter(e => !have.has(e.id))
  return [...out.filter(e => e.recommended), ...out.filter(e => !e.recommended)]
}

const relayOn = (s: ProtoServer) => hasRelayRole(s) && s.roleRelay !== false

/**
 * The full inbound list to save: the server's protocols as they are, then `added` with its port
 * picked like 修改协议 does: a NAT machine gives it a forwarded port; with 放行的端口区间 (or when the
 * preset port is taken) it is left to the server (自动, inside the range). A certificate protocol
 * (ACME) keeps its port. `added` is not changed.
 */
export function addProtocolSpecs(s: ProtoServer, added: InboundInput): InboundInput[] {
  const specs = [...(s.inbounds ?? []).map(ib => cloneSpec(toInboundInput(ib))), cloneSpec(added)]
  const last = specs[specs.length - 1]!
  if (isNat(s)) {
    const a = assignNatPorts(specs, { ports: s.natPorts ?? [], sshPort: s.sshPort, roleRelay: relayOn(s), relayPort: s.listenPort })
    specs.forEach((sp, i) => {
      if ((sp.port ?? 0) !== a.ports[i]) {
        sp.port = a.ports[i]!
        sp.portAuto = !sp.port
      }
    })
    return specs
  }
  if (!last.port || last.tlsMode === 'acme')
    return specs
  const taken = portProblems(specs.map(sp => ({ port: sp.port ?? 0, protocol: sp.protocol ?? '' })), {
    sshPort: s.sshPort,
    relayPort: relayOn(s) ? s.listenPort : null,
  })[specs.length - 1]
  if (hasPortRange(s) || taken) {
    last.port = 0
    last.portAuto = true
  }
  return specs
}

/** Why the protocol cannot be saved yet (the first problem is shown; [] = ok). */
export function addProtocolProblems(s: ProtoServer, specs: readonly InboundInput[]): string[] {
  const added = specs[specs.length - 1]
  if (!added)
    return ['请选择一个协议']
  const labels = specs.map(sp => (sp.protocol ? inboundLabel({ protocol: sp.protocol, security: sp.security, method: sp.method, transport: sp.transport }) : ''))
  const ports = isNat(s)
    ? natPortProblems(specs, labels, { ports: s.natPorts ?? [], sshPort: s.sshPort, roleRelay: relayOn(s), relayPort: s.listenPort })
    : portProblems(specs.map((sp, i) => ({ port: sp.port ?? 0, protocol: sp.protocol ?? '', name: labels[i] })), {
        sshPort: s.sshPort,
        relayPort: relayOn(s) ? s.listenPort : null,
      })
  return [...specProblems(added), ports[ports.length - 1] ?? ''].filter(Boolean)
}

/** 「端口 443」 / 「端口自动选（放行的端口区间里）」 for the protocol being added */
export function addedPortText(s: Pick<Relay, 'natPorts' | 'portRange'>, spec: Pick<InboundInput, 'port'> | undefined): string {
  if (spec?.port) {
    const pub = s.natPorts?.find(p => p.local === spec.port)?.public
    return pub && pub !== spec.port ? `端口 ${spec.port}（外网 ${pub}）` : `端口 ${spec.port}`
  }
  return hasPortRange(s) ? '端口自动选（放行的端口区间里）' : '端口自动选'
}

/** One line per server in the 「选择服务器」 list: exits first, then servers that only relay. */
export function protocolServerOptions(servers: readonly Pick<Relay, 'id' | 'name' | 'inbounds' | 'activeJobId'>[]): { value: number, label: string }[] {
  const exits = servers.filter(s => isExitServer(s))
  const relays = servers.filter(s => !isExitServer(s))
  return [
    ...exits.map(s => ({ value: s.id, label: `${s.name}（已有 ${s.inbounds!.length} 个协议${s.activeJobId ? '，正在部署' : ''}）` })),
    ...relays.map(s => ({ value: s.id, label: `${s.name}（现在只做中转${s.activeJobId ? '，正在部署' : ''}）` })),
  ]
}

/** What to tell after 保存 when starting the deploy failed ('' = it started). */
export function deployStartNote(code: string, message: string): string {
  switch (code) {
    case '':
      return ''
    case 'credentials_required':
      return '这台服务器没有保存 SSH 登录信息，没法自动部署：请到服务器页面点「立即部署」，按提示输入登录信息。'
    case 'relay_busy':
      return '服务器正在执行别的任务，新协议会在下一次部署时生效：等它完成后，请到服务器页面点「立即部署」。'
    default:
      return `已保存，但没能开始部署（${message}）：请到服务器页面点「立即部署」。`
  }
}

// ---- 给服务器多加一条中转线路 ----

type RouteExit = Pick<Relay, 'id'> & Partial<Pick<Relay, 'viaRelayId' | 'viaExtraIds'>>
type RouteRelay = Pick<Relay, 'id' | 'roleRelay' | 'inbounds'>

/**
 * Relays exit s can get as a new route: without a primary relay the choice becomes the primary
 * (「经过哪台中转」), else an 额外中转 (not itself, not its primary, not a current extra).
 */
export function relayRouteChoices<R extends RouteRelay>(s: RouteExit, relays: readonly R[]): { mode: 'primary' | 'extra', choices: R[] } {
  if (!s.viaRelayId)
    return { mode: 'primary', choices: viaCandidates(s, relays) }
  return { mode: 'extra', choices: extraRelayChoices(s, relays) }
}

/** The nodes exit s has through relay id after the change: its 「· 经 X」 nodes, or (primary) its own nodes. */
export function routeNodes<N extends Pick<Node, 'id' | 'serverId' | 'relayId' | 'directTwin'> & Partial<Pick<Node, 'viaTwin'>>>(
  nodes: readonly N[],
  exitId: number,
  relayId: number,
  mode: 'primary' | 'extra',
): N[] {
  return nodes
    .filter(n => n.serverId === exitId && n.relayId === relayId && (mode === 'extra' ? !!n.viaTwin : !n.viaTwin && !n.directTwin))
    .sort((a, b) => a.id - b.id)
}

/** The lines shown once the route is saved. */
export function routeDoneLines(
  mode: 'primary' | 'extra',
  exit: Pick<Relay, 'name' | 'deployedAt'>,
  relay: Pick<Relay, 'name' | 'hasCredentials'>,
  nodeNames: readonly string[],
): string[] {
  const out: string[] = []
  if (!nodeNames.length) {
    out.push(exit.deployedAt
      ? `「${exit.name}」的节点还没出来，稍后刷新「节点」页看看。`
      : `「${exit.name}」还没有部署：部署完成后${mode === 'extra' ? `每个协议会多一个「· 经 ${relay.name}」的节点` : `它的节点会先经过「${relay.name}」`}。`)
  }
  else if (mode === 'extra') {
    out.push(`「节点」页多了 ${nodeNames.length} 个节点：${nodeNames.join('、')}。在设备或规则里手动选它们就会经过「${relay.name}」；原来的节点不变，自动选择和「整台服务器」仍然只用主中转。`)
  }
  else {
    out.push(`「${exit.name}」的 ${nodeNames.length} 个节点现在先经过「${relay.name}」：${nodeNames.join('、')}。`)
  }
  out.push(relay.hasCredentials
    ? `订阅：「${relay.name}」会自动重新部署一次，完成后订阅用户更新订阅就有了。`
    : `订阅：「${relay.name}」没有保存 SSH 登录信息，不会自动重新部署，请到它的页面点「立即部署」，完成后订阅用户更新订阅。`)
  out.push(`「${exit.name}」的安全组如果只放行了别的中转的 IP，也要放行「${relay.name}」的 IP。`)
  return out
}
