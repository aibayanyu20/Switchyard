// v0.16 rules code mode: the single source of field documentation. It feeds the 「字段说明」
// panel, the JSON schema descriptions (jsonSchemas.ts), the YAML hover / completion
// (yamlAssist.ts) and the YAML header comments (ruleDoc.ts), so the docs never drift.
// Pure (no Vue / monaco / yaml imports): tests/ruleDocs.test.ts.

import type { RuleContext } from './layers.ts'
import type { CondType } from './ruleTree.ts'
import { BACKUPS_HINT, MAX_BACKUPS } from './failover.ts'
import { BOX_META, COND_META, COND_TYPES, MAX_CHILDREN, MAX_LEAVES, MAX_LOGICAL_DEPTH } from './ruleTree.ts'

/** where a rule list lives (same values as RuleContext) */
export type RuleScope = RuleContext
/** code mode language */
export type CodeLang = 'yaml' | 'json'

/** same limit as the server (layers.MAX_RULES; repeated here to keep this module dependency-light) */
const MAX_RULES_DOC = 1000

export interface FieldDoc {
  /** 'domainSuffix', 'outbound', 'logical.mode', 'rules', … */
  key: string
  group: 'doc' | 'rule' | 'target' | 'port' | 'source' | 'other' | 'logic'
  /** Chinese label (COND_META.label for conditions) */
  title: string
  /** '字符串列表' | '整数列表' | '是/否' | '文字' | '单选' … */
  type: string
  /** enum values (network, ipVersion, protocol, client, mode, stage, outbound kinds) */
  values?: { value: string | number | boolean, label: string }[]
  /** human text, e.g. '不写 = 启用' */
  default?: string
  /** one line (completion detail) */
  summary: string
  /** paragraph incl. semantics and limits */
  detail: string
  /** YAML fragment, e.g. 'domainSuffix: [openai.com]' */
  example: string
  /** the example as data (JSON rendering) */
  exampleValue: unknown
  /** e.g. stage → ['global']; undefined = everywhere */
  scopes?: RuleScope[]
  /** links to a ruleExamples entry */
  exampleId?: string
}

export const GROUP_TITLES: Readonly<Record<FieldDoc['group'], string>> = {
  doc: '整体结构',
  rule: '每条规则',
  target: `匹配条件 · ${BOX_META.target.title}`,
  port: `匹配条件 · ${BOX_META.port.title}`,
  source: `匹配条件 · ${BOX_META.source.title}`,
  other: `匹配条件 · ${BOX_META.other.title}`,
  logic: '组合与取反',
}

const COND_EXAMPLE: Readonly<Record<CondType, unknown>> = {
  domainSuffix: ['openai.com', 'anthropic.com'],
  domain: ['www.example.com'],
  domainKeyword: ['google'],
  domainRegex: ['^stun\\..+'],
  geosite: ['netflix', 'cn'],
  geoip: ['cn'],
  ipCidr: ['1.1.1.1/32', '10.0.0.0/8'],
  ipIsPrivate: true,
  ruleSet: ['my-sites'],
  port: [80, 443],
  portRange: ['8000:9000'],
  sourceIpCidr: ['192.168.1.50/32'],
  sourceIpIsPrivate: true,
  sourcePort: [51820],
  sourcePortRange: ['10000:20000'],
  network: 'udp',
  ipVersion: 6,
  protocol: ['bittorrent'],
  client: ['safari'],
}

const COND_EXAMPLE_ID: Readonly<Record<CondType, string>> = {
  domainSuffix: 'domain-suffix',
  domain: 'domain',
  domainKeyword: 'domain-keyword',
  domainRegex: 'domain-regex',
  geosite: 'geosite',
  geoip: 'geoip',
  ipCidr: 'ip-cidr',
  ipIsPrivate: 'ip-private',
  ruleSet: 'rule-set',
  port: 'port',
  portRange: 'port-range',
  sourceIpCidr: 'source-ip',
  sourceIpIsPrivate: 'source-private',
  sourcePort: 'source-port',
  sourcePortRange: 'source-port-range',
  network: 'network',
  ipVersion: 'ip-version',
  protocol: 'protocol',
  client: 'client',
}

const SAFE_PLAIN = /^[a-z0-9一-鿿][\w.\-/@一-鿿]*$/i

/** a scalar as inline YAML (plain when safe, else single-quoted; port ranges double-quoted) */
export function yamlScalar(v: unknown): string {
  if (typeof v === 'number' || typeof v === 'boolean')
    return String(v)
  const s = String(v)
  if (/^\d*:\d*$/.test(s))
    return `"${s}"`
  if (SAFE_PLAIN.test(s) && !/^(?:true|false|null|~|\d+(?:\.\d+)?)$/i.test(s))
    return s
  return `'${s.replace(/'/g, '\'\'')}'`
}

