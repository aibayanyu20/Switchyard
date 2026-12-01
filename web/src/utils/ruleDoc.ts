// v0.16 rules code mode: the rule list as a YAML or JSON document. Serializers (with
// generated comments for YAML), the line-aware parser and the server-problem mapping.
// The only module that imports the `yaml` package; it is loaded lazily (code mode only).
// Pure (no Vue / monaco): tests/ruleDoc.test.ts.

import type { Pair, YAMLMap, YAMLSeq } from 'yaml'
import type { Rule, RuleMatch } from '../api/types.ts'
import type { CodeLang, RuleScope } from './ruleDocs.ts'
import { Document, isMap, isPair, isScalar, isSeq, LineCounter, parseDocument } from 'yaml'
import { validateRulesValue } from './layers.ts'
import { docHeader } from './ruleDocs.ts'
import { COND_TYPES, matchToTree, treeToMatch } from './ruleTree.ts'
import { describeRule } from './rules.ts'

export type { CodeLang, RuleScope } from './ruleDocs.ts'

// ---------------------------------------------------------------------------
// Plain values (key order, omitted defaults)
// ---------------------------------------------------------------------------

/** match with keys in catalog order (conditions, invert, logical) and empty values dropped */
export function plainMatch(m: RuleMatch): Record<string, unknown> {
  const rec = m as Record<string, unknown>
  const out: Record<string, unknown> = {}
  for (const k of COND_TYPES) {
    const v = rec[k]
    if (v === undefined || v === null || v === '' || v === false || v === 0 || (Array.isArray(v) && !v.length))
      continue
    out[k] = Array.isArray(v) ? [...v] : v
  }
  if (m.invert)
    out.invert = true
  if (m.logical)
    out.logical = { mode: m.logical.mode, rules: (m.logical.rules ?? []).map(plainMatch) }
  return out
}

/** one rule as written in the document: note, enabled, stage, match, outbound, backups (defaults omitted) */
export function plainRule(r: Rule, scope: RuleScope): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  if (r.note?.trim())
    out.note = r.note.trim()
  if (r.enabled === false)
    out.enabled = false
  if (scope === 'global' && r.stage === 'pre')
    out.stage = 'pre'
  out.match = plainMatch(r.match ?? {})
  out.outbound = r.outbound
  if (r.backups?.length)
    out.backups = [...r.backups]
  return out
}

/**
 * What a rule list reads back as after a document round trip: ids 0, trimmed notes, the
 * canonical match (treeToMatch), stage only for global 前置 rules, backups only when set.
 */
export function normalizeRules(rules: readonly Rule[], scope: RuleScope): Rule[] {
  return rules.map((r) => {
    const m = treeToMatch(matchToTree(r.match)).match ?? r.match
    return {
      id: 0,
      enabled: r.enabled !== false,
      match: m,
      outbound: r.outbound,
      ...(r.backups?.length ? { backups: [...r.backups] } : {}),
      note: (r.note ?? '').trim(),
      ...(scope === 'global' && r.stage === 'pre' ? { stage: 'pre' as const } : {}),
    }
  })
}

// ---------------------------------------------------------------------------
// Serializers
// ---------------------------------------------------------------------------

export interface SerializeOptions {
  scope: RuleScope
  /** device / node name for the header */
  label?: string
  /** device: the default outbound in words, e.g. "香港01（备用：日本02）" */
  defaultLine?: string
  /**
   * name of a node:/relay: ref for the trailing comments; undefined = unknown ref
   * (「不存在的节点」). Omit the option to write no ref comments.
   */
  refName?: (ref: string) => string | undefined
  /** rule-set label for the rule sentence */
  setLabel?: (name: string) => string
  /** header comment lines (default true) */
  header?: boolean
}

const STAGE_PRE_TITLE = ' ── 前置规则（比设备自己的规则先检查）──'
const STAGE_POST_TITLE = ' ── 后置规则（设备规则都没命中时才检查）──'
const FLOW_MAX_ITEMS = 8
const FLOW_MAX_CHARS = 100

