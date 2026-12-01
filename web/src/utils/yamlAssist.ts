// v0.16 rules code mode: completion and hover for the YAML editor. Monaco has no YAML language
// service in our trimmed bundle (see src/monaco/rulesAssist.ts), so this module reads the
// cursor's place in the document with a small indentation scanner. It never uses the YAML
// parser, so it keeps working while the document is broken (which is when help matters).
// Pure: tests/yamlAssist.test.ts.

import type { FieldDoc, RuleScope } from './ruleDocs.ts'
import type { CondType } from './ruleTree.ts'
import { fieldDoc, fieldMarkdown, FIELD_DOCS } from './ruleDocs.ts'
import { COND_META, COND_TYPES, GEOIP_LABELS, GEOSITE_LABELS } from './ruleTree.ts'

export interface AssistCtx {
  scope: RuleScope
  nodes: { id: number, name: string }[]
  relays: { id: number, name: string }[]
  ruleSets: string[]
}

export interface YamlCursorCtx {
  /** container path, e.g. ['rules', 0, 'match']; for values it ends with the key */
  path: (string | number)[]
  kind: 'key' | 'value' | 'seq-item'
  /** value / seq-item: the key whose value is being written */
  key?: string
  /** text typed so far (without quotes) */
  prefix: string
  /** 1-based column where `prefix` starts (completion replace range) */
  prefixStart: number
  /** keys already present in the mapping being edited (key context) */
  presentKeys: string[]
  /** inline values of sibling keys in that mapping (e.g. outbound for backups) */
  siblings: Record<string, string>
}

export interface AssistItem {
  label: string
  insertText: string
  snippet: boolean
  detail: string
  documentation: string
  kind: 'property' | 'value' | 'snippet'
  /** ordering inside the list */
  sortText?: string
}

export interface AssistRange { line: number, startCol: number, endCol: number }

interface Frame {
  col: number
  kind: 'map' | 'seq'
  keys: string[]
  lastKey?: string
  idx: number
}

const KEY_RE = /^([\w.]+):(?:\s+|$)(.*)$/
const BOOL_KEYS = new Set(['enabled', 'invert', 'ipIsPrivate', 'sourceIpIsPrivate'])
const RULE_KEY_ORDER = ['note', 'enabled', 'stage', 'match', 'outbound', 'backups'] as const

function isSkippable(l: string): boolean {
  return /^\s*(?:#.*)?$/.test(l) || /^\s*(?:---|\.\.\.)\s*$/.test(l)
}

/** strip a trailing comment (not inside quotes) */
function stripComment(s: string): string {
  let q: string | null = null
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!
    if (q) {
      if (c === q)
        q = null
    }
    else if (c === '"' || c === '\'') {
      q = c
    }
    else if (c === '#' && (i === 0 || /\s/.test(s[i - 1]!))) {
      return s.slice(0, i).trimEnd()
    }
  }
  return s
}

function pathOf(stack: readonly Frame[]): (string | number)[] {
  const out: (string | number)[] = []
  stack.forEach((f, i) => {
    if (f.kind === 'seq')
      out.push(f.idx)
    else if (i < stack.length - 1 && f.lastKey !== undefined)
      out.push(f.lastKey)
  })
  return out
}

function popTo(stack: Frame[], col: number, forKey: boolean) {
  while (stack.length) {
    const top = stack[stack.length - 1]!
    if (top.col > col || (forKey && top.col === col && top.kind === 'seq'))
      stack.pop()
    else break
  }
}

function seqItem(stack: Frame[], col: number) {
  popTo(stack, col, false)
  const top = stack[stack.length - 1]
  if (top && top.kind === 'seq' && top.col === col) {
    top.idx++
    return
  }
  stack.push({ col, kind: 'seq', keys: [], idx: 0 })
}

function mapKey(stack: Frame[], col: number, key: string) {
  popTo(stack, col, true)
  const top = stack[stack.length - 1]
  if (top && top.kind === 'map' && top.col === col) {
    top.keys.push(key)
    top.lastKey = key
    return
  }
  stack.push({ col, kind: 'map', keys: [key], lastKey: key, idx: 0 })
}

/** dashes at the start of `rest` (starting at column `col`, 0-based): their columns and the content column */
function eatDashes(rest: string, col: number): { dashes: number[], col: number, rest: string } {
  const dashes: number[] = []
  let r = rest
  let c = col
  while (/^-(?:\s|$)/.test(r)) {
    dashes.push(c)
    const m = /^-(\s*)/.exec(r)!
    c += 1 + m[1]!.length
    r = r.slice(1 + m[1]!.length)
  }
  return { dashes, col: c, rest: r }
}

