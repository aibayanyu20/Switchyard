// v0.17 自定义分组 (custom proxy groups of a 规则方案): pure helpers for the
// group list / group editor. No Vue / API imports (unit-tested with node:test).

import type { GroupKind, ProfileGroup } from '../api/types.ts'

export const MAX_GROUPS = 50
export const MAX_NAME_LEN = 40
export const MAX_KEYWORDS = 20
export const MAX_KEYWORD_LEN = 40

/**
 * names the clients already use: a custom group cannot take them (v0.17:
 * mirrors subscribe.ReservedGroupName — mihomo PASS / COMPATIBLE, the
 * Quantumult X / Shadowrocket proxy policy and the REJECT-* variants too)
 */
export const RESERVED_GROUP_NAMES: readonly string[] = [
  '节点选择',
  '自动选择',
  'DIRECT',
  'REJECT',
  'REJECT-DROP',
  'PASS',
  'COMPATIBLE',
  'PROXY',
  'REJECT-IMG',
  'REJECT-DICT',
  'REJECT-ARRAY',
  'REJECT-200',
  'REJECT-VIDEO',
  'REJECT-TINYGIF',
  'REJECT-NO-DROP',
]

/** v0.17: a reserved name in any case (sing-box / Quantumult X spell them in lower case), like the server */
export function isReservedGroupName(n: string): boolean {
  return RESERVED_GROUP_NAMES.includes(n) || RESERVED_GROUP_NAMES.includes(n.toUpperCase())
}

