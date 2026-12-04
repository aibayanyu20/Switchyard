// v0.19 配置体检 (风险检查): pure helpers for the risk list, the overview line and the
// per-page RuleCheckPanel. No Vue / API imports (tests/configCheck.test.ts).

import type {
  ConfigCheckApplyInput,
  ConfigCheckSummary,
  Finding,
  FindingCategory,
  FindingRuleRef,
  FindingScope,
  FindingSeverity,
  RuleCheckFinding,
  RuleCheckRef,
  RuleCheckResponse,
} from '../api/types.ts'

export const SEVERITY_ORDER: readonly FindingSeverity[] = ['danger', 'warn', 'info']

export const SEVERITY_LABEL: Readonly<Record<FindingSeverity, string>> = {
  danger: '危险',
  warn: '警告',
  info: '提示',
}

/** one line under each severity group heading */
export const SEVERITY_HINT: Readonly<Record<FindingSeverity, string>> = {
  danger: '流量会失败或泄露，建议马上处理',
  warn: '实际走向和你想的可能不一样',
  info: '不影响使用，了解一下就好',
}

export const CATEGORY_ORDER: readonly FindingCategory[] = ['conflict', 'exit', 'dns', 'failover']

export const CATEGORY_LABEL: Readonly<Record<FindingCategory, string>> = {
  conflict: '规则冲突',
  exit: '出口',
  dns: 'DNS',
  failover: '备用节点',
}

const SCOPE_TYPE_LABEL: Readonly<Record<string, string>> = {
  device: '设备',
  unknown: '其他设备（默认策略）',
  global: '全局规则',
  profile: '规则方案',
  gateway: '旁路由',
  system: '系统',
}

/** what the check looked at (empty state 「没发现问题」) */
export const CHECKED_TEXT = '已检查：所有启用的设备、旁路由下的其他设备、全局规则、每个规则方案，以及旁路由和 DNS 设置。'

const LAYER_NAME: Readonly<Record<string, string>> = {
  pre: '前置全局规则',
  device: '设备规则',
  node: '节点规则',
  global: '全局规则',
  external: '外部订阅规则',
  profile: '方案规则',
  default: '默认出口',
  final: '兜底',
}

export function severityRank(s: string | undefined): number {
  const i = SEVERITY_ORDER.indexOf(s as FindingSeverity)
  return i < 0 ? SEVERITY_ORDER.length : i
}

/** stable key of a subject: device:3 | unknown | global | profile:5 | gateway | system */
export function scopeKey(s: FindingScope): string {
  return s.id !== undefined && s.id !== null && s.id > 0 ? `${s.type}:${s.id}` : s.type
}

/** chip text: 「设备 · 小米电视」 / 「旁路由」 */
export function scopeLabel(s: FindingScope): string {
  const type = SCOPE_TYPE_LABEL[s.type] ?? s.type
  if (!s.name || s.name === type)
    return type
  return s.type === 'device' || s.type === 'profile' ? `${type} · ${s.name}` : s.name
}

/** danger first, then by subject, then by rule position */
export function sortConfigFindings(list: readonly Finding[]): Finding[] {
  const first = (f: Finding) => f.rules?.[0]?.effective ?? 0
  return [...list].sort((a, b) =>
    severityRank(a.severity) - severityRank(b.severity)
    || scopeKey(a.scope).localeCompare(scopeKey(b.scope))
    || first(a) - first(b)
    || a.id.localeCompare(b.id))
}

export function summarize(list: readonly Pick<Finding, 'severity'>[]): ConfigCheckSummary {
  const s: ConfigCheckSummary = { danger: 0, warn: 0, info: 0 }
  for (const f of list) {
    if (f.severity in s)
      s[f.severity]++
  }
  return s
}

/** 「N 个需要注意」: danger + warn (info never nags) */
export function attentionCount(s: ConfigCheckSummary | null | undefined): number {
  return s ? s.danger + s.warn : 0
}