function refComment(ref: string, name: (ref: string) => string | undefined): string | null {
  if (!/^(?:node|relay):\d+$/.test(ref))
    return null
  const n = name(ref)
  if (n !== undefined)
    return n
  return ref.startsWith('node:') ? '不存在的节点' : '不存在的中转机'
}

/** scalar lists in flow style when short; port ranges double-quoted; nested maps block style */
function styleNode(node: unknown, key?: string) {
  if (isSeq(node)) {
    const scalars = node.items.every(it => isScalar(it))
    if (scalars) {
      if (key === 'portRange' || key === 'sourcePortRange') {
        for (const it of node.items) {
          if (isScalar(it))
            it.type = 'QUOTE_DOUBLE'
        }
      }
      const len = node.items.reduce<number>((n, it) => n + String((it as { value: unknown }).value).length + 2, (key?.length ?? 0) + 4)
      node.flow = node.items.length > 0 && node.items.length <= FLOW_MAX_ITEMS && len <= FLOW_MAX_CHARS
    }
    else {
      node.flow = false
      for (const it of node.items)
        styleNode(it)
    }
    return
  }
  if (isMap(node)) {
    node.flow = false
    for (const p of node.items)
      styleNode(p.value, isScalar(p.key) ? String(p.key.value) : undefined)
  }
}

interface ItemCtx {
  doc: Document
  opts: SerializeOptions
}

function ruleNode(r: Rule, number: number, ctx: ItemCtx): YAMLMap {
  const { doc, opts } = ctx
  const node = doc.createNode(plainRule(r, opts.scope)) as YAMLMap
  styleNode(node)
  const label = (ref: string) => (opts.refName ? (opts.refName(ref) ?? ref) : ref)
  const sentence = describeRule({ match: r.match, outbound: r.outbound, backups: r.backups }, label, opts.setLabel)
  node.commentBefore = ` ${number > 0 ? `${number}. ` : ''}${sentence}${r.enabled === false ? '（已停用）' : ''}`
  if (opts.refName) {
    const ob = node.get('outbound', true)
    const c = isScalar(ob) ? refComment(String(ob.value), opts.refName) : null
    if (c && isScalar(ob))
      ob.comment = ` ${c}`
    const bk = node.get('backups', true)
    if (isSeq(bk)) {
      const names = bk.items.map(it => (isScalar(it) ? refComment(String(it.value), opts.refName!) : null)).filter(Boolean)
      if (names.length && bk.flow)
        bk.comment = ` ${names.join('、')}`
      else if (!bk.flow) {
        for (const it of bk.items) {
          const n = isScalar(it) ? refComment(String(it.value), opts.refName) : null
          if (n && isScalar(it))
            it.comment = ` ${n}`
        }
      }
    }
  }
  return node
}

/** rules in document order with their per-stage number (global: 前置 first, numbered within the stage) */
function ordered(rules: readonly Rule[], scope: RuleScope): { rule: Rule, number: number, stageStart: 'pre' | 'post' | null }[] {
  if (scope !== 'global')
    return rules.map((rule, i) => ({ rule, number: i + 1, stageStart: null }))
  const pre = rules.filter(r => r.stage === 'pre')
  const post = rules.filter(r => r.stage !== 'pre')
  return [
    ...pre.map((rule, i) => ({ rule, number: i + 1, stageStart: i === 0 ? 'pre' as const : null })),
    ...post.map((rule, i) => ({ rule, number: i + 1, stageStart: i === 0 ? 'post' as const : null })),
  ]
}

function buildSeq(rules: readonly Rule[], doc: Document, opts: SerializeOptions): YAMLSeq {
  const seq = doc.createNode([]) as YAMLSeq
  seq.flow = false
  ordered(rules, opts.scope).forEach((o, i) => {
    const node = ruleNode(o.rule, o.number, { doc, opts })
    if (o.stageStart)
      node.commentBefore = `${o.stageStart === 'pre' ? STAGE_PRE_TITLE : STAGE_POST_TITLE}\n${node.commentBefore}`
    if (i > 0)
      node.spaceBefore = true
    seq.items.push(node)
  })
  // `rules: []` rather than a dangling block
  seq.flow = seq.items.length === 0
  return seq
}