/** v0.17: Shadowrocket reads a line starting with # ; // as a comment and [ as a section header */
export function badGroupNameStart(n: string): boolean {
  return /^\s*(?:#|;|\/\/|\[)/.test(n)
}

export interface KindInfo { value: GroupKind, label: string, short: string, description: string }

export const GROUP_KINDS: readonly KindInfo[] = [
  { value: 'select', label: '手动选择', short: '手动', description: '在客户端里自己点选用哪个节点' },
  { value: 'url-test', label: '自动测速（选延迟最低）', short: '自动测速', description: '定时测速，自动用延迟最低的节点' },
  { value: 'fallback', label: '故障转移（按顺序用第一个能用的）', short: '故障转移', description: '平时用第一个，它挂了自动换下一个' },
  { value: 'load-balance', label: '负载均衡（分散到多个节点）', short: '负载均衡', description: '把连接分散到多个节点上，适合多条线路一起用' },
]

export function kindInfo(k: string): KindInfo {
  return GROUP_KINDS.find(x => x.value === k) ?? GROUP_KINDS[0]!
}

// ---------------------------------------------------------------------------
// member references: proxy / auto / direct / block / server:N / node:N / ext:N / group:N
// ---------------------------------------------------------------------------

export type MemberKind = 'builtin' | 'server' | 'node' | 'ext' | 'group'
export interface ParsedMember { kind: MemberKind, id: number, ref: string }

export const BUILTIN_MEMBERS: Readonly<Record<string, string>> = {
  proxy: '节点选择',
  auto: '自动选择',
  direct: '直连 DIRECT',
  block: '拦截 REJECT',
}

const MEMBER_RE = /^(server|node|ext|group):(\d+)$/

export function parseMember(ref: string): ParsedMember | null {
  if (BUILTIN_MEMBERS[ref])
    return { kind: 'builtin', id: 0, ref }
  const m = MEMBER_RE.exec(ref)
  if (!m || Number(m[2]) <= 0)
    return null
  return { kind: m[1] as MemberKind, id: Number(m[2]), ref }
}

/** a node as the client-side preview sees it (subset of api Node) */
export interface PoolNode {
  id: number
  name: string
  enabled?: boolean
  serverId?: number | null
  serverName?: string
  extSubId?: number | null
  extRemoved?: boolean
  /** v0.30: the gateway's 直连 twin of a node behind a relay (subscriptions have their own twins) */
  directTwin?: boolean
  /** v0.31: the node by way of an 额外中转 (「· 经 X」, named the same in subscriptions) */
  viaTwin?: boolean
}

/** 直连 twins and 「· 经 X」 nodes: picked by hand only, never by 整台 or automatic groups */
const isTwinNode = (n: PoolNode): boolean => !!(n.directTwin || n.viaTwin)

export interface GroupLookup {
  server?: (id: number) => string | undefined
  ext?: (id: number) => string | undefined
  node?: (id: number) => PoolNode | undefined
  group?: (id: number) => string | undefined
}

export interface MemberLabel { label: string, kind: MemberKind, missing: boolean, hint?: string }

/** 「服务器：东京VPS」「节点：香港 01（东京VPS）」「分组：AI」; missing ones say 已删除 */
export function memberLabel(ref: string, look: GroupLookup = {}): MemberLabel {
  const p = parseMember(ref)
  if (!p)
    return { label: ref, kind: 'builtin', missing: true }
  switch (p.kind) {
    case 'builtin':
      return { label: BUILTIN_MEMBERS[ref]!, kind: 'builtin', missing: false }
    case 'server': {
      const n = look.server?.(p.id)
      return n ? { label: `服务器：${n}`, kind: 'server', missing: false, hint: '整台服务器的所有节点' } : { label: `服务器 #${p.id}（已删除）`, kind: 'server', missing: true }
    }
    case 'ext': {
      const n = look.ext?.(p.id)
      return n ? { label: `外部订阅：${n}`, kind: 'ext', missing: false, hint: '这个外部订阅的所有节点' } : { label: `外部订阅 #${p.id}（已删除）`, kind: 'ext', missing: true }
    }
    case 'node': {
      const n = look.node?.(p.id)
      if (!n)
        return { label: `节点 #${p.id}（已删除）`, kind: 'node', missing: true }
      // v0.17: gone from its external subscription: no subscriber gets it any more
      if (!n.serverId && n.extSubId && n.extRemoved)
        return { label: `节点：${n.name}（外部订阅已移除）`, kind: 'node', missing: true }
      const owner = n.serverId ? (look.server?.(n.serverId) ?? n.serverName) : n.extSubId ? look.ext?.(n.extSubId) : undefined
      return { label: `节点：${n.name}`, kind: 'node', missing: false, hint: owner }
    }
    case 'group': {
      const n = look.group?.(p.id)
      return n ? { label: `分组：${n}`, kind: 'group', missing: false } : { label: '已删除的分组', kind: 'group', missing: true }
    }
  }
}

/** label of a rule target "group:<id>" (「分组：AI」 / 「已删除的分组」); null when it is not a group target */
export function groupTargetLabel(t: string, groups: readonly Pick<ProfileGroup, 'id' | 'name'>[]): string | null {
  const m = /^group:(\d+)$/.exec(t)
  if (!m)
    return null
  const g = groups.find(x => x.id === Number(m[1]))
  return g ? `分组：${g.name}` : '已删除的分组'
}

// ---------------------------------------------------------------------------
// keywords (按名字自动加入)
// ---------------------------------------------------------------------------

/** trimmed, empty dropped, deduped (case-insensitive, first spelling wins) */
export function normalizeKeywords(list: readonly string[] | null | undefined): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const raw of list ?? []) {
    const k = raw.trim()
    if (!k || seen.has(k.toLowerCase()))
      continue
    seen.add(k.toLowerCase())
    out.push(k)
  }
  return out
}

const isAsciiLetter = (c: string | undefined) => !!c && /^[a-z]$/i.test(c)

/**
 * v0.17: name (lower-cased) contains keyword k (lower-cased). An end of k that is an ASCII
 * letter must not touch another ASCII letter, so "us" finds "US 01" / "lisa-us-600g" / "US01"
 * but not "Russia" / "Australia". Same rule as keywordIn in internal/subscribe/groups.go.
 */
export function keywordIn(name: string, k: string): boolean {
  if (!k)
    return false
  const checkL = isAsciiLetter(k[0])
  const checkR = isAsciiLetter(k[k.length - 1])
  for (let i = name.indexOf(k); i >= 0; i = name.indexOf(k, i + 1)) {
    const end = i + k.length
    if ((!checkL || !isAsciiLetter(name[i - 1])) && (!checkR || !isAsciiLetter(name[end])))
      return true
  }
  return false
}