/** the overview line, or null when nothing needs attention */
export function overviewText(s: ConfigCheckSummary | null | undefined): { title: string, detail: string, tone: 'bad' | 'warn' } | null {
  const n = attentionCount(s)
  if (!s || !n)
    return null
  const parts = [s.danger ? `${s.danger} 个危险` : '', s.warn ? `${s.warn} 个警告` : ''].filter(Boolean)
  return {
    title: `配置体检：${n} 个需要注意`,
    detail: `${parts.join('、')}：可能有流量失败、DNS 泄露或规则跳到别的出口。点开看怎么修`,
    tone: s.danger ? 'bad' : 'warn',
  }
}

export interface FindingFilter {
  /** '' = all */
  category?: FindingCategory | ''
  /** scopeKey, '' = all */
  subject?: string
}

export function filterFindings(list: readonly Finding[], f: FindingFilter): Finding[] {
  return list.filter(x => (!f.category || x.category === f.category) && (!f.subject || scopeKey(x.scope) === f.subject))
}

export interface CountOption<T extends string = string> {
  value: T
  label: string
  count: number
}

/** category chips (only categories present, in fixed order) */
export function categoryOptions(list: readonly Finding[]): CountOption<FindingCategory>[] {
  return CATEGORY_ORDER
    .map(c => ({ value: c, label: CATEGORY_LABEL[c], count: list.filter(f => f.category === c).length }))
    .filter(o => o.count > 0)
}

/** subject chips: worst severity first, then most findings */
export function subjectOptions(list: readonly Finding[]): CountOption[] {
  const m = new Map<string, { o: CountOption, worst: number }>()
  for (const f of list) {
    const key = scopeKey(f.scope)
    const e = m.get(key) ?? { o: { value: key, label: scopeLabel(f.scope), count: 0 }, worst: SEVERITY_ORDER.length }
    e.o.count++
    e.worst = Math.min(e.worst, severityRank(f.severity))
    m.set(key, e)
  }
  return [...m.values()].sort((a, b) => a.worst - b.worst || b.o.count - a.o.count || a.o.label.localeCompare(b.o.label)).map(e => e.o)
}

export function groupBySeverity(list: readonly Finding[]): { severity: FindingSeverity, items: Finding[] }[] {
  const sorted = sortConfigFindings(list)
  return SEVERITY_ORDER
    .map(severity => ({ severity, items: sorted.filter(f => f.severity === severity) }))
    .filter(g => g.items.length > 0)
}

/** 规则走向 subject (`?subject=`) for a finding, null when the graph has no view for it */
export function graphSubject(s: FindingScope): string | null {
  if (s.type === 'unknown')
    return 'unknown'
  if ((s.type === 'device' || s.type === 'profile') && s.id)
    return `${s.type}:${s.id}`
  return null
}

/** 1-based effective position of the first rule (to highlight in 规则走向), null when none */
export function graphRule(f: Pick<Finding, 'rules'>): number | null {
  const n = f.rules?.find(r => r.effective > 0)?.effective
  return n ?? null
}

// ---- 一键开启 ----

export interface SettingConfirm {
  title: string
  content: string
  okText: string
}

export const SETTING_CONFIRM: Readonly<Record<string, SettingConfirm>> = {
  'profile.geoipNoResolve': {
    title: '开启防 DNS 泄露？',
    content: '这个规则方案里的 GEOIP 规则不再让客户端先在本地解析域名，访问记录不会被本地 DNS 看到。开启后，没被前面域名规则认出的国内网站可能走代理（不影响能不能用，只是可能绕远）。订阅用户更新订阅后生效；Quantumult X 要重新下载一次配置。',
    okText: '开启',
  },
  'gateway.dnsIPv4Only': {
    title: '只返回 IPv4 地址？',
    content: '旁路由下的设备查 DNS 时只拿到 IPv4 地址，不会再用 IPv6 绕过旁路由直接上网（那样会暴露真实 IP）。纯 IPv6 的网站会打不开，这类网站很少。保存后马上生效。',
    okText: '开启',
  },
}

/** the confirm text of a setting action (generic text for keys this UI does not know) */
export function settingConfirm(key: string, label?: string): SettingConfirm {
  return SETTING_CONFIRM[key] ?? { title: `${label || '一键开启'}？`, content: '会修改对应的设置并马上应用。', okText: '确定' }
}

