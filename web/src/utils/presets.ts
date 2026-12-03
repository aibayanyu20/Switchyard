// Ready-made rule packs and "上网方式" modes for the guided UI.
// Shared by the add-device wizard and the rule editor's quick-add menu.
// Pure data + pure functions: no Vue, no API calls (unit-testable with node:test).

import type { OutboundRef, Rule, RuleMatch } from '../api/types.ts'

/** Which outbound a pack is normally used with. "proxy" = the user picks a node. */
export type PackTarget = 'direct' | 'block' | 'proxy'

/** Where a pack's rules go when added to an existing list. */
export type PackPosition = 'top' | 'bottom'

export interface RulePack {
  key: string
  label: string
  /** one short sentence for non-experts */
  desc: string
  target: PackTarget
  position: PackPosition
  rules: Array<{ match: RuleMatch, note: string }>
}

const builtin = (...names: string[]): RuleMatch => ({ ruleSet: names.map(n => `builtin-${n}`) })

/**
 * 常用规则: the built-in categories (内置规则库, internal/model/catalog_data.go)
 * as one-click rules, in the order they must be matched. The notes of the
 * packs older versions had are kept: a device's rules are recognised by them.
 */
export const RULE_PACKS: readonly RulePack[] = [
  {
    key: 'lan',
    label: '局域网直连',
    desc: '访问内网地址（192.168.x.x 等）和 .local / .lan 域名时不走代理。',
    target: 'direct',
    position: 'top',
    rules: [{ match: builtin('lan'), note: '局域网直连' }],
  },
  {
    key: 'ai',
    label: 'AI 服务',
    desc: 'ChatGPT、Claude、Gemini、Grok、Copilot、Cursor、Midjourney 等，包括登录和付款。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('ai', 'ai-support'), note: 'AI 服务' }],
  },
  {
    key: 'ads',
    label: '去广告',
    desc: '拦截常见广告和跟踪域名。',
    target: 'block',
    position: 'top',
    rules: [{ match: builtin('ads'), note: '去广告' }],
  },
  {
    key: 'streaming',
    label: '流媒体',
    desc: 'YouTube、Netflix、Disney+、Spotify、HBO、Twitch 等。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('streaming'), note: '流媒体' }],
  },
  {
    key: 'google',
    label: 'Google',
    desc: 'Google 搜索、登录、Gmail、云盘、应用商店。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('google'), note: 'Google' }],
  },
  {
    key: 'finance',
    label: '金融与加密货币',
    desc: '币安、OKX、Coinbase、TradingView、PayPal、Wise、盈透、富途等。别选美国节点，币安、OKX 等不向美国 IP 提供服务。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('finance'), note: '金融与加密货币' }],
  },
  {
    key: 'social',
    label: '社交通讯',
    desc: 'Telegram、X、Instagram、WhatsApp、Discord、TikTok 等。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('social'), note: '社交通讯' }],
  },
  {
    key: 'dev',
    label: '开发工具',
    desc: 'GitHub、Docker、npm、Go、PyPI 等下载源。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('dev'), note: '开发工具' }],
  },
  {
    key: 'microsoft',
    label: '微软',
    desc: '微软登录、Office、OneDrive、必应。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('microsoft'), note: '微软' }],
  },
  {
    key: 'games',
    label: '游戏',
    desc: 'Steam 商店、Epic、PlayStation、Xbox、任天堂等。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('games'), note: '游戏' }],
  },
  {
    key: 'cn',
    label: '国内直连',
    desc: '国内网站、国内 IP 和游戏下载直接访问，速度快也不浪费流量。',
    target: 'direct',
    position: 'bottom',
    rules: [{ match: builtin('cn'), note: '国内直连' }, { match: { geoip: ['cn'] }, note: '国内 IP' }],
  },
  {
    key: 'smtp',
    label: '禁止发邮件端口',
    desc: '拦截 25 / 465 / 587 端口，防止 VM 被用来发垃圾邮件导致节点被封。',
    target: 'block',
    position: 'top',
    rules: [{ match: { port: [25, 465, 587] }, note: '禁止 SMTP' }],
  },
]

/** notes of packs that no longer exist but may still be in a device's rules */
export const RETIRED_PROXY_NOTES: readonly string[] = ['Telegram']

/** every note the presets have ever given a rule */
export const PACK_NOTES: ReadonlySet<string> = new Set([...RULE_PACKS.flatMap(p => p.rules.map(r => r.note)), ...RETIRED_PROXY_NOTES])

export function getPack(key: string): RulePack | undefined {
  return RULE_PACKS.find(p => p.key === key)
}