/** feed one complete line into the stack */
function feed(stack: Frame[], line: string) {
  if (isSkippable(line))
    return
  const ind = /^ */.exec(line)![0].length
  const d = eatDashes(line.slice(ind), ind)
  for (const c of d.dashes)
    seqItem(stack, c)
  const body = stripComment(d.rest)
  const km = KEY_RE.exec(body)
  if (km) {
    mapKey(stack, d.col, km[1]!)
    return
  }
  // a scalar item / flow value: nothing to record
}

/** keys and inline values of the mapping whose keys sit at column `col`, scanning around the cursor */
function mapSiblings(lines: readonly string[], cursor: number, col: number, upward = true): Record<string, string> {
  const out: Record<string, string> = {}
  const take = (l: string) => {
    const ind = /^ */.exec(l)![0].length
    const d = eatDashes(l.slice(ind), ind)
    if (d.col !== col)
      return
    const km = KEY_RE.exec(stripComment(d.rest))
    if (km)
      out[km[1]!] = km[2]!.trim()
  }
  // upward: until the line that opens this mapping (a dash leading to col) or a dedent
  for (let i = Math.min(cursor, lines.length) - 1; upward && i >= 0; i--) {
    const l = lines[i]!
    if (isSkippable(l))
      continue
    const ind = /^ */.exec(l)![0].length
    const d = eatDashes(l.slice(ind), ind)
    if (d.col < col && !d.dashes.length)
      break
    if (d.col === col) {
      take(l)
      if (d.dashes.length)
        break
    }
    else if (d.col < col) {
      break
    }
  }
  for (let i = cursor + 1; i < lines.length; i++) {
    const l = lines[i]!
    if (isSkippable(l))
      continue
    const ind = /^ */.exec(l)![0].length
    const d = eatDashes(l.slice(ind), ind)
    if (d.dashes.length && d.dashes[0]! < col)
      break
    if (ind < col)
      break
    if (d.col === col)
      take(l)
  }
  return out
}