const TO_STRING = { indent: 2, lineWidth: 0, flowCollectionPadding: false } as const

/** the whole document as YAML with generated comments (header, one sentence per rule, ref names) */
export function rulesToYaml(rules: readonly Rule[], opts: SerializeOptions): string {
  const doc = new Document(null, { version: '1.2' })
  const root = doc.createNode({}) as YAMLMap
  root.set('rules', buildSeq(rules, doc, opts))
  doc.contents = root
  if (opts.header !== false)
    doc.commentBefore = docHeader(opts.scope, opts.label, opts.defaultLine ?? '').map(l => ` ${l}`).join('\n')
  return doc.toString(TO_STRING)
}

/**
 * Just the "- …" items (indented under `rules:` by 2), for inserting into an existing
 * document and for the examples panel. Numbering starts at `start` (0 = no numbers: the
 * comments of the rules around an insertion are not renumbered).
 */
export function ruleItemsYaml(rules: readonly Rule[], opts: SerializeOptions, start = 1): string {
  const doc = new Document(null, { version: '1.2' })
  const seq = doc.createNode([]) as YAMLSeq
  rules.forEach((r, i) => {
    const node = ruleNode(r, start > 0 ? start + i : 0, { doc, opts })
    if (i > 0)
      node.spaceBefore = true
    seq.items.push(node)
  })
  doc.contents = seq
  return doc.toString(TO_STRING).replace(/\n$/, '').split('\n').map(l => (l ? `  ${l}` : l)).join('\n')
}

/** `{ "rules": [...] }` with the same field omission rules (no comments in JSON) */
export function rulesToJsonDoc(rules: readonly Rule[], scope: RuleScope): string {
  const list = ordered(rules, scope).map(o => plainRule(o.rule, scope))
  return `${JSON.stringify({ rules: list }, null, 2)}\n`
}

/** rule objects as JSON (examples panel), each item indented like inside `"rules": [ … ]` */
export function ruleItemsJson(rules: readonly Rule[], scope: RuleScope): string {
  return rules.map(r => JSON.stringify(plainRule(r, scope), null, 2)).join(',\n')
}