/** contains one of include (case-insensitive, English words whole) and none of exclude; empty include = never */
export function matchesKeywords(name: string, include: readonly string[], exclude: readonly string[]): boolean {
  const inc = normalizeKeywords(include)
  if (!inc.length)
    return false
  const l = name.toLowerCase()
  if (!inc.some(k => keywordIn(l, k.toLowerCase())))
    return false
  return !normalizeKeywords(exclude).some(k => keywordIn(l, k.toLowerCase()))
}

/**
 * Nodes the preview counts on: the nodes of 我的服务器 that subscriptions
 * deliver (v0.17 `liveServer`: enabled, deployed exit servers; the 直连
 * twins and v0.31 「· 经 X」 nodes only with `twins`, for 手动选择 groups) plus enabled
 * nodes of enabled external subscriptions (own first, then external, in list order).
 */
export function previewPool<N extends PoolNode>(nodes: readonly N[], enabledExt?: (id: number) => boolean, liveServer?: (id: number) => boolean, twins = false): N[] {
  // 直连 twins join by name only groups chosen by hand (`twins`: select), in subscriptions
  // (their own twins, named the same) and on the gateway alike; automatic groups never get them
  const own = nodes.filter(n => !!n.serverId && (twins || !isTwinNode(n)) && (liveServer ? liveServer(n.serverId!) : true))
  const ext = nodes.filter(n => !n.serverId && !!n.extSubId && n.enabled !== false && !n.extRemoved && (enabledExt ? enabledExt(n.extSubId!) : true))
  return [...own, ...ext]
}

export function keywordMatches<N extends PoolNode>(pool: readonly N[], include: readonly string[], exclude: readonly string[]): N[] {
  return pool.filter(n => matchesKeywords(n.name, include, exclude))
}

/** 「将加入 3 个节点：香港 01、香港 02、HK 03」 (at most `max` names, then 「等」) */
export function keywordPreviewText(names: readonly string[], max = 8): string {
  if (!names.length)
    return '目前没有名字符合的节点'
  const shown = names.slice(0, max).join('、')
  return `将加入 ${names.length} 个节点：${shown}${names.length > max ? ' 等' : ''}`
}

// ---------------------------------------------------------------------------
// summary
// ---------------------------------------------------------------------------

/** 「节点选择 · 2 台服务器 · 3 个节点 · 自动加入名字含 美国/US」 */
export function memberSummary(g: Pick<ProfileGroup, 'members' | 'include' | 'exclude'>, look: GroupLookup = {}): string {
  const parts: string[] = []
  const count: Record<MemberKind, number> = { builtin: 0, server: 0, node: 0, ext: 0, group: 0 }
  const builtins: string[] = []
  const groups: string[] = []
  let missing = 0
  for (const m of g.members ?? []) {
    const l = memberLabel(m, look)
    if (l.missing) {
      missing++
      continue
    }
    count[l.kind]++
    if (l.kind === 'builtin')
      builtins.push(BUILTIN_MEMBERS[m]!.split(' ')[0]!)
    if (l.kind === 'group')
      groups.push(look.group?.(parseMember(m)!.id) ?? '')
  }
  if (builtins.length)
    parts.push(builtins.join('、'))
  if (count.server)
    parts.push(`${count.server} 台服务器`)
  if (count.node)
    parts.push(`${count.node} 个节点`)
  if (count.ext)
    parts.push(`${count.ext} 个外部订阅`)
  if (groups.length)
    parts.push(groups.length <= 2 ? `分组 ${groups.join('、')}` : `${groups.length} 个分组`)
  const inc = normalizeKeywords(g.include)
  const exc = normalizeKeywords(g.exclude)
  if (inc.length)
    parts.push(`自动加入名字含 ${inc.join('/')}${exc.length ? `（不含 ${exc.join('/')}）` : ''}`)
  if (missing)
    parts.push(`${missing} 个成员已删除`)
  return parts.length ? parts.join(' · ') : '还没有成员'
}

// ---------------------------------------------------------------------------
// templates
// ---------------------------------------------------------------------------

export interface GroupTemplate { key: string, label: string, description: string }