/** POST /api/config-check/apply body for a finding's setting action, null when it has none / unknown */
export function applyInput(f: Pick<Finding, 'action' | 'scope'>): ConfigCheckApplyInput | null {
  const a = f.action
  if (!a || a.type !== 'setting')
    return null
  if (a.key === 'gateway.dnsIPv4Only')
    return { action: 'gateway.dnsIPv4Only' }
  if (a.key === 'profile.geoipNoResolve' && f.scope.type === 'profile' && f.scope.id)
    return { action: 'profile.geoipNoResolve', id: f.scope.id }
  return null
}

/** link actions must stay inside the app (a relative path); anything else is ignored */
export function actionLink(f: Pick<Finding, 'action'>): string | null {
  const a = f.action
  return a && a.type === 'link' && /^\/(?!\/)/.test(a.to) ? a.to : null
}

// ---- RuleCheckPanel (device / global / profile pages) ----

/** label of a v0.19 rule ref in the old panel's wording: 「全局规则 #3」 */
export function ruleRefLabel(r: Pick<FindingRuleRef, 'layer' | 'layerIndex' | 'label'>): string {
  if (r.label)
    return r.label
  const name = LAYER_NAME[r.layer] ?? '规则'
  return r.layer === 'default' || r.layer === 'final' ? name : `${name} #${r.layerIndex + 1}`
}

function toCheckRef(r: FindingRuleRef): RuleCheckRef {
  return { effective: Math.max(0, r.effective - 1), layer: r.layer, index: r.layerIndex, label: ruleRefLabel(r), out: '' }
}

/** a ref with nothing to jump to (finding about a setting, not a rule) */
export const NO_RULE: Readonly<RuleCheckRef> = Object.freeze({ effective: -1, layer: '', index: -1, label: '', out: '' })

export function hasRule(r: Pick<RuleCheckRef, 'layer' | 'index'>): boolean {
  // the default / 兜底 row is not a rule the pages can flash
  return r.layer !== '' && r.layer !== 'default' && r.layer !== 'final' && r.index >= 0
}

function isOldShape(x: unknown): x is RuleCheckFinding {
  return !!x && typeof x === 'object' && 'rule' in x && !!(x as { rule: unknown }).rule
}

/**
 * The per-page check endpoints answer old-shape findings ({rule, by, sameOutcome, …}), from v0.19
 * with the additive fields severity / title / detail / fix, and may carry v0.19 findings in the new
 * shape ({scope, rules, …}). Turn every entry into the old shape so the views and the panel keep
 * working: rules[0] is the rule, the other refs are the 「看…」 links. Effective numbers become
 * 0-based like the old refs.
 */
export function normalizeRuleCheck(list: readonly unknown[] | null | undefined): RuleCheckFinding[] {
  const out: RuleCheckFinding[] = []
  for (const x of list ?? []) {
    if (isOldShape(x)) {
      out.push({ ...x, by: x.by ?? [], items: x.items ?? null })
      continue
    }
    if (!x || typeof x !== 'object' || !('kind' in x))
      continue
    const f = x as Partial<Finding> & { kind: string }
    const refs = (f.rules ?? []).map(toCheckRef)
    out.push({
      kind: f.kind,
      rule: refs[0] ?? { ...NO_RULE },
      by: refs.slice(1),
      sameOutcome: f.severity === 'info',
      items: null,
      covered: 0,
      total: 0,
      id: f.id,
      severity: f.severity,
      category: f.category,
      title: f.title,
      detail: f.detail,
      fix: f.fix,
      action: f.action,
    })
  }
  return out
}

/**
 * A per-page check response → the panel list: the old-shape `findings` plus the subject's v0.19
 * `checks` (exits, DNS, 备用节点). Conflict-category checks are the same rule conflicts `findings`
 * already carries, so they are left out.
 */
export function mergeRuleCheck(r: RuleCheckResponse | null | undefined): RuleCheckFinding[] {
  const extra = (r?.checks ?? []).filter(c => c.category !== 'conflict')
  return normalizeRuleCheck([...(r?.findings ?? []), ...extra])
}

/** severity of an old-shape finding: the server's, else warn when the outcome differs */
export function panelSeverity(f: Pick<RuleCheckFinding, 'severity' | 'sameOutcome'>): FindingSeverity {
  return f.severity && SEVERITY_ORDER.includes(f.severity) ? f.severity : f.sameOutcome ? 'info' : 'warn'
}
