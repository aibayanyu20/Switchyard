// v0.16 rules code mode: one copy-and-adapt example per kind of rule. Stored as Rule data and
// rendered to YAML or JSON by the editor's own serializer (ruleDoc.ts), so examples always
// round-trip. Node refs use the placeholders node:1 / node:2 / relay:1 (see exampleRules).
// Pure: tests/ruleExamples.test.ts.

import type { OutboundRef, Rule, RuleMatch } from '../api/types.ts'
import type { RuleScope } from './ruleDocs.ts'
import { sanitizeBackups } from './failover.ts'

export type ExampleGroup = '访问的目标' | '端口' | '来源' | '其它条件' | '组合与取反' | '怎么走' | '备用节点' | '全局规则'

export interface RuleExample {
  id: string
  group: ExampleGroup
  /** short Chinese title */
  title: string
  /** one-line Chinese explanation */
  explain: string
  /** default: every scope */
  scopes?: RuleScope[]
  /** usually one rule (id 0) */
  rules: Rule[]
}

export const EXAMPLE_GROUPS: readonly ExampleGroup[] = ['访问的目标', '端口', '来源', '其它条件', '组合与取反', '怎么走', '备用节点', '全局规则']

const REF_HINT = '把 node:1 换成你的节点编号（输入 node: 会提示）'

function r(match: RuleMatch, outbound: OutboundRef, extra: Partial<Rule> = {}): Rule {
  return { id: 0, enabled: true, note: '', match, outbound, ...extra }
}

export const RULE_EXAMPLES: readonly RuleExample[] = [
  { id: 'domain-suffix', group: '访问的目标', title: '网站及其子域名', explain: `最常用：写主域名，子域名一起匹配。${REF_HINT}`, rules: [r({ domainSuffix: ['openai.com', 'anthropic.com'] }, 'node:1', { note: 'AI 网站' })] },
  { id: 'domain', group: '访问的目标', title: '完整域名', explain: '只匹配这一个域名，不含子域名', rules: [r({ domain: ['www.example.com'] }, 'direct')] },
  { id: 'domain-keyword', group: '访问的目标', title: '域名包含关键词', explain: '域名里含有这个词就算，范围较大', rules: [r({ domainKeyword: ['google'] }, 'node:1')] },
  { id: 'domain-regex', group: '访问的目标', title: '域名正则', explain: 'Go RE2 语法，不支持前后瞻；YAML 里用单引号括起来', rules: [r({ domainRegex: ['^stun\\..+'] }, 'block')] },
  { id: 'geosite', group: '访问的目标', title: '网站分类', explain: '社区维护的分类：cn 表示国内网站', rules: [r({ geosite: ['cn'] }, 'direct')] },
  { id: 'geosite-ads', group: '访问的目标', title: '拦广告', explain: '用广告分类直接拦截', rules: [r({ geosite: ['category-ads-all'] }, 'block', { note: '拦广告' })] },
  { id: 'geoip', group: '访问的目标', title: 'IP 所在国家/地区', explain: '目标 IP 在中国就直连（只对访问 IP 的连接有效）', rules: [r({ geoip: ['cn'] }, 'direct')] },
  { id: 'ip-cidr', group: '访问的目标', title: 'IP 段', explain: '访问这些 IP 或网段；单个 IP 写 /32', rules: [r({ ipCidr: ['1.1.1.1/32', '10.0.0.0/8'] }, 'direct')] },
  { id: 'ip-private', group: '访问的目标', title: '局域网地址', explain: '访问内网（192.168.x.x 等）直连', rules: [r({ ipIsPrivate: true }, 'direct', { note: '局域网直连' })] },
  { id: 'rule-set', group: '访问的目标', title: '我的规则集', explain: '引用「我的规则集」里的名字：先在「我的规则集」建一个叫 my-sites 的', rules: [r({ ruleSet: ['my-sites'] }, 'node:1')] },
  { id: 'port', group: '端口', title: '目标端口', explain: '比如拦掉发邮件的 25 端口', rules: [r({ port: [25] }, 'block')] },
  { id: 'port-range', group: '端口', title: '端口范围', explain: 'a:b，也可以写 :b（b 及以下）或 a:（a 及以上）', rules: [r({ portRange: ['6881:6889'] }, 'direct')] },
  { id: 'site-and-port', group: '端口', title: '网站 + 端口', explain: '不同类条件要同时满足：访问 example.com 的 8443 端口', rules: [r({ domainSuffix: ['example.com'], port: [8443] }, 'node:1')] },
  { id: 'source-ip', group: '来源', title: '来源 IP', explain: '只对这台局域网机器生效（旁路由）', rules: [r({ sourceIpCidr: ['192.168.1.50/32'] }, 'node:1')] },
  { id: 'source-private', group: '来源', title: '来源是局域网', explain: '从内网发起、访问 nas.example.com 的连接直连', rules: [r({ sourceIpIsPrivate: true, domainSuffix: ['nas.example.com'] }, 'direct')] },
  { id: 'source-port', group: '来源', title: '来源端口', explain: '按发起连接的本地端口区分（很少用到）', rules: [r({ sourcePort: [51820] }, 'direct')] },
  { id: 'source-port-range', group: '来源', title: '来源端口范围', explain: '发起连接的端口在这个范围内', rules: [r({ sourcePortRange: ['10000:20000'] }, 'direct')] },
  { id: 'network', group: '其它条件', title: '只看 UDP', explain: '例：拦掉 UDP 443（QUIC），让浏览器退回 TCP', rules: [r({ network: 'udp', port: [443] }, 'block')] },
  { id: 'ip-version', group: '其它条件', title: '只看 IPv6', explain: 'IPv6 连接走直连', rules: [r({ ipVersion: 6 }, 'direct')] },
  { id: 'protocol', group: '其它条件', title: '识别流量类型', explain: 'BT 下载直连（需要识别流量，新连接最多多等 0.3 秒）', rules: [r({ protocol: ['bittorrent'] }, 'direct')] },
  { id: 'client', group: '其它条件', title: '识别浏览器', explain: '按 QUIC 指纹认浏览器（需要识别流量）', rules: [r({ client: ['safari'], domainSuffix: ['example.com'] }, 'node:1')] },
  { id: 'invert', group: '组合与取反', title: '取反', explain: '不是国内网站的都走代理', rules: [r({ geosite: ['cn'], invert: true }, 'node:1')] },
  { id: 'logical-and', group: '组合与取反', title: '同时满足（and）', explain: '访问 YouTube 并且是 UDP 时拦截', rules: [r({ logical: { mode: 'and', rules: [{ geosite: ['youtube'] }, { network: 'udp' }] } }, 'block')] },
  { id: 'logical-or', group: '组合与取反', title: '满足任意一组（or）', explain: '在规则集 my-sites 里，或者是 example.org，都走代理', rules: [r({ logical: { mode: 'or', rules: [{ ruleSet: ['my-sites'] }, { domainSuffix: ['example.org'] }] } }, 'node:1')] },
  { id: 'logical-nested', group: '组合与取反', title: '嵌套 + 取反', explain: '不在国内、且不是局域网 → 走代理（组合最多 3 层）', rules: [r({ logical: { mode: 'and', rules: [{ geoip: ['cn'], invert: true }, { ipIsPrivate: true, invert: true }] } }, 'node:1')] },
  { id: 'out-direct', group: '怎么走', title: '直连', explain: 'outbound: direct，不经过代理', rules: [r({ domainSuffix: ['baidu.com'] }, 'direct')] },
  { id: 'out-block-drop', group: '怎么走', title: '拦截 vs 静默拦截', explain: 'block 立即断开；drop 不回应，对方等到超时', rules: [r({ domainSuffix: ['doubleclick.net'] }, 'block'), r({ domainSuffix: ['tracker.example'] }, 'drop')] },
  { id: 'out-node', group: '怎么走', title: '走某个节点', explain: `outbound: node:编号。${REF_HINT}`, rules: [r({ domainSuffix: ['github.com'] }, 'node:1')] },
  { id: 'out-relay', group: '怎么走', title: '从中转机出网', explain: 'relay:编号 直接从中转机访问（不经过节点）', rules: [r({ domainSuffix: ['example.com'] }, 'relay:1')] },
  { id: 'backups', group: '备用节点', title: '主节点 + 备用', explain: '主节点不可用时按顺序换，恢复后切回（最多 8 个）', rules: [r({ domainSuffix: ['netflix.com'] }, 'node:1', { backups: ['node:2', 'relay:1'] })] },
  { id: 'disabled-note', group: '怎么走', title: '先停用', explain: '写好但暂时不生效，加备注方便找', rules: [r({ domainSuffix: ['example.net'] }, 'direct', { note: '临时关掉', enabled: false })] },
  { id: 'stage-pre', group: '全局规则', title: '前置全局规则', explain: 'stage: pre 比设备自己的规则先检查；不写 stage 就是后置', scopes: ['global'], rules: [r({ geosite: ['category-ads-all'] }, 'block', { note: '所有设备拦广告', stage: 'pre' })] },
]