/** serialize in either language */
export function serializeRules(rules: readonly Rule[], lang: CodeLang, opts: SerializeOptions): string {
  return lang === 'yaml' ? rulesToYaml(rules, opts) : rulesToJsonDoc(rules, opts.scope)
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

export interface DocProblem {
  severity: 'error' | 'warning'
  /** Chinese, without the location prefix */
  message: string
  /** e.g. ['rules', 2, 'match', 'port', 0] */
  path: (string | number)[]
  /** 0-based index into rules[] (document order), null = document-level */
  ruleIndex: number | null
  /** 1-based */
  line: number
  col: number
  endLine: number
  endCol: number
}

export interface DocParse {
  /** null when there is any error */
  rules: Rule[] | null
  problems: DocProblem[]
}

export interface DocContext {
  scope: RuleScope
  /** undefined = not loaded, existence checks skipped */
  nodeIds?: ReadonlySet<number>
  relayIds?: ReadonlySet<number>
  ruleSetNames?: readonly string[]
  gateway?: boolean
  proxy?: boolean
}

/** at most this many problems are listed (plus 「还有 N 个问题」) */
export const MAX_LISTED_PROBLEMS = 50

const YAML_CODE_MSG: Readonly<Record<string, string>> = {
  BAD_INDENT: '缩进不对（要用空格对齐上一级）',
  BAD_INDENT_SEQ: '缩进不对（要用空格对齐上一级）',
  BAD_SEQ_ITEM: '缩进不对（要用空格对齐上一级）',
  TAB_AS_INDENT: '不能用 Tab 缩进，请用空格',
  DUPLICATE_KEY: '同一层里字段重复了',
  MISSING_CHAR: '少了符号（如 ] 或 引号）',
  BLOCK_AS_IMPLICIT_KEY: '冒号后面要有空格，或这一行格式不对',
  MULTILINE_IMPLICIT_KEY: '冒号后面要有空格，或这一行格式不对',
  UNEXPECTED_TOKEN: '这里不应该出现这个符号',
}

function lineLengths(text: string): number[] {
  return text.split('\n').map(l => l.length)
}

function clampRange(lines: number[], line: number, col: number, endLine: number, endCol: number) {
  const n = Math.max(1, lines.length)
  const l = Math.min(Math.max(1, line), n)
  const len = lines[l - 1] ?? 0
  const c = Math.min(Math.max(1, col), len + 1)
  let el = Math.min(Math.max(l, endLine), n)
  let ec = endCol
  // multi-line nodes (a whole rule) are marked on their first line only
  if (el !== l) {
    el = l
    ec = len + 1
  }
  if (ec <= c)
    ec = c + 1
  return { line: l, col: c, endLine: el, endCol: ec }
}

/** V8 / Firefox JSON.parse messages → position */
function jsonErrorPos(msg: string, text: string): { offset?: number, line?: number, col?: number } {
  const lc = /line (\d+) column (\d+)/.exec(msg)
  if (lc)
    return { line: Number(lc[1]), col: Number(lc[2]) }
  const pos = /position (\d+)/.exec(msg)
  if (pos)
    return { offset: Number(pos[1]) }
  if (/end of (?:JSON )?(?:input|data)/i.test(msg))
    return { offset: text.length }
  // V8 without a position: Unexpected token ']', ..."rect"},\n  ]\n}" is not valid JSON
  const tok = /Unexpected token '(.+?)', (?:\.\.\.)?"([\s\S]*?)"(?:\.\.\.)? is not valid JSON/.exec(msg)
  if (tok) {
    const at = text.indexOf(tok[2]!)
    const inner = tok[2]!.indexOf(tok[1]!)
    if (at >= 0 && inner >= 0)
      return { offset: at + inner }
  }
  return {}
}

/**
 * Position of a JSON syntax error when JSON.parse gives none (Safari / JavaScriptCore:
 * "JSON Parse error: Expected '}'"). JSON is YAML 1.2 flow syntax, so the yaml parser
 * finds most breaks (missing comma, unclosed bracket or quote); the trailing comma it
 * accepts is looked for directly.
 */
function jsonFallbackPos(text: string): { offset?: number } {
  const doc = parseDocument(text, { version: '1.2', prettyErrors: false })
  const e = doc.errors[0]
  if (e)
    return { offset: Math.min(e.pos[0], text.length) }
  const trailing = /,(\s*)[}\]]/.exec(text)
  if (trailing)
    return { offset: trailing.index }
  return {}
}

function jsonErrorText(msg: string): string {
  const m = msg.replace(/\s*\(line \d+ column \d+\)/, '').replace(/\s*(?:in JSON )?at position \d+.*$/, '').replace(/^JSON\.parse:\s*/, '').replace(/^JSON Parse error:\s*/i, '')
  if (/end of (?:JSON )?(?:input|data)|Unexpected EOF/i.test(m))
    return '内容不完整：少了 ] 或 }'
  if (/double-quoted property name|property name/i.test(m))
    return '字段名要用双引号括起来，或者最后多了一个逗号'
  if (/Expected ',' or '}'|Expected ',' or ']'|expected ',' or|^Expected '[}\]]'/i.test(m))
    return '少了逗号，或者括号没配对'
  if (/Unexpected identifier|Unrecognized token/i.test(m))
    return '这里不应该出现这个符号（字段名和文字要用双引号，JSON 不支持注释和单引号）'
  if (/Bad control character|Unterminated string|unterminated string/i.test(m))
    return '引号没配对'
  if (/Unexpected non-whitespace|unexpected non-whitespace/i.test(m))
    return '结尾多了内容'
  if (/Unexpected token|unexpected character/i.test(m))
    return '这里不应该出现这个符号（JSON 不支持注释和单引号）'
  return m.split('\n')[0] ?? m
}

interface Located { start: number, end: number }