export const GROUP_TEMPLATES: readonly GroupTemplate[] = [
  { key: 'ai', label: 'AI 服务', description: '手动选择，ChatGPT / Claude 等单独选节点' },
  { key: 'media', label: '流媒体', description: '手动选择，Netflix / YouTube 单独选节点' },
  { key: 'hk', label: '香港', description: '名字含香港 / HK 的节点，自动测速' },
  { key: 'tw', label: '台湾', description: '名字含台湾 / TW 的节点，自动测速' },
  { key: 'jp', label: '日本', description: '名字含日本 / JP 的节点，自动测速' },
  { key: 'sg', label: '新加坡', description: '名字含新加坡 / SG 的节点，自动测速' },
  { key: 'us', label: '美国', description: '名字含美国 / US 的节点，自动测速' },
  { key: 'fallback', label: '自动故障转移', description: '按顺序用第一台能用的服务器' },
]

export const REGION_KEYWORDS: Readonly<Record<string, string[]>> = {
  hk: ['香港', 'HK', 'Hong Kong', '🇭🇰'],
  tw: ['台湾', 'TW', 'Taiwan', '🇹🇼'],
  jp: ['日本', 'JP', 'Japan', '东京', '大阪', '🇯🇵'],
  sg: ['新加坡', 'SG', 'Singapore', '🇸🇬'],
  us: ['美国', 'US', 'United States', '🇺🇸', 'LA', '洛杉矶', '硅谷'],
}

export type GroupDraft = Omit<ProfileGroup, 'id'>

/** 「美国」, or 「美国 2」 when the name is taken */
export function uniqueGroupName(base: string, taken: readonly string[]): string {
  const set = new Set(taken.map(t => t.trim()))
  const free = (n: string) => !set.has(n) && !isReservedGroupName(n)
  if (free(base))
    return base
  for (let i = 2; ; i++) {
    const n = `${base} ${i}`
    if (free(n))
      return n
  }
}

/** the form a template fills in; serverIds = exit servers in display order */
export function buildTemplate(key: string, serverIds: readonly number[], taken: readonly string[] = []): GroupDraft | null {
  const t = GROUP_TEMPLATES.find(x => x.key === key)
  if (!t)
    return null
  const servers = serverIds.map(id => `server:${id}`)
  const name = uniqueGroupName(t.label, taken)
  if (key === 'ai' || key === 'media')
    return { name, kind: 'select', members: ['proxy', ...servers], include: [], exclude: [] }
  if (key === 'fallback')
    return { name, kind: 'fallback', members: servers.length ? servers : ['auto'], include: [], exclude: [] }
  return { name, kind: 'url-test', members: [], include: [...REGION_KEYWORDS[key]!], exclude: [] }
}

// ---------------------------------------------------------------------------
// group graph
// ---------------------------------------------------------------------------

function groupRefs(g: Pick<ProfileGroup, 'members'>): number[] {
  const out: number[] = []
  for (const m of g.members ?? []) {
    const p = parseMember(m)
    if (p?.kind === 'group')
      out.push(p.id)
  }
  return out
}

/** can group `from` reach group `to` by following group members? */
export function reaches(groups: readonly Pick<ProfileGroup, 'id' | 'members'>[], from: number, to: number): boolean {
  const byId = new Map(groups.map(g => [g.id, g]))
  const seen = new Set<number>()
  const stack = [from]
  while (stack.length) {
    const id = stack.pop()!
    if (id === to)
      return true
    if (seen.has(id))
      continue
    seen.add(id)
    const g = byId.get(id)
    if (g)
      stack.push(...groupRefs(g))
  }
  return false
}

/**
 * v0.17: group `id` contains 节点选择 ('proxy'), directly or through other
 * groups — then 节点选择 does not list it (the clients refuse loops), as in
 * the server's resolve().
 */
export function groupReachesProxy(groups: readonly Pick<ProfileGroup, 'id' | 'members'>[], id: number): boolean {
  const byId = new Map(groups.map(g => [g.id, g]))
  const seen = new Set<number>()
  const stack = [id]
  while (stack.length) {
    const cur = stack.pop()!
    if (seen.has(cur))
      continue
    seen.add(cur)
    const g = byId.get(cur)
    if (!g)
      continue
    if ((g.members ?? []).includes('proxy'))
      return true
    stack.push(...groupRefs(g))
  }
  return false
}

/** adding group `member` into group `self` would make them contain each other (or itself) */
export function wouldCycle(groups: readonly Pick<ProfileGroup, 'id' | 'members'>[], self: number, member: number): boolean {
  return self === member || reaches(groups, member, self)
}

