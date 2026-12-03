// Ready-made rule packs and "上网方式" modes for the guided UI.
// Shared by the add-device wizard and the rule editor's quick-add menu.
// Pure data + pure functions: no Vue, no API calls (unit-testable with node:test).

import type { OutboundRef, Rule, RuleMatch } from '../api/types.ts'

/** Which outbound a pack is normally used with. "proxy" = the user picks a node. */
export type PackTarget = 'direct' | 'block' | 'proxy'

/**
 * Where a pack's main rule goes when added to an existing list: 'guard' behind
 * 局域网 and the rules the user put first, before every other pack; 'top' right
 * after the packs before it; 'middle' before the packs after it, but never in
 * front of the user's own rules; 'bottom' at the end, before 国内 IP. Its other
 * rules go to the end.
 */
export type PackPosition = 'guard' | 'top' | 'middle' | 'bottom'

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
    desc: 'YouTube、Netflix、Disney+、Spotify、HBO、DAZN、Abema、Viu 等。',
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
    key: 'apple-push',
    label: '苹果推送通知',
    desc: 'iPhone 收不到 X、Telegram 这类国外应用的通知时，给推送选一个稳定的节点。平时不用加。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('apple-push'), note: '苹果推送通知' }],
  },
  {
    key: 'cn',
    label: '国内直连',
    desc: '国内网站、国内 IP 和游戏下载直接访问，速度快也不浪费流量。',
    target: 'direct',
    position: 'middle',
    rules: [{ match: builtin('cn'), note: '国内直连' }, { match: { geoip: ['cn'] }, note: '国内 IP' }],
  },
  {
    key: 'bt',
    label: 'BT 与 PT 网站',
    desc: 'PT 站和 BT 的 Tracker 服务器直连，免得别人连不上你。下载流量本身不归它管。',
    target: 'direct',
    position: 'top',
    rules: [{ match: builtin('bt'), note: 'BT 与 PT 网站' }],
  },
  {
    key: 'speedtest',
    label: '网络测速',
    desc: 'Speedtest 等测速网站直连，测的是家里的宽带，也不耗节点流量。',
    target: 'direct',
    position: 'top',
    rules: [{ match: builtin('speedtest'), note: '网络测速' }],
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
    desc: 'Telegram、X、Instagram、WhatsApp、Discord、TikTok、Zoom 等。',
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
    key: 'games',
    label: '游戏',
    desc: 'Steam 商店、Epic、PlayStation、Xbox、任天堂、Minecraft 等。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: builtin('games'), note: '游戏' }],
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
    key: 'cn-more',
    label: '更多国内网站',
    desc: '约 10 万个不太常见的国内网站直连，放在最后兜底。',
    target: 'direct',
    position: 'bottom',
    rules: [{ match: builtin('cn-more'), note: '更多国内网站' }],
  },
  {
    key: 'smtp',
    label: '禁止发邮件端口',
    desc: '拦截 25 / 465 / 587 端口，防止 VM 被用来发垃圾邮件导致节点被封。',
    target: 'block',
    position: 'guard',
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
 * Add a pack to an existing rule list without mutating it. Packs stay in
 * RULE_PACKS order, the first match wins (AI before Google, 国内 before 游戏);
 * the user's own rules keep going first wherever the order allows it, see
 * PackPosition. Adding a pack whose notes already exist replaces those rules
 * instead of duplicating them.
 */
export function addPack(rules: readonly Rule[], pack: RulePack, outbound: OutboundRef): Rule[] {
  const notes = new Set(pack.rules.map(r => r.note))
  const kept = rules.filter(r => !notes.has(r.note))
  const [main, ...rest] = packRules(pack, outbound)
  const i = packPlace(kept, pack)
  return [...kept.slice(0, i), main!, ...kept.slice(i), ...rest]
}

function packPlace(kept: readonly Rule[], pack: RulePack): number {
  const mine = RULE_PACKS.indexOf(pack)
  const idx = kept.map(packIndex)
  // what closes the list: 国内 IP, and 更多国内网站 for the packs before it
  let end = kept.length
  while (end > 0 && (isCnIp(kept[end - 1]!) || (pack.position !== 'bottom' && idx[end - 1] === RULE_PACKS.findIndex(p => p.position === 'bottom'))))
    end--
  if (pack.position === 'bottom')
    return end
  const afterEarlier = idx.findLastIndex(x => x < mine) + 1
  if (pack.position === 'guard') {
    const other = idx.findIndex(x => x > 0 && x < Infinity)
    return other < 0 ? end : other
  }
  if (pack.position === 'top') {
    // behind 禁止发邮件端口, unless that one stands behind later packs
    const guard = kept.findIndex(isGuard)
    return mine > 0 && guard >= afterEarlier && !idx.slice(0, guard).some(x => x > mine && x < Infinity) ? guard + 1 : afterEarlier
  }
  const later = idx.findIndex(x => x > mine && x < Infinity)
  const own = kept.slice(0, end).findLastIndex((r, k) => idx[k] === Infinity && !isGuard(r) && !isCnIp(r))
  return Math.min(end, Math.max(later < 0 ? end : later, own + 1, afterEarlier))
}

const isGuard = (r: Rule) => RULE_PACKS.some(p => p.position === 'guard' && isPackRule(r, p))

/** a plain 国内 IP rule */
function isCnIp(r: Rule): boolean {
  return r.note === '国内 IP' || (!r.match.invert && Object.keys(r.match).length === 1 && r.match.geoip?.length === 1 && r.match.geoip[0] === 'cn')
}

/** The rule is this pack's main rule: by its note (a version the user changed counts) or by its category. */
function isPackRule(r: Pick<Rule, 'match' | 'note'>, pack: RulePack): boolean {
  const main = pack.rules[0]!
  const set = main.match.ruleSet?.[0]
  return r.note === main.note || (!!set && !r.match.invert && !!r.match.ruleSet?.includes(set))
}

/** place of the rule's pack in RULE_PACKS; Infinity = not a pack that has one */
function packIndex(r: Rule): number {
  const i = RULE_PACKS.findIndex(p => p.position !== 'guard' && isPackRule(r, p))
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
    add('cn-more')
    return { rules, defaultOutbound: opts.node }
  }
  if (mode === 'proxy-all')
    return { rules, defaultOutbound: opts.node }
  // only-sites
  for (const k of opts.packs ?? [])
    add(k, opts.node)
  return { rules, defaultOutbound: 'direct' }
}