/** node / key range of a path in a parsed document; walks up to the nearest existing ancestor */
function locate(doc: ReturnType<typeof parseDocument>, path: readonly (string | number)[], onKey: boolean): Located | null {
  for (let n = path.length; n >= 0; n--) {
    const sub = path.slice(0, n)
    if (onKey && n === path.length && n > 0) {
      const parent = sub.length > 1 ? doc.getIn(sub.slice(0, -1), true) : doc.contents
      const key = sub[sub.length - 1]
      if (isMap(parent)) {
        const pair = parent.items.find((p: Pair) => isScalar(p.key) && String(p.key.value) === String(key))
        if (pair && isScalar(pair.key) && pair.key.range)
          return { start: pair.key.range[0], end: pair.key.range[1] }
      }
    }
    const node = sub.length ? doc.getIn(sub, true) : doc.contents
    if (node && typeof node === 'object' && 'range' in node && Array.isArray((node as { range?: unknown }).range)) {
      const r = (node as { range: [number, number, number] }).range
      if (!sub.length || !isPair(node))
        return { start: r[0], end: r[1] }
    }
  }
  return null
}

function sortProblems(ps: DocProblem[]): DocProblem[] {
  return ps.sort((a, b) => (a.severity === b.severity ? 0 : a.severity === 'error' ? -1 : 1) || a.line - b.line || a.col - b.col)
}

/**
 * Parse a code-mode document (YAML or JSON). Syntax errors come with their line; semantic
 * problems (validateRulesValue) are located on the node they are about.
 */
export function parseRulesDoc(text: string, lang: CodeLang, ctx: DocContext): DocParse {
  const lines = lineLengths(text)
  if (!text.trim())
    return { rules: [], problems: [] }
  const problems: DocProblem[] = []
  const lc = new LineCounter()
  const at = (start: number, end: number) => {
    const a = lc.linePos(start)
    const b = lc.linePos(Math.max(start, end))
    return clampRange(lines, a.line, a.col, b.line, b.col)
  }
  let value: unknown

  if (lang === 'json') {
    try {
      value = JSON.parse(text)
    }
    catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      let p = jsonErrorPos(msg, text)
      if (p.offset === undefined && p.line === undefined)
        p = jsonFallbackPos(text)
      let line = p.line ?? 1
      let col = p.col ?? 1
      if (p.offset !== undefined) {
        const before = text.slice(0, p.offset).split('\n')
        line = before.length
        col = before[before.length - 1]!.length + 1
      }
      problems.push({ severity: 'error', message: `JSON 格式错误：${jsonErrorText(msg)}`, path: [], ruleIndex: null, ...clampRange(lines, line, col, line, col + 1) })
      return { rules: null, problems }
    }
  }

  const doc = parseDocument(text, { lineCounter: lc, uniqueKeys: lang === 'yaml', version: '1.2', prettyErrors: false })
  if (lang === 'yaml') {
    for (const e of doc.errors) {
      const msg = YAML_CODE_MSG[e.code] ?? `YAML 格式错误：${e.message.split('\n')[0]}`
      problems.push({ severity: 'error', message: msg, path: [], ruleIndex: null, ...at(e.pos[0], e.pos[1]) })
    }
    for (const w of doc.warnings)
      problems.push({ severity: 'warning', message: `YAML 提示：${w.message.split('\n')[0]}`, path: [], ruleIndex: null, ...at(w.pos[0], w.pos[1]) })
    if (problems.some(p => p.severity === 'error'))
      return { rules: null, problems: sortProblems(dedupeByLine(problems)) }
    try {
      value = doc.toJS({ maxAliasCount: 100 })
    }
    catch (e) {
      problems.push({ severity: 'error', message: `YAML 格式错误：${e instanceof Error ? e.message : String(e)}`, path: [], ruleIndex: null, ...clampRange(lines, 1, 1, 1, 2) })
      return { rules: null, problems }
    }
  }

  const r = validateRulesValue(value, {
    scope: ctx.scope,
    nodeIds: ctx.nodeIds,
    relayIds: ctx.relayIds,
    ruleSets: ctx.ruleSetNames,
    gateway: ctx.gateway,
    proxy: ctx.proxy,
  })
  for (const p of r.problems) {
    const loc = doc.errors.length ? null : locate(doc, p.path, !!p.onKey)
    const pos = loc ? at(loc.start, loc.end) : clampRange(lines, 1, 1, 1, 2)
    problems.push({ severity: p.severity, message: p.message, path: p.path, ruleIndex: p.ruleIndex, ...pos })
  }
  return { rules: r.rules, problems: sortProblems(problems) }
}