/** true when some groups contain each other */
export function hasCycle(groups: readonly Pick<ProfileGroup, 'id' | 'members'>[]): boolean {
  return groups.some(g => groupRefs(g).some(m => m === g.id || reaches(groups, m, g.id)))
}

/** id for a new group: one more than every id in use or referenced (so rules can point at it before saving) */
export function nextGroupId(groups: readonly Pick<ProfileGroup, 'id' | 'members'>[], targets: readonly string[] = []): number {
  let max = 0
  for (const g of groups) {
    max = Math.max(max, g.id, ...groupRefs(g))
  }
  for (const t of targets) {
    const m = /^group:(\d+)$/.exec(t)
    if (m)
      max = Math.max(max, Number(m[1]))
  }
  return max + 1
}

// ---------------------------------------------------------------------------
// in use (delete confirmation)
// ---------------------------------------------------------------------------

export interface GroupUse { kind: 'rule' | 'final' | 'group', label: string, index: number }

/** who points at group `id`: rules (1-based #n + note), 最后兜底, other groups */
export function groupUsers(
  id: number,
  ctx: { rules: readonly { target: string, note?: string }[], finalTarget: string, groups: readonly Pick<ProfileGroup, 'id' | 'name' | 'members'>[] },
): GroupUse[] {
  const ref = `group:${id}`
  const out: GroupUse[] = []
  ctx.rules.forEach((r, i) => {
    if (r.target === ref)
      out.push({ kind: 'rule', index: i, label: `规则 #${i + 1}${r.note ? `「${r.note}」` : ''}` })
  })
  if (ctx.finalTarget === ref)
    out.push({ kind: 'final', index: -1, label: '最后兜底' })
  ctx.groups.forEach((g, i) => {
    if (g.id !== id && (g.members ?? []).includes(ref))
      out.push({ kind: 'group', index: i, label: `分组「${g.name}」` })
  })
  return out
}

/**
 * Remove group `id` and switch everything pointing at it to 节点选择: rule
 * targets / finalTarget become 'proxy'; inside other groups the member becomes
 * 'proxy' (dropped when already there). Returns new arrays; rules keep their other fields.
 */
export function removeGroup<R extends { target: string }, G extends ProfileGroup>(
  id: number,
  ctx: { rules: readonly R[], finalTarget: string, groups: readonly G[] },
): { rules: R[], finalTarget: string, groups: G[] } {
  const ref = `group:${id}`
  return {
    rules: ctx.rules.map(r => (r.target === ref ? { ...r, target: 'proxy' } : r)),
    finalTarget: ctx.finalTarget === ref ? 'proxy' : ctx.finalTarget,
    groups: ctx.groups.filter(g => g.id !== id).map((g) => {
      if (!(g.members ?? []).includes(ref))
        return g
      const members: string[] = []
      for (const m of g.members) {
        const v = m === ref ? 'proxy' : m
        if (!members.includes(v))
          members.push(v)
      }
      return { ...g, members }
    }),
  }
}

// ---------------------------------------------------------------------------
// validation (mirrors the server, §4 of the v0.17 spec)
// ---------------------------------------------------------------------------

export interface GroupProblems { name?: string, members?: string, include?: string, exclude?: string }