/** Resolve a pack's target to a concrete outbound. `proxy` needs the chosen node ref. */
export function packOutbound(pack: RulePack, proxy: OutboundRef): OutboundRef {
  if (pack.target === 'direct')
    return 'direct'
  if (pack.target === 'block')
    return 'block'
  return proxy
}

function packRules(pack: RulePack, outbound: OutboundRef): Rule[] {
  return pack.rules.map(r => ({
    id: 0,
    enabled: true,
    match: structuredClone(r.match),
    outbound,
    note: r.note,
  }))
}

/**
 * Add a pack to an existing rule list without mutating it. Packs at the top
 * of the list stay in RULE_PACKS order (the first match wins: AI before
 * Google, for example): the new one goes right after the last pack that comes
 * before it, else first; "bottom" packs are appended. Adding a pack whose notes already exist replaces those rules
 * instead of duplicating them.
 */
export function addPack(rules: readonly Rule[], pack: RulePack, outbound: OutboundRef): Rule[] {
  const notes = new Set(pack.rules.map(r => r.note))
  const kept = rules.filter(r => !notes.has(r.note))
  const added = packRules(pack, outbound)
  if (pack.position === 'bottom')
    return [...kept, ...added]
  const mine = RULE_PACKS.indexOf(pack)
  const i = kept.findLastIndex(r => topPackIndex(r) < mine) + 1
  return [...kept.slice(0, i), ...added, ...kept.slice(i)]
}

/** The rule is this pack's main rule: by its note (a version the user changed counts) or by its category. */
function isPackRule(r: Pick<Rule, 'match' | 'note'>, pack: RulePack): boolean {
  const main = pack.rules[0]!
  const set = main.match.ruleSet?.[0]
  return r.note === main.note || (!!set && !r.match.invert && !!r.match.ruleSet?.includes(set))
}

function topPackIndex(r: Rule): number {
  const i = RULE_PACKS.findIndex(p => p.position === 'top' && isPackRule(r, p))
  return i < 0 ? Infinity : i
}

/** Whether the list already has the pack. */
export function hasPack(rules: readonly Rule[], pack: RulePack): boolean {
  return rules.some(r => isPackRule(r, pack))
}

// ---------------------------------------------------------------------------
// 上网方式 (modes) for a new device
// ---------------------------------------------------------------------------

export type ModeKey = 'smart' | 'proxy-all' | 'only-sites' | 'direct-all'

export interface Mode {
  key: ModeKey
  label: string
  desc: string
  recommended?: boolean
  /** needs a proxy node to be chosen */
  needsNode: boolean
  /** lets the user pick which packs go through the proxy (only-sites) */
  pickPacks: boolean
}

export const MODES: readonly Mode[] = [
  { key: 'smart', label: '国内直连，国外走代理', desc: '最常用。国内网站直接访问，其余都走你选的节点。', recommended: true, needsNode: true, pickPacks: false },
  { key: 'proxy-all', label: '全部走代理', desc: '除局域网外，所有流量都走你选的节点。适合爬虫、需要固定出口 IP 的机器。', needsNode: true, pickPacks: false },
  { key: 'only-sites', label: '只有指定网站走代理', desc: '默认直连，只有你勾选的服务（如 AI、GitHub）走代理。', needsNode: true, pickPacks: true },
  { key: 'direct-all', label: '全部直连', desc: '不走任何节点，只用来先测试连通。之后可以随时改。', needsNode: false, pickPacks: false },
]

export interface ModeOptions {
  /** chosen node, required when mode.needsNode */
  node: OutboundRef
  /** also block ads */
  blockAds?: boolean
  /** for only-sites: pack keys that go through the node */
  packs?: string[]
}

/** Build the initial rules + default outbound for a new device. */
export function buildMode(mode: ModeKey, opts: ModeOptions): { rules: Rule[], defaultOutbound: OutboundRef } {
  let rules: Rule[] = []
  const add = (key: string, outbound?: OutboundRef) => {
    const p = getPack(key)
    if (p)
      rules = addPack(rules, p, outbound ?? packOutbound(p, opts.node))
  }
  if (mode === 'direct-all')
    return { rules, defaultOutbound: 'direct' }
  add('lan')
  if (opts.blockAds)
    add('ads')
  if (mode === 'smart') {
    add('cn')
    return { rules, defaultOutbound: opts.node }
  }
  if (mode === 'proxy-all')
    return { rules, defaultOutbound: opts.node }
  // only-sites
  for (const k of opts.packs ?? [])
    add(k, opts.node)
  return { rules, defaultOutbound: 'direct' }
}