/** YAML often reports several errors for one broken line: keep the first per line */
function dedupeByLine(ps: DocProblem[]): DocProblem[] {
  const seen = new Set<number>()
  return ps.filter((p) => {
    if (p.severity !== 'error')
      return true
    if (seen.has(p.line))
      return false
    seen.add(p.line)
    return true
  })
}

/** "第 12 行 · 第 3 条规则：端口要在 1–65535 之间" (no rule part when ruleIndex is null) */
export function formatProblem(p: Pick<DocProblem, 'line' | 'ruleIndex' | 'message'>): string {
  return `第 ${p.line} 行${p.ruleIndex === null ? '' : ` · 第 ${p.ruleIndex + 1} 条规则`}：${p.message}`
}


// Server problems: the mapping lives in ruleItems.ts (no yaml needed in the visual mode)
export type { MappedServerProblem } from './ruleItems.ts'
export { mapServerProblem, serverProblemRuleIndex } from './ruleItems.ts'

/** line of the n-th rule item in a document (1-based), for server problem markers; null when not found */
export function ruleLine(text: string, lang: CodeLang, index: number): number | null {
  const lc = new LineCounter()
  const doc = parseDocument(text, { lineCounter: lc, uniqueKeys: false, version: '1.2', prettyErrors: false })
  if (doc.errors.length)
    return null
  const root = doc.contents
  const seq = isMap(root) ? root.get('rules', true) : root
  if (!isSeq(seq))
    return null
  const item = seq.items[index] as { range?: [number, number, number] } | undefined
  void lang
  return item?.range ? lc.linePos(item.range[0]).line : null
}

// ---------------------------------------------------------------------------
// Inserting rules (examples panel 「插入」)
// ---------------------------------------------------------------------------

/** 0-based index of the rule item that contains this line (1-based), -1 when above the first rule; null when the text does not parse */
export function ruleIndexAtLine(text: string, line: number): number | null {
  const lc = new LineCounter()
  const doc = parseDocument(text, { lineCounter: lc, uniqueKeys: false, version: '1.2', prettyErrors: false })
  if (doc.errors.length)
    return null
  const root = doc.contents
  const seq = isMap(root) ? root.get('rules', true) : root
  if (!isSeq(seq))
    return -1
  let idx = -1
  seq.items.forEach((it, i) => {
    const r = (it as { range?: [number, number, number] }).range
    if (r && lc.linePos(r[0]).line <= line)
      idx = i
  })
  return idx
}

export interface Inserted {
  text: string
  /** 1-based inclusive line range of the inserted rules */
  startLine: number
  endLine: number
}