/** field → message; empty object = ok. `others` = the other groups of the profile */
export function validateGroup(g: GroupDraft & { id?: number }, others: readonly Pick<ProfileGroup, 'id' | 'name' | 'members'>[]): GroupProblems {
  const out: GroupProblems = {}
  const name = g.name.trim()
  if (!name)
    out.name = '请填写分组名字'
  else if ([...name].length > MAX_NAME_LEN)
    out.name = `名字最多 ${MAX_NAME_LEN} 个字`
  else if (/[,=\r\n]/.test(name))
    out.name = '名字里不能有英文逗号「,」或等号「=」'
  else if (badGroupNameStart(name))
    out.name = '名字不能以 # ; [ 或 // 开头（Shadowrocket 会把它当成注释）'
  else if (isReservedGroupName(name))
    out.name = `「${name}」是客户端内置的名字，换一个吧`
  else if (others.some(o => o.id !== g.id && o.name.trim() === name))
    out.name = '这个方案里已经有同名的分组'
  const inc = normalizeKeywords(g.include)
  const exc = normalizeKeywords(g.exclude)
  if (inc.length > MAX_KEYWORDS)
    out.include = `关键词最多 ${MAX_KEYWORDS} 个`
  else if (inc.some(k => [...k].length > MAX_KEYWORD_LEN))
    out.include = `每个关键词最多 ${MAX_KEYWORD_LEN} 个字`
  if (exc.length > MAX_KEYWORDS)
    out.exclude = `关键词最多 ${MAX_KEYWORDS} 个`
  else if (exc.some(k => [...k].length > MAX_KEYWORD_LEN))
    out.exclude = `每个关键词最多 ${MAX_KEYWORD_LEN} 个字`
  if (!g.members.length && !inc.length)
    out.members = '分组至少要有一个成员或一个名字关键词'
  else if (g.id && g.members.some((m) => {
    const p = parseMember(m)
    return p?.kind === 'group' && wouldCycle([...others.filter(o => o.id !== g.id), { id: g.id!, members: g.members }], g.id!, p.id)
  })) {
    out.members = '分组之间不能互相包含'
  }
  return out
}

// ---------------------------------------------------------------------------
// member picker tree (a-tree-select)
// ---------------------------------------------------------------------------

export interface PickerNode {
  title: string
  value: string
  key: string
  selectable?: boolean
  disabled?: boolean
  children?: PickerNode[]
}

/**
 * Sections 内置 / 服务器 (whole server, then its nodes) / 外部订阅 (whole, then
 * its nodes) / 其他分组. Already chosen members and groups that would cycle are
 * disabled. Section headers are not selectable.
 */
export function memberPickerTree(ctx: {
  servers: readonly { id: number, name: string }[]
  exts: readonly { id: number, name: string }[]
  nodes: readonly PoolNode[]
  groups: readonly Pick<ProfileGroup, 'id' | 'name' | 'members'>[]
  selfId: number
  selected: readonly string[]
}): PickerNode[] {
  const chosen = new Set(ctx.selected)
  const leaf = (title: string, value: string, disabled = false): PickerNode => ({ title, value, key: value, disabled: disabled || chosen.has(value) })
  const section = (title: string, key: string, children: PickerNode[]): PickerNode => ({ title, value: `#${key}`, key: `#${key}`, selectable: false, children })
  const out: PickerNode[] = [
    section('内置', 'builtin', Object.entries(BUILTIN_MEMBERS).map(([v, l]) => leaf(l, v))),
  ]
  if (ctx.servers.length) {
    out.push(section('服务器', 'server', ctx.servers.map((s) => {
      const nodes = ctx.nodes.filter(n => n.serverId === s.id)
      // 整台 is its nodes behind the (primary) relay: 直连 twins and 「· 经 X」 nodes only count when picked one by one
      const whole = nodes.filter(n => !isTwinNode(n)).length
      const n = leaf(`${s.name}（整台，${whole} 个节点）`, `server:${s.id}`)
      if (nodes.length)
        n.children = nodes.map(x => leaf(x.directTwin ? `${x.name}（不经中转，「整台」不含它）` : x.viaTwin ? `${x.name}（经额外中转，「整台」不含它）` : x.name, `node:${x.id}`))
      return n
    })))
  }
  if (ctx.exts.length) {
    out.push(section('外部订阅', 'ext', ctx.exts.map((e) => {
      const nodes = ctx.nodes.filter(n => n.extSubId === e.id && !n.extRemoved)
      const n = leaf(`${e.name}（全部，${nodes.length} 个节点）`, `ext:${e.id}`)
      if (nodes.length)
        n.children = nodes.map(x => leaf(x.name, `node:${x.id}`))
      return n
    })))
  }
  const others = ctx.groups.filter(g => g.id !== ctx.selfId)
  if (others.length) {
    out.push(section('其他分组', 'group', others.map(g => leaf(
      wouldCycle(ctx.groups, ctx.selfId, g.id) ? `${g.name}（它已包含本分组）` : g.name,
      `group:${g.id}`,
      wouldCycle(ctx.groups, ctx.selfId, g.id),
    ))))
  }
  return out
}