const unquote = (s: string) => s.replace(/^["']/, '').replace(/["']$/, '')

/**
 * Where the cursor is: the container path, whether a key, a value or a list item is being
 * typed, and the typed prefix. `line` / `col` are 1-based (Monaco positions).
 */
export function yamlCursorContext(text: string, line: number, col: number): YamlCursorCtx {
  const lines = text.split('\n')
  const stack: Frame[] = []
  for (let i = 0; i < line - 1 && i < lines.length; i++)
    feed(stack, lines[i]!)
  const full = lines[line - 1] ?? ''
  const before = full.slice(0, Math.max(0, col - 1))
  const ind = /^ */.exec(before)![0].length
  const d = eatDashes(before.slice(ind), ind)
  for (const c of d.dashes)
    seqItem(stack, c)
  const rest = d.rest
  const restStart = d.col + 1 // 1-based column of `rest`

  const km = /^([\w.]+):(\s*)(.*)$/.exec(rest)
  if (km) {
    const key = km[1]!
    mapKey(stack, d.col, key)
    const path = [...pathOf(stack), key]
    const value = km[3]!
    const valueStart = restStart + key.length + 1 + km[2]!.length
    // flow list on this line: `key: [a, b|`
    const open = value.lastIndexOf('[')
    if (open >= 0 && !value.slice(open).includes(']')) {
      const tail = value.slice(open + 1)
      const lastSep = Math.max(tail.lastIndexOf(','), -1)
      const raw = tail.slice(lastSep + 1)
      const lead = /^\s*["']?/.exec(raw)![0].length
      return { path, kind: 'seq-item', key, prefix: unquote(raw.trim()), prefixStart: valueStart + open + 1 + lastSep + 1 + lead, presentKeys: [], siblings: key === 'backups' ? mapSiblings(lines, line - 1, d.col, !d.dashes.length) : {} }
    }
    const lead = /^["']?/.exec(value)![0].length
    const siblings = mapSiblings(lines, line - 1, d.col, !d.dashes.length)
    return { path, kind: 'value', key, prefix: unquote(stripComment(value).trim()), prefixStart: valueStart + lead, presentKeys: [], siblings }
  }

  // a key (or a bare list item) is being typed at column d.col
  popTo(stack, d.col, true)
  const top = stack[stack.length - 1]
  let path: (string | number)[]
  if (top && top.kind === 'map' && top.col === d.col)
    path = pathOf(stack.slice(0, -1).concat([{ ...top, lastKey: undefined }]))
  else
    path = [...pathOf(stack), ...(top && top.kind === 'map' && top.lastKey !== undefined ? [top.lastKey] : [])]
  if (top && top.kind === 'seq' && top.col < d.col && !d.dashes.length) {
    // continuing an item's mapping on a new line ("- a: 1\n  |")
    path = pathOf(stack)
  }
  const prefix = rest.trim()
  const siblings = mapSiblings(lines, line - 1, d.col, !d.dashes.length)
  // `- |` under a list of scalars (backups, domainSuffix …)
  const parentKey = path.length && d.dashes.length ? path[path.length - 2] : undefined
  if (d.dashes.length && typeof parentKey === 'string' && isScalarListKey(parentKey) && /^[^:]*$/.test(prefix)) {
    const itemPath = path.slice(0, -1)
    return { path: itemPath, kind: 'seq-item', key: parentKey, prefix: unquote(prefix), prefixStart: restStart, presentKeys: [], siblings: mapSiblings(lines, line - 1, (stack.find(f => f.kind === 'map' && f.lastKey === parentKey)?.col ?? -1)) }
  }
  return { path, kind: 'key', prefix, prefixStart: restStart, presentKeys: Object.keys(siblings), siblings }
}

function isScalarListKey(k: string): boolean {
  if (k === 'backups')
    return true
  const meta = COND_META[k as CondType]
  return !!meta && (meta.value === 'strings' || meta.value === 'ints')
}

type Container = 'root' | 'rules' | 'rule' | 'match' | 'logical' | 'other'

function containerOf(path: readonly (string | number)[]): Container {
  if (!path.length)
    return 'root'
  const last = path[path.length - 1]
  if ((path.length === 2 && path[0] === 'rules' && typeof last === 'number') || (path.length === 1 && typeof last === 'number'))
    return 'rule'
  if (last === 'match')
    return 'match'
  if (typeof last === 'number' && path[path.length - 2] === 'rules' && path[path.length - 3] === 'logical')
    return 'match'
  if (last === 'logical')
    return 'logical'
  // at the dash column of the rule list: a new `- ` item
  if (path.length === 1 && last === 'rules')
    return 'rules'
  return 'other'
}

/** doc key of a field in a container ('mode' in logical → 'logical.mode') */
function docKeyFor(container: Container, key: string): string {
  if (container === 'logical' && (key === 'mode' || key === 'rules'))
    return `logical.${key}`
  return key
}

function md(d: FieldDoc | undefined): string {
  return d ? fieldMarkdown(d, 'yaml') : ''
}

function condSnippet(t: CondType): string {
  const meta = COND_META[t]
  switch (meta.value) {
    case 'bool': return `${t}: true`
    case 'string': return `${t}: \${1|${meta.options!.map(o => o.value).join(',')}|}`
    case 'int': return `${t}: \${1|4,6|}`
    default:
      if (t === 'portRange' || t === 'sourcePortRange')
        return `${t}: ["\${1:${meta.placeholder}}"]`
      return `${t}: [\$1]`
  }
}

const RULE_SNIPPET = 'match:\n  ${1:domainSuffix}: [$2]\noutbound: ${3:direct}'

function keyItems(container: Container, ctx: YamlCursorCtx, a: AssistCtx): AssistItem[] {
  const present = new Set(ctx.presentKeys)
  const out: AssistItem[] = []
  const prop = (key: string, insertText: string, snippet: boolean, sort: string) => {
    const d = fieldDoc(docKeyFor(container, key))
    out.push({ label: key, insertText, snippet, detail: d ? `${d.title} · ${d.summary}` : '', documentation: md(d), kind: 'property', sortText: sort })
  }
  switch (container) {
    case 'root':
      if (!present.has('rules'))
        out.push({ label: 'rules', insertText: `rules:\n  - ${RULE_SNIPPET.replace(/\n/g, '\n    ')}`, snippet: true, detail: '规则列表（新建文档）', documentation: md(fieldDoc('rules')), kind: 'snippet', sortText: '0' })
      break
    case 'rules':
      out.push({ label: '- 新规则', insertText: `- ${RULE_SNIPPET.replace(/\n/g, '\n  ')}`, snippet: true, detail: '在列表里加一条规则', documentation: '一条完整的规则：满足 match 时按 outbound 走', kind: 'snippet', sortText: '0' })
      break
    case 'rule':
      RULE_KEY_ORDER.forEach((k, i) => {
        if (present.has(k) || (k === 'stage' && a.scope !== 'global'))
          return
        if (k === 'match')
          prop(k, 'match:\n  ${1:domainSuffix}: [$2]', true, `1${i}`)
        else if (k === 'outbound')
          prop(k, 'outbound: ', false, `1${i}`)
        else if (k === 'enabled')
          prop(k, 'enabled: false', false, `1${i}`)
        else if (k === 'stage')
          prop(k, 'stage: pre', false, `1${i}`)
        else if (k === 'backups')
          prop(k, 'backups: [$1]', true, `1${i}`)
        else
          prop(k, `${k}: $1`, true, `1${i}`)
      })
      if (!present.size)
        out.push({ label: '新规则', insertText: RULE_SNIPPET, snippet: true, detail: 'match + outbound', documentation: '一条完整的规则：满足 match 时按 outbound 走', kind: 'snippet', sortText: '00' })
      break
    case 'match': {
      const hasLogical = present.has('logical')
      COND_TYPES.forEach((t, i) => {
        if (!present.has(t) && !hasLogical)
          prop(t, condSnippet(t), true, `2${String(i).padStart(2, '0')}`)
      })
      if (!present.has('invert'))
        prop('invert', 'invert: true', false, '30')
      if (!present.has('logical') && ![...present].some(k => k !== 'invert'))
        prop('logical', 'logical:\n  mode: ${1|and,or|}\n  rules:\n    - $2', true, '31')
      break
    }
    case 'logical':
      if (!present.has('mode'))
        prop('mode', 'mode: ${1|and,or|}', true, '0')
      if (!present.has('rules'))
        prop('rules', 'rules:\n  - $1', true, '1')
      break
  }
  return out
}

function refItems(a: AssistCtx, exclude: ReadonlySet<string>): AssistItem[] {
  return [
    ...a.nodes.filter(n => !exclude.has(`node:${n.id}`)).map(n => ({ label: `node:${n.id}`, insertText: `node:${n.id}`, snippet: false, detail: `节点：${n.name}`, documentation: `走节点「${n.name}」`, kind: 'value' as const, sortText: `5${String(n.id).padStart(6, '0')}` })),
    ...a.relays.filter(r => !exclude.has(`relay:${r.id}`)).map(r => ({ label: `relay:${r.id}`, insertText: `relay:${r.id}`, snippet: false, detail: `中转机：${r.name}`, documentation: `从中转机「${r.name}」直接出网`, kind: 'value' as const, sortText: `6${String(r.id).padStart(6, '0')}` })),
  ]
}

function valueList(key: string, a: AssistCtx, siblings: Record<string, string>): { value: string, label: string }[] | AssistItem[] {
  if (key === 'outbound') {
    const out: AssistItem[] = [
      { label: 'direct', insertText: 'direct', snippet: false, detail: '直连（不走代理）', documentation: '', kind: 'value', sortText: '0' },
      { label: 'block', insertText: 'block', snippet: false, detail: '拦截（立即断开）', documentation: '', kind: 'value', sortText: '1' },
      { label: 'drop', insertText: 'drop', snippet: false, detail: '静默拦截（对方等到超时）', documentation: '', kind: 'value', sortText: '2' },
      ...refItems(a, new Set()),
    ]
    return out
  }
  if (key === 'backups') {
    const primary = (siblings.outbound ?? '').replace(/\s*#.*$/, '').trim()
    return refItems(a, new Set([primary]))
  }
  if (BOOL_KEYS.has(key))
    return [{ value: 'true', label: key === 'enabled' ? '启用' : '是' }, { value: 'false', label: key === 'enabled' ? '停用' : '否' }]
  if (key === 'stage')
    return a.scope === 'global' ? [{ value: 'pre', label: '前置：比设备自己的规则先检查' }] : []
  if (key === 'mode')
    return [{ value: 'and', label: '并且：每一组都要满足' }, { value: 'or', label: '或者：满足任意一组就算' }]
  if (key === 'geosite')
    return Object.entries(GEOSITE_LABELS).map(([value, label]) => ({ value, label }))
  if (key === 'geoip')
    return Object.entries(GEOIP_LABELS).map(([value, label]) => ({ value, label }))
  if (key === 'ruleSet')
    return a.ruleSets.map(value => ({ value, label: '我的规则集' }))
  const meta = COND_META[key as CondType]
  if (meta?.options)
    return meta.options.map(o => ({ value: o.value, label: o.label }))
  return []
}

function toItems(list: ReturnType<typeof valueList>, wrap: (v: string) => string): AssistItem[] {
  return list.map((x, i) => ('insertText' in x
    ? { ...x, insertText: wrap(x.insertText) }
    : { label: x.value, insertText: wrap(x.value), snippet: false, detail: x.label, documentation: '', kind: 'value' as const, sortText: String(i).padStart(3, '0') }))
}

/** completion items at a position (1-based line / col) */
export function yamlCompletions(text: string, line: number, col: number, a: AssistCtx): AssistItem[] {
  const ctx = yamlCursorContext(text, line, col)
  if (ctx.kind === 'key') {
    if (!text.trim() || (ctx.path.length === 0 && !ctx.presentKeys.length))
      return keyItems('root', ctx, a)
    return keyItems(containerOf(ctx.path), ctx, a)
  }
  const key = ctx.key!
  if (ctx.kind === 'seq-item')
    return toItems(valueList(key, a, ctx.siblings), v => v)
  // value position of a list key: offer `[value]`
  const listKey = isScalarListKey(key)
  return toItems(valueList(key, a, ctx.siblings), v => (listKey ? `[${v}]` : v))
}

const TOKEN_RE = /[\w.:\-!@/^\\$*+?()|{}]/

function refName(v: string, a: AssistCtx): string | null {
  const m = /^(node|relay):(\d+)$/.exec(v)
  if (!m)
    return null
  const id = Number(m[2])
  if (m[1] === 'node') {
    const n = a.nodes.find(x => x.id === id)
    return n ? `节点：${n.name}` : `不存在的节点（#${id}）`
  }
  const r = a.relays.find(x => x.id === id)
  return r ? `中转机：${r.name}` : `不存在的中转机（#${id}）`
}

/** hover markdown for the key or value under the cursor */
export function yamlHover(text: string, line: number, col: number, a: AssistCtx): { markdown: string, range: AssistRange } | null {
  const l = (text.split('\n')[line - 1] ?? '')
  const i = col - 1
  if (i < 0 || i > l.length)
    return null
  let s = i
  let e = i
  while (s > 0 && TOKEN_RE.test(l[s - 1]!))
    s--
  while (e < l.length && TOKEN_RE.test(l[e]!))
    e++
  if (s === e)
    return null
  let word = l.slice(s, e)
  const range: AssistRange = { line, startCol: s + 1, endCol: e + 1 }
  // a key: `word:` followed by space / end
  const keyM = /^([\w.]+):$/.exec(word) ?? (l[e] === ':' ? /^([\w.]+)$/.exec(word) : null)
  const before = l.slice(0, s)
  if (keyM && /^\s*(?:-\s+)*$/.test(before)) {
    const key = keyM[1]!
    const ctx = yamlCursorContext(text, line, s + 1)
    const d = fieldDoc(docKeyFor(containerOf(ctx.path), key))
    if (!d)
      return { markdown: `不认识的字段 \`${key}\`：${FIELD_DOCS.some(x => x.key.toLowerCase() === key.toLowerCase()) ? '注意大小写' : '保存时会被忽略（match 里会报错）'}`, range: { line, startCol: s + 1, endCol: s + 1 + key.length } }
    return { markdown: md(d), range: { line, startCol: s + 1, endCol: s + 1 + key.length } }
  }
  word = word.replace(/[,\]]+$/, '')
  const ref = refName(word, a)
  if (ref)
    return { markdown: ref, range }
  const ctx = yamlCursorContext(text, line, s + 1)
  const key = ctx.kind === 'key' ? undefined : ctx.key
  if (!key)
    return null
  const list = valueList(key, a, {})
  for (const x of list) {
    const v = 'insertText' in x ? x.insertText : x.value
    if (v === word)
      return { markdown: `\`${word}\`：${'insertText' in x ? x.detail : x.label}`, range }
  }
  if (key === 'geosite')
    return { markdown: `网站分类 \`${word}\`：${word} 类网站（社区维护的 geosite 分类）`, range }
  if (key === 'geoip')
    return { markdown: `\`${word}\`：${word.toUpperCase()} 地区 IP`, range }
  return null
}
