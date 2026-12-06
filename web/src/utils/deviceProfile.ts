// v0.20: a 规则方案 on a device. No Vue / API imports (tests/deviceProfile.test.ts).

import type { OutboundRef, RuleProfile } from '../api/types.ts'

/** direct / block of an exit; everything else is "proxy" */
function kindOf(t: string): 'direct' | 'block' | 'proxy' {
  return t === 'direct' ? 'direct' : t === 'block' || t === 'drop' ? 'block' : 'proxy'
}

/** what the default exit does with everything no rule matched: 其他直连 / 其他拦截 / 其他走 X */
export function defaultExitText(def: OutboundRef, labelOf: (r: OutboundRef) => string): string {
  const kind = kindOf(def)
  return kind === 'direct' ? '其他直连' : kind === 'block' ? '其他拦截' : `其他走 ${labelOf(def)}`
}

/** 上网方式 of a device that uses a 规则方案: the profile decides, the default exit takes the rest */
export function profileRouteSentence(name: string, def: OutboundRef, labelOf: (r: OutboundRef) => string): string {
  return `按规则方案「${name}」分流，${defaultExitText(def, labelOf)}`
}

/**
 * What differs on this device from the subscription, '' when nothing does:
 * 节点选择 / 自动选择 mean the device's default exit, and the profile's 兜底 is not used.
 */
export function profileDeviceHint(p: Pick<RuleProfile, 'rules' | 'finalTarget'>, def: OutboundRef, labelOf: (r: OutboundRef) => string): string {
  const kind = kindOf(def)
  const name = { direct: '直连', block: '拦截', proxy: labelOf(def) }[kind]
  const parts: string[] = []
  const viaDefault = (p.rules ?? []).filter(r => r.enabled && (r.target === 'proxy' || r.target === 'auto')).length
  if (viaDefault && kind !== 'proxy')
    parts.push(`这台设备的默认出口是${name}，方案里 ${viaDefault} 条走「节点选择 / 自动选择」的规则在这里也会${name}`)
  if (kindOf(p.finalTarget || 'proxy') !== kind)
    parts.push(`方案的兜底只对订阅生效，这台设备没命中规则的流量走默认出口（${name}）`)
  return parts.length ? `${parts.join('；')}。需要的话到「上网方式」改默认出口` : ''
}

// ---------------------------------------------------------------------------
// v0.32 设备专用的规则方案 (a device's private copy of a 规则方案)
// ---------------------------------------------------------------------------

type PrivateInfo = Pick<RuleProfile, 'ownerDeviceId' | 'ownerDeviceName' | 'copiedFromId' | 'copiedFromName' | 'copiedAt'>

/** a device's private copy (not offered to subscribers or other devices) */
export function isPrivate(p: Pick<RuleProfile, 'ownerDeviceId'> | null | undefined): boolean {
  return p?.ownerDeviceId != null
}