/** a value as inline YAML (flow lists / maps) */
export function yamlInline(v: unknown): string {
  if (Array.isArray(v))
    return `[${v.map(yamlInline).join(', ')}]`
  if (v && typeof v === 'object')
    return `{${Object.entries(v).map(([k, x]) => `${k}: ${yamlInline(x)}`).join(', ')}}`
  return yamlScalar(v)
}

function typeOf(t: CondType): string {
  const meta = COND_META[t]
  switch (meta.value) {
    case 'strings': return meta.options ? '列表（从可选值里选）' : '字符串列表'
    case 'ints': return '整数列表'
    case 'bool': return '是/否（true / false）'
    case 'string': return '单选（文字）'
    case 'int': return '单选（数字 4 或 6）'
  }
}

function condDoc(t: CondType): FieldDoc {
  const meta = COND_META[t]
  const box = BOX_META[meta.box]
  const values = meta.options?.map(o => ({ value: meta.value === 'int' ? Number(o.value) : o.value, label: o.label }))
  const semantics = meta.value === 'bool'
    ? '写 true 才生效；false 或不写 = 不限制。'
    : meta.value === 'string' || meta.value === 'int'
      ? '只能填一个值；不写 = 不限制。'
      : '写成列表，可以填多个值，命中任意一个就算。'
  const extra: string[] = []
  if (t === 'port' || t === 'sourcePort')
    extra.push('端口范围 1–65535，也可以写成 "443" 这样的文字。')
  if (t === 'portRange' || t === 'sourcePortRange')
    extra.push('建议加引号，例如 "8000:9000"。')
  if (t === 'domainRegex')
    extra.push('正则里有特殊符号，YAML 里请用单引号括起来。')
  if (t === 'ruleSet')
    extra.push('名字要和「分流规则 → 规则库」里的一致：内置的是 builtin-ai、builtin-cn 这类，自己建的用自己起的名字。同一条规则里不能再写域名、IP、geosite/geoip、端口或来源条件，需要时请放进「组合条件」（logical）的另一组。')
  const exampleValue = COND_EXAMPLE[t]
  return {
    key: t,
    group: meta.box,
    title: meta.label,
    type: typeOf(t),
    values,
    default: '不写 = 不限制',
    summary: meta.help,
    detail: [
      `${meta.help}。${meta.example}。`,
      semantics,
      `「${box.title}」这一类：${box.hint}；不同类的条件要同时满足。`,
      ...extra,
    ].join(''),
    example: `${t}: ${yamlInline(exampleValue)}`,
    exampleValue,
    exampleId: COND_EXAMPLE_ID[t],
  }
}

const OUTBOUND_VALUES: FieldDoc['values'] = [
  { value: 'direct', label: '直连（不走代理）' },
  { value: 'block', label: '拦截（立即断开）' },
  { value: 'drop', label: '静默拦截（丢弃，对方等到超时）' },
  { value: 'node:编号', label: '走某个节点，例如 node:3' },
  { value: 'relay:编号', label: '从中转机直接出网，例如 relay:1' },
]