/** examples shown for a scope */
export function examplesFor(scope: RuleScope): RuleExample[] {
  return RULE_EXAMPLES.filter(e => !e.scopes || e.scopes.includes(scope))
}

export function exampleById(id: string): RuleExample | undefined {
  return RULE_EXAMPLES.find(e => e.id === id)
}

/**
 * The example's rules with the placeholders replaced: node:1 → the first node id,
 * node:2 → the second (or the first again, deduped from backups), relay:1 → the first relay.
 * Placeholders stay when there is nothing to substitute (validation then names them).
 * Non-global scopes drop `stage`.
 */
export function exampleRules(ex: RuleExample, ctx: { nodeIds: readonly number[], relayIds: readonly number[], scope?: RuleScope }): Rule[] {
  const sub = (ref: OutboundRef): OutboundRef => {
    const m = /^(node|relay):(\d)$/.exec(ref)
    if (!m)
      return ref
    const ids = m[1] === 'node' ? ctx.nodeIds : ctx.relayIds
    if (!ids.length)
      return ref
    const id = ids[Number(m[2]) - 1] ?? ids[0]!
    return `${m[1]}:${id}` as OutboundRef
  }
  return ex.rules.map((rule) => {
    const outbound = sub(rule.outbound)
    const { stage, backups, ...rest } = structuredClone(rule)
    const b = sanitizeBackups(outbound, (backups ?? []).map(sub))
    return {
      ...rest,
      outbound,
      ...(b.length ? { backups: b } : {}),
      ...(ctx.scope && ctx.scope !== 'global' ? {} : stage ? { stage } : {}),
    }
  })
}

/** search by title, explanation, group and the condition keys used */
export function exampleMatches(ex: RuleExample, q: string): boolean {
  const s = q.trim().toLowerCase()
  if (!s)
    return true
  const hay = [ex.title, ex.explain, ex.group, ex.id, JSON.stringify(ex.rules)].join(' ').toLowerCase()
  return s.split(/\s+/).every(w => hay.includes(w))
}