const COMMENT_OR_BLANK = /^\s*(?:#.*)?$/

/**
 * YAML text insertion that keeps the user's comments: the serialized items go right after the
 * rule item that contains `cursorLine` (or right after `rules:` when the cursor is above the
 * first rule). null when there is no block `rules:` line (the caller falls back to
 * parse → insert → re-serialize).
 */
export function insertYamlText(text: string, rules: readonly Rule[], cursorLine: number, opts: SerializeOptions): Inserted | null {
  const lines = text.split('\n')
  // `rules: []` (an empty list, as generated for no rules) becomes a block `rules:` so the
  // insert keeps the header comments instead of falling back to a full re-serialize
  const head = lines.findIndex(l => /^rules:\s*(?:\[\s*\])?\s*(?:#.*)?$/.test(l))
  if (head < 0)
    return null
  lines[head] = lines[head]!.replace(/^rules:\s*\[\s*\]/, 'rules:')
  // the rules sequence: from `rules:` to the next top-level key (or the end)
  let end = lines.length
  for (let i = head + 1; i < lines.length; i++) {
    if (/^\S/.test(lines[i]!) && !/^#/.test(lines[i]!) && !/^- /.test(lines[i]!)) {
      end = i
      break
    }
  }
  const firstItem = lines.findIndex((l, i) => i > head && i < end && /^\s*- /.test(l))
  const indent = firstItem >= 0 ? /^(\s*)/.exec(lines[firstItem]!)![1]!.length : 2
  const itemRe = new RegExp(`^ {${indent}}- `)
  const starts: number[] = []
  for (let i = head + 1; i < end; i++) {
    if (itemRe.test(lines[i]!))
      starts.push(i)
  }
  const cur = cursorLine - 1
  let before = starts.length ? starts.filter(s => s <= cur).length : 0
  if (cur <= head)
    before = 0
  // insertion line (0-based index into lines): after the item containing the cursor
  let at: number
  if (before === 0) {
    at = head + 1
  }
  else if (before < starts.length) {
    at = starts[before]!
    // comments / blank lines right above the next item belong to it
    while (at - 1 > starts[before - 1]! && COMMENT_OR_BLANK.test(lines[at - 1]!))
      at--
  }
  else {
    at = end
    while (at - 1 > starts[starts.length - 1]! && COMMENT_OR_BLANK.test(lines[at - 1]!) && !/^\s+#/.test(lines[at - 1]!))
      at--
  }
  const body = ruleItemsYaml(rules, opts, 0).split('\n').map(l => (l.startsWith('  ') ? `${' '.repeat(indent)}${l.slice(2)}` : l))
  const block: string[] = []
  if (before > 0 && at > 0 && lines[at - 1]!.trim() !== '')
    block.push('')
  block.push(...body)
  const after = lines[at]
  if (after !== undefined && after.trim() !== '' && (at < end || starts.length))
    block.push('')
  const next = [...lines.slice(0, at), ...block, ...lines.slice(at)]
  const lead = block[0] === '' ? 1 : 0
  const trail = block[block.length - 1] === '' && block.length > 1 ? 1 : 0
  return { text: next.join('\n'), startLine: at + 1 + lead, endLine: at + block.length - trail }
}

/**
 * Parse → insert → re-serialize (JSON, or YAML without a `rules:` line). Only needs valid
 * syntax: unknown fields and other semantic problems are kept as they are. null when the
 * text does not parse.
 */
export function insertByValue(text: string, lang: CodeLang, rules: readonly Rule[], cursorLine: number, opts: SerializeOptions): Inserted | null {
  const plain = rules.map(r => plainRule(r, opts.scope))
  if (!text.trim()) {
    const t = lang === 'yaml' ? rulesToYaml(rules, opts) : rulesToJsonDoc(rules, opts.scope)
    return { text: t, startLine: 1, endLine: t.split('\n').length }
  }
  let value: unknown
  if (lang === 'json') {
    try {
      value = JSON.parse(text)
    }
    catch {
      return null
    }
  }
  else {
    const doc = parseDocument(text, { version: '1.2', prettyErrors: false })
    if (doc.errors.length)
      return null
    value = doc.toJS()
  }
  const bare = Array.isArray(value)
  let list: unknown[]
  if (bare)
    list = value as unknown[]
  else if (value === null || value === undefined)
    list = []
  else if (typeof value === 'object' && (Array.isArray((value as { rules?: unknown }).rules) || (value as { rules?: unknown }).rules == null))
    list = ((value as { rules?: unknown[] }).rules ?? [])
  else
    return null
  const idx = ruleIndexAtLine(text, cursorLine) ?? -1
  const at = Math.min(list.length, idx + 1)
  const nextList = [...list.slice(0, at), ...plain, ...list.slice(at)]
  const out = bare ? nextList : { ...(value && typeof value === 'object' ? value as object : {}), rules: nextList }
  let t: string
  if (lang === 'json') {
    t = `${JSON.stringify(out, null, 2)}\n`
  }
  else {
    const doc = new Document(out, { version: '1.2' })
    styleNode(doc.contents)
    t = doc.toString(TO_STRING)
  }
  const startLine = ruleLine(t, lang, at) ?? 1
  const endLine = (ruleLine(t, lang, at + plain.length) ?? t.split('\n').length + 1) - 1
  return { text: t, startLine, endLine: Math.max(startLine, endLine) }
}