const HAND: readonly FieldDoc[] = [
  {
    key: 'rules',
    group: 'doc',
    title: '规则列表',
    type: '列表',
    default: '不写 = 没有规则',
    summary: '最外层只有 rules，下面一条一条列规则',
    detail: `从上往下检查，命中第一条就停，后面的不再看。最多 ${MAX_RULES_DOC} 条。字段名和接口 PUT …/rules 的请求体完全一样。`,
    example: 'rules:\n  - match: {domainSuffix: [openai.com]}\n    outbound: node:1',
    exampleValue: [{ match: { domainSuffix: ['openai.com'] }, outbound: 'node:1' }],
  },
  {
    key: 'note',
    group: 'rule',
    title: '备注',
    type: '文字',
    default: '不写 = 没有备注',
    summary: '给自己看的说明，例如「AI 网站」',
    detail: '只用来帮你认出这条规则，不影响分流。',
    example: 'note: AI 网站',
    exampleValue: 'AI 网站',
    exampleId: 'disabled-note',
  },
  {
    key: 'enabled',
    group: 'rule',
    title: '启用',
    type: '是/否（true / false）',
    values: [{ value: true, label: '启用' }, { value: false, label: '停用（保留但不生效）' }],
    default: '不写 = 启用',
    summary: '写 false 可以暂时停用这条规则',
    detail: '停用的规则保留在列表里，但不参与分流。只有停用时才需要写 enabled: false。',
    example: 'enabled: false',
    exampleValue: false,
    exampleId: 'disabled-note',
  },
  {
    key: 'stage',
    group: 'rule',
    title: '前置 / 后置',
    type: '单选',
    values: [{ value: 'pre', label: '前置：比设备自己的规则先检查' }, { value: '', label: '后置（不写）：设备规则都没命中时才检查' }],
    default: '不写 = 后置',
    summary: '只有全局规则有：pre 表示前置规则',
    detail: '前置全局规则比每台设备自己的规则、节点规则都先检查，适合所有设备都必须遵守的规则（拦广告、局域网直连）。不写就是后置全局规则。也接受 post，等同于不写。',
    example: 'stage: pre',
    exampleValue: 'pre',
    scopes: ['global'],
    exampleId: 'stage-pre',
  },
  {
    key: 'match',
    group: 'rule',
    title: '匹配条件',
    type: '对象',
    summary: '满足什么条件时命中（必填）',
    detail: '同一类条件里写多个值，命中任意一个就算；不同类条件要同时满足（例如「网站」+「端口」= 访问这个网站的这个端口）。需要「或者」「并且」嵌套时用 logical，需要「不满足时才命中」用 invert。至少要写一个条件。',
    example: 'match:\n  domainSuffix: [openai.com]\n  port: [443]',
    exampleValue: { domainSuffix: ['openai.com'], port: [443] },
    exampleId: 'site-and-port',
  },
  {
    key: 'outbound',
    group: 'rule',
    title: '怎么走',
    type: '单选（文字）',
    values: OUTBOUND_VALUES,
    summary: '命中后怎么走：direct / block / drop / node:编号 / relay:编号（必填）',
    detail: 'direct 直连；block 拦截，立即断开；drop 静默拦截，对方会一直等到超时；node:编号 走某个节点（编号见「节点」页，输入 node: 会提示）；relay:编号 从中转机直接出网。',
    example: 'outbound: node:1',
    exampleValue: 'node:1',
    exampleId: 'out-direct',
  },
  {
    key: 'backups',
    group: 'rule',
    title: '备用节点',
    type: '列表（node:编号 / relay:编号）',
    default: '不写 = 只走主节点',
    summary: `主节点不可用时按顺序换（最多 ${MAX_BACKUPS} 个）`,
    detail: `${BACKUPS_HINT}。只有 outbound 是节点或中转机时才能写；不能和主节点相同，不能重复，最多 ${MAX_BACKUPS} 个。`,
    example: 'backups: [node:2, relay:1]',
    exampleValue: ['node:2', 'relay:1'],
    exampleId: 'backups',
  },
  {
    key: 'id',
    group: 'rule',
    title: '编号',
    type: '整数',
    default: '不用写',
    summary: '服务器分配，代码里不用写，写了也会被忽略',
    detail: '规则编号由服务器分配。全局规则保存时会自动找回原来的编号，设备上「这条不用」的设置仍然有效；改了条件的规则会当成新规则。',
    example: 'id: 12',
    exampleValue: 12,
  },
  {
    key: 'invert',
    group: 'logic',
    title: '取反',
    type: '是/否（true / false）',
    values: [{ value: true, label: '不满足这些条件时才命中' }, { value: false, label: '正常（不写）' }],
    default: '不写 = 不取反',
    summary: '反过来：不满足这些条件时才命中',
    detail: '和其他条件写在同一层，例如 {geosite: [cn], invert: true} 表示「不是国内网站」。只写 invert 不写条件是不行的。',
    example: 'invert: true',
    exampleValue: true,
    exampleId: 'invert',
  },
  {
    key: 'logical',
    group: 'logic',
    title: '组合条件',
    type: '对象（mode + rules）',
    summary: '把几组条件用「并且 / 或者」组合起来',
    detail: `mode 是 and（每组都满足）或 or（任意一组满足），rules 是子条件列表，每一项和 match 写法相同，也可以再嵌套 logical。用了 logical 时，同一层只能再写 invert，其他条件要放进 rules 里。最多嵌套 ${MAX_LOGICAL_DEPTH} 层，每层 1–${MAX_CHILDREN} 组，总共不超过 ${MAX_LEAVES} 组条件。`,
    example: 'logical:\n  mode: and\n  rules:\n    - geosite: [youtube]\n    - network: udp',
    exampleValue: { mode: 'and', rules: [{ geosite: ['youtube'] }, { network: 'udp' }] },
    exampleId: 'logical-and',
  },
  {
    key: 'logical.mode',
    group: 'logic',
    title: '组合方式',
    type: '单选',
    values: [{ value: 'and', label: '并且：每一组都要满足' }, { value: 'or', label: '或者：满足任意一组就算' }],
    summary: 'and = 并且，or = 或者（必填）',
    detail: 'and：rules 里每一组都满足才命中；or：满足任意一组就命中。',
    example: 'mode: or',
    exampleValue: 'or',
    exampleId: 'logical-or',
  },
  {
    key: 'logical.rules',
    group: 'logic',
    title: '子条件',
    type: '列表',
    summary: `子条件列表，每项写法和 match 一样（1–${MAX_CHILDREN} 组）`,
    detail: `每一项都是一组条件，写法和 match 相同，可以带 invert，也可以再嵌套 logical（最多 ${MAX_LOGICAL_DEPTH} 层）。`,
    example: 'rules:\n  - ruleSet: [my-sites]\n  - domainSuffix: [example.org]',
    exampleValue: [{ ruleSet: ['my-sites'] }, { domainSuffix: ['example.org'] }],
    exampleId: 'logical-or',
  },
]