/** 「12月6日 14:03」 in local time ('' for a missing / bad time) */
export function shortTime(iso: string | null | undefined): string {
  if (!iso)
    return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000)
    return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  const sameYear = d.getFullYear() === new Date().getFullYear()
  return `${sameYear ? '' : `${d.getFullYear()}年`}${d.getMonth() + 1}月${d.getDate()}日 ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** the source's name as shown (「家用」; 「原来的方案」 when the server sent none) */
export function sourceName(p: PrivateInfo): string {
  return p.copiedFromName || '原来的方案'
}

/** 「从「家用」复制于 12月6日 14:03」 / 「从「家用」复制（原方案已删除）」 */
export function privateCaption(p: PrivateInfo, fmtTime: (iso: string) => string = shortTime): string {
  const src = `从「${sourceName(p)}」复制`
  if (p.copiedFromId == null)
    return `${src}（原方案已删除）`
  const t = p.copiedAt ? fmtTime(p.copiedAt) : ''
  return t ? `${src}于 ${t}` : src
}

/** 「这是「我的电脑」专用的方案，从「家用」复制；改动只影响这台设备」 */
export function privateBanner(p: PrivateInfo): string {
  const gone = p.copiedFromId == null ? '（原方案已删除）' : ''
  return `这是「${p.ownerDeviceName || '这台设备'}」专用的方案，从「${sourceName(p)}」复制${gone}；改动只影响这台设备`
}

export interface ProfileOption { label: string, value: number }

/**
 * The 规则方案 select of a device: its own private copy first (「专用：家用 · 我的电脑」), then
 * 不用规则方案, then the shared profiles (never another device's copy).
 */
export function profileSelectOptions(
  shared: readonly Pick<RuleProfile, 'id' | 'name' | 'rules' | 'ownerDeviceId'>[],
  current?: Pick<RuleProfile, 'id' | 'name' | 'ownerDeviceId'> | null,
): ProfileOption[] {
  const count = (p: Pick<RuleProfile, 'rules'>) => (p.rules ?? []).filter(r => r.enabled).length
  return [
    ...(current && isPrivate(current) ? [{ label: `专用：${current.name}`, value: current.id }] : []),
    { label: '不用规则方案', value: 0 },
    ...shared.filter(p => !isPrivate(p)).map(p => ({ label: `${p.name}（${count(p)} 条规则）`, value: p.id })),
  ]
}

/** confirm texts before a device switches away from its private copy (which is then deleted) */
export function switchAwayConfirm(copyName: string, targetName: string | null): { title: string, content: string, okText: string } {
  return {
    title: targetName ? `换成「${targetName}」？` : '不用规则方案？',
    content: `这台设备专用的「${copyName}」会被删除，不能恢复。`,
    okText: targetName ? '换掉并删除专用方案' : '不用并删除专用方案',
  }
}

/** the parts of a picks candidate this module reads */
export interface PickCandidateLike {
  member: string
  byName?: boolean
  exits: readonly OutboundRef[] | null
  fixed?: OutboundRef | ''
  /** only disabled nodes: what it resolves to when those count too */
  stopped?: readonly OutboundRef[] | null
}

/** the device gets something from this candidate (nodes, or 直连 / 拦截) */
export function pickUsable(c: PickCandidateLike): boolean {
  return (c.exits?.length ?? 0) > 0 || !!c.fixed
}

/**
 * 「这台设备用哪个」: the group with `member` first (that is what a device uses). A node the
 * name keywords add (byName) is inserted as `node:<id>`. Idempotent.
 */
export function pickFirst<G extends { members: string[] }>(group: G, member: string): G {
  const rest = group.members.filter(m => m !== member)
  if (rest.length === group.members.length - 1 && group.members[0] === member)
    return group
  return { ...group, members: [member, ...rest] }
}

export interface PickOption {
  value: string
  /** the candidate from the saved picks; undefined = added in the draft (「保存后可选」) */
  candidate?: PickCandidateLike
  usable: boolean
}

/**
 * The 「这台设备用哪个」 options in the order the device tries them, for the DRAFT group:
 * its members (looked up in the saved picks), then the nodes the name keywords add.
 */
export function pickOptions(group: { members: readonly string[] }, candidates: readonly PickCandidateLike[]): PickOption[] {
  const by = new Map(candidates.map(c => [c.member, c]))
  const out: PickOption[] = group.members.map((m) => {
    const c = by.get(m)
    return { value: m, candidate: c, usable: !!c && pickUsable(c) }
  })
  const seen = new Set(group.members)
  for (const c of candidates) {
    if (c.byName && !seen.has(c.member)) {
      seen.add(c.member)
      out.push({ value: c.member, candidate: c, usable: pickUsable(c) })
    }
  }
  return out
}

export interface CurrentPick {
  /** the member the device uses; undefined = none (the device blocks) */
  member?: string
  /** it has only disabled nodes: no member has a usable node, so the device still goes through them */
  stopped: boolean
}

/**
 * What the DRAFT group makes the device use, as the server routes it (model resolve): the first option
 * the saved picks mark usable (a member added in the draft, unknown until saved, counts too, so the
 * select shows it rather than a later one). When that one has no node (直连 / 拦截, or nothing), a
 * second attempt counts disabled nodes too: the first option with a node then wins (stopped), since
 * a group whose nodes are all disabled never turns into a direct connection.
 */
export function pickState(group: { members: readonly string[] }, candidates: readonly PickCandidateLike[]): CurrentPick {
  const opts = pickOptions(group, candidates)
  const first = opts.find(o => o.usable || !o.candidate)
  if (first && (!first.candidate || (first.candidate.exits?.length ?? 0) > 0))
    return { member: first.value, stopped: false }
  const again = opts.find(o => !o.candidate || pickUsable(o.candidate) || (o.candidate.stopped?.length ?? 0) > 0)
  if (again?.candidate && !(again.candidate.exits?.length) && (again.candidate.stopped?.length ?? 0) > 0)
    return { member: again.value, stopped: true }
  return { member: first?.value, stopped: false }
}

/** the member the DRAFT group makes the device use (pickState); undefined = none (the device blocks) */
export function currentPick(group: { members: readonly string[] }, candidates: readonly PickCandidateLike[]): string | undefined {
  return pickState(group, candidates).member
}

/**
 * Label / state of one 「这台设备用哪个」 option: 「分组：美国 → 美国 01」, 「节点：香港 01（按名字加入）」,
 * 「… （没有可用节点）」 (disabled), 「… （保存后可选）」 for a member added in the draft.
 */
export function pickOptionLabel(o: PickOption, memberText: string, exitLabel: (r: OutboundRef) => string): { label: string, disabled: boolean } {
  const c = o.candidate
  if (!c)
    return { label: `${memberText}（保存后可选）`, disabled: true }
  const by = c.byName ? '（按名字加入）' : ''
  if (!o.usable && c.stopped?.length) {
    const first = c.stopped[0]!
    const arrow = first !== c.member ? ` → ${exitLabel(first)}` : ''
    return { label: `${memberText}${by}${arrow}（已停用）`, disabled: true }
  }
  if (!o.usable)
    return { label: `${memberText}${by}（没有可用节点）`, disabled: true }
  const first = c.exits?.[0]
  const arrow = first && first !== c.member ? ` → ${exitLabel(first)}` : ''
  return { label: `${memberText}${by}${arrow}`, disabled: false }
}
