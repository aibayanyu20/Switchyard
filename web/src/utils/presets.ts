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

const PRIVATE_CIDRS = [
  '10.0.0.0/8',
  '172.16.0.0/12',
  '192.168.0.0/16',
  '100.64.0.0/10',
  '169.254.0.0/16',
  'fc00::/7',
  'fe80::/10',
]

export const RULE_PACKS: readonly RulePack[] = [
  {
    key: 'lan',
    label: '局域网直连',
    desc: '访问内网地址（192.168.x.x 等）和 .local / .lan 域名时不走代理。',
    target: 'direct',
    position: 'top',
    rules: [{ match: { ipCidr: PRIVATE_CIDRS, domainSuffix: ['local', 'lan', 'internal'] }, note: '局域网直连' }],
  },
  {
    key: 'ads',
    label: '去广告',
    desc: '拦截常见广告和跟踪域名。',
    target: 'block',
    position: 'top',
    rules: [{ match: { geosite: ['category-ads-all'] }, note: '去广告' }],
  },
  {
    key: 'cn',
    label: '国内直连',
    desc: '国内网站和国内 IP 直接访问，速度快也不浪费流量。',
    target: 'direct',
    position: 'bottom',
    rules: [{ match: { geosite: ['cn'], geoip: ['cn'] }, note: '国内直连' }],
  },
  {
    key: 'ai',
    label: 'AI 服务',
    desc: 'ChatGPT、Claude、Gemini、Perplexity、Grok、Cursor 等。',
    target: 'proxy',
    position: 'top',
    rules: [{
      match: {
        domainSuffix: [
          'openai.com', 'chatgpt.com', 'oaistatic.com', 'oaiusercontent.com',
          'anthropic.com', 'claude.ai', 'claude.com',
          'gemini.google.com', 'generativelanguage.googleapis.com', 'aistudio.google.com',
          'perplexity.ai', 'x.ai', 'grok.com', 'cursor.com', 'cursor.sh',
        ],
      },
      note: 'AI 服务',
    }],
  },
  {
    key: 'streaming',
    label: '流媒体',
    desc: 'Netflix、Disney+、YouTube、Spotify、HBO。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: { geosite: ['netflix', 'disney', 'youtube', 'spotify', 'hbo'] }, note: '流媒体' }],
  },
  {
    key: 'dev',
    label: '开发工具',
    desc: 'GitHub、Docker、npm、Go、PyPI、Hugging Face 等下载源。',
    target: 'proxy',
    position: 'top',
    rules: [{
      match: {
        geosite: ['github'],
        domainSuffix: [
          'githubusercontent.com', 'ghcr.io', 'docker.io', 'docker.com', 'gcr.io', 'k8s.io',
          'npmjs.org', 'npmjs.com', 'golang.org', 'go.dev', 'pypi.org', 'pythonhosted.org', 'huggingface.co',
        ],
      },
      note: '开发工具',
    }],
  },
  {
    key: 'google',
    label: 'Google',
    desc: 'Google 搜索、Gmail、Google Drive 等全部 Google 服务。',
    target: 'proxy',
    position: 'top',
    rules: [{ match: { geosite: ['google'] }, note: 'Google' }],
  },
  {
    key: 'telegram',
    label: 'Telegram',
    desc: 'Telegram 的域名和服务器 IP 段。',
    target: 'proxy',
    position: 'top',
    rules: [{
      match: {
        geosite: ['telegram'],
        ipCidr: [
          '91.108.4.0/22', '91.108.8.0/22', '91.108.12.0/22', '91.108.16.0/22', '91.108.56.0/22',
          '149.154.160.0/20', '2001:b28:f23d::/48', '2001:b28:f23f::/48', '2001:67c:4e8::/48',
        ],
      },
      note: 'Telegram',
    }],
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
 * Add a pack to an existing rule list without mutating it.
 * "top" packs go after any existing top-position rules from other packs
 * (i.e. before the user's first non-pack rule); "bottom" packs are appended.
 * Adding a pack whose note already exists in the list replaces those rules
 * instead of duplicating them.
 */
export function addPack(rules: readonly Rule[], pack: RulePack, outbound: OutboundRef): Rule[] {
  const notes = new Set(pack.rules.map(r => r.note))
  const kept = rules.filter(r => !notes.has(r.note))
  const added = packRules(pack, outbound)
  if (pack.position === 'bottom')
    return [...kept, ...added]
  const topNotes = new Set(RULE_PACKS.filter(p => p.position === 'top').flatMap(p => p.rules.map(r => r.note)))
  let i = 0
  while (i < kept.length && topNotes.has(kept[i].note))
    i++
  return [...kept.slice(0, i), ...added, ...kept.slice(i)]
}

/** Whether the list already contains every rule of the pack (matched by note). */
export function hasPack(rules: readonly Rule[], pack: RulePack): boolean {
  return pack.rules.every(pr => rules.some(r => r.note === pr.note))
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