/** every documented field: hand-written rule / logic fields plus one entry per condition */
export const FIELD_DOCS: readonly FieldDoc[] = [
  ...HAND.filter(d => d.group === 'doc' || d.group === 'rule'),
  ...COND_TYPES.map(condDoc),
  ...HAND.filter(d => d.group === 'logic'),
]

const BY_KEY = new Map(FIELD_DOCS.map(d => [d.key, d]))

/** doc of a field ('domainSuffix', 'logical.mode', …); 'mode' resolves to logical.mode */
export function fieldDoc(key: string): FieldDoc | undefined {
  return BY_KEY.get(key) ?? (key === 'mode' ? BY_KEY.get('logical.mode') : undefined)
}

/** the field's example in the given language (JSON: `"key": value`) */
export function fieldExample(d: FieldDoc, lang: CodeLang): string {
  if (lang === 'yaml')
    return d.example
  const name = d.key.includes('.') ? d.key.split('.').pop()! : d.key
  return `"${name}": ${JSON.stringify(d.exampleValue)}`
}

/** hover / markdownDescription text: title, summary, detail, values, default, example */
export function fieldMarkdown(d: FieldDoc, lang: CodeLang): string {
  const parts = [`**${d.key}** · ${d.title}（${d.type}）`, d.detail]
  if (d.values?.length)
    parts.push(`可选值：${d.values.map(v => `\`${v.value === '' ? '（不写）' : String(v.value)}\` ${v.label}`).join('；')}`)
  if (d.default)
    parts.push(`默认：${d.default}`)
  if (d.scopes?.length)
    parts.push(`只用于：${d.scopes.map(s => SCOPE_NAME[s]).join('、')}`)
  parts.push(`\`\`\`${lang}\n${fieldExample(d, lang)}\n\`\`\``)
  return parts.join('\n\n')
}

export const SCOPE_NAME: Readonly<Record<RuleScope, string>> = {
  device: '设备规则',
  node: '节点规则',
  global: '全局规则',
}

/**
 * YAML header comment lines (without the leading "# "). `defaultLine` is the device's
 * fallback in words, e.g. "香港01（备用：日本02）".
 */
export function docHeader(scope: RuleScope, label: string | undefined, defaultLine: string): string[] {
  const name = label ? `「${label}」` : ''
  const title = scope === 'device'
    ? `Switchyard 分流规则 · 设备${name}`
    : scope === 'node'
      ? `Switchyard 节点规则 · 节点${name}`
      : 'Switchyard 全局规则（对所有设备生效）'
  const flow = scope === 'device'
    ? `从上往下检查，命中第一条就停；都没命中时走默认出口${defaultLine ? `：${defaultLine}` : ''}`
    : scope === 'node'
      ? '默认出口是这个节点的设备都会用到；从上往下检查，命中第一条就停，都没命中时接着看后置全局规则'
      : 'stage: pre 是前置规则（比设备自己的规则先检查），不写 stage 是后置规则（设备规则都没命中时才检查）'
  return [
    title,
    flow,
    '每条规则 = match（满足什么条件）+ outbound（怎么走），可选 backups / note / enabled',
    'outbound：direct 直连 · block 拦截 · drop 静默拦截 · node:编号 走节点 · relay:编号 从中转机出网',
    '字段说明：右侧「字段说明」，或把鼠标停在字段名上；输入时按 Ctrl+空格 看可选项',
  ]
}

export const LIMITS_DOC: readonly { label: string, value: string }[] = [
  { label: '规则条数', value: `最多 ${MAX_RULES_DOC} 条` },
  { label: '组合条件嵌套', value: `最多 ${MAX_LOGICAL_DEPTH} 层` },
  { label: '每个组合里的组数', value: `1–${MAX_CHILDREN} 组` },
  { label: '一条规则的条件组', value: `最多 ${MAX_LEAVES} 组` },
  { label: '备用节点', value: `最多 ${MAX_BACKUPS} 个` },
  { label: '域名长度', value: '最多 253 个字符' },
  { label: '域名正则', value: '每个最多 1024 个字符；Go RE2 语法，不支持前后瞻和反向引用' },
]
