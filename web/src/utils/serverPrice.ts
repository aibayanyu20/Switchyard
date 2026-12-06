// v0.31 我的服务器: the free-text price of a server (「¥99/年」, 「$2.69 / 月」 …) read into
// currency + amount + period, and the 剩余价值 (what the paid time still left is worth).
// Pure: no Vue, no API calls, no exchange rates (unit-tested in tests/serverPrice.test.ts).

import type { ServerInfo } from '../api/types.ts'
import { daysLeft } from './serverInfo.ts'

export type Currency = 'CNY' | 'USD' | 'HKD' | 'EUR' | 'GBP' | 'JPY' | 'TWD' | 'CAD' | 'AUD' | 'NZD' | 'SGD' | 'KRW'

export type PricePeriod =
  /** 月=1, 季=3, 半年=6, 年=12, 两年=24, 三年=36, N个月=N, N年=12N */
  | { unit: 'month', count: number }
  /** 天=1, 周=7, N天=N */
  | { unit: 'day', count: number }
  /** 一次性 / 永久 / 终身 / lifetime / one-time */
  | { unit: 'once' }
  /** no period written */
  | null

export interface ParsedPrice {
  currency: Currency
  /** true when no currency was written (assumed CNY) */
  assumed: boolean
  amount: number
  period: PricePeriod
  /** how the chip names the period (「年」, 「3 个月」); '' for 一次性 / none */
  periodText: string
}

/** an average month (365.25 / 12 days) */
export const MONTH_DAYS = 30.4375

export const CURRENCY_SYMBOL: Record<Currency, string> = {
  CNY: '¥',
  USD: '$',
  HKD: 'HK$',
  EUR: '€',
  GBP: '£',
  JPY: 'JP¥',
  TWD: 'NT$',
  CAD: 'C$',
  AUD: 'A$',
  NZD: 'NZ$',
  SGD: 'S$',
  KRW: '₩',
}

export const CURRENCY_NAME: Record<Currency, string> = {
  CNY: '人民币',
  USD: '美元',
  HKD: '港币',
  EUR: '欧元',
  GBP: '英镑',
  JPY: '日元',
  TWD: '新台币',
  CAD: '加元',
  AUD: '澳元',
  NZD: '新西兰元',
  SGD: '新加坡元',
  KRW: '韩元',
}

/** display / sort order of currencies (CNY first) */
export const CURRENCY_ORDER: readonly Currency[] = ['CNY', 'USD', 'HKD', 'EUR', 'GBP', 'JPY', 'TWD', 'CAD', 'AUD', 'NZD', 'SGD', 'KRW']

// letter codes must not be part of a longer word (「eur」 in 「europe」); a 「X$」 symbol must not
// follow another letter (「A$」 inside 「CA$」, 「$」 inside 「MX$」)
const code = (c: string) => `(?<![a-z])${c}(?![a-z])`
const sym = (c: string) => `(?<![a-z])${c.replace(/\$/g, '\\$')}`

// The currency is the token written first; at one position the rule listed first wins (US$
// before $, JP¥ before ¥; 「日元」 starts before 「元」).
const CURRENCY_RULES: [Currency, RegExp][] = ([
  ['USD', [sym('US$')]],
  ['HKD', [sym('HK$'), code('HKD'), '港币', '港元']],
  ['TWD', [sym('NT$'), code('TWD'), '新台币']],
  ['CAD', [sym('CA$'), sym('C$'), code('CAD'), '加元']],
  ['AUD', [sym('AU$'), sym('A$'), code('AUD'), '澳元']],
  ['NZD', [sym('NZ$'), code('NZD'), '新西兰元', '纽元']],
  ['SGD', [sym('SG$'), sym('S$'), code('SGD'), '新加坡元', '新币']],
  ['USD', [code('USD'), '美元', '美金', '刀']],
  ['JPY', ['JP¥', code('JPY'), '円', '日元']],
  ['EUR', ['€', code('EUR'), '欧元']],
  ['GBP', ['£', code('GBP'), '英镑']],
  ['KRW', ['₩', code('KRW'), '韩元']],
  ['CNY', ['¥', code('RMB'), code('CNY'), '人民币', '元', '块']],
  ['USD', [sym('$')]],
] as [Currency, string[]][]).map(([c, toks]) => [c, new RegExp(toks.join('|'), 'i')])

/** letters right before 「$」 that name a currency we know (「R$」, 「MX$」 … do not) */
const KNOWN_DOLLAR_PREFIX = new Set(['US', 'USD', 'HK', 'HKD', 'NT', 'TWD', 'C', 'CA', 'CAD', 'A', 'AU', 'AUD', 'NZ', 'NZD', 'S', 'SG', 'SGD'])

const AMOUNT = /\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?/g
const AMOUNT_AFTER = /^\s*(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)/
const AMOUNT_BEFORE = /(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)\s*$/
/** a number followed by this is a spec or a period count (「2核4G」, 「3个月」), not the price */
const NOT_PRICE = /^\s*(?:核|个?月|年|天|日|周|%|[cgmtk]b?(?![a-z])|v?cpu|mbps|gbps|ip(?![a-z])|months?|mos?(?![a-z])|years?|yrs?|days?|weeks?)/i

interface Found { currency: Currency, index: number, end: number }

function findCurrency(s: string): Found | null {
  let best: Found | null = null
  for (const [currency, re] of CURRENCY_RULES) {
    const m = re.exec(s)
    if (m && (!best || m.index < best.index))
      best = { currency, index: m.index, end: m.index + m[0].length }
  }
  return best
}

/** the price amount: the number next to the currency, else the first number that is not a spec */
function findAmount(s: string, cur: Found | null): { index: number, text: string } | null {
  if (cur) {
    const after = AMOUNT_AFTER.exec(s.slice(cur.end))
    if (after)
      return { index: cur.end + after[0].length - after[1]!.length, text: after[1]! }
    const before = AMOUNT_BEFORE.exec(s.slice(0, cur.index))
    if (before)
      return { index: before.index, text: before[1]! }
  }
  const all = [...s.matchAll(AMOUNT)]
  const m = all.find(x => !NOT_PRICE.test(s.slice(x.index! + x[0].length))) ?? all[0]
  return m ? { index: m.index!, text: m[0] } : null
}

function normalize(text: string): string {
  return text
    .replace(/[０-９]/g, c => String.fromCharCode(c.charCodeAt(0) - 0xFEE0))
    .replace(/￥/g, '¥')
    .replace(/＄/g, '$')
    .replace(/／/g, '/')
    .replace(/，/g, ',')
    .replace(/．/g, '.')
    .trim()
}

function standardLabel(p: PricePeriod): string {
  if (!p || p.unit === 'once')
    return ''
  if (p.unit === 'day')
    return p.count === 7 ? '周' : p.count === 1 ? '天' : `${p.count} 天`
  switch (p.count) {
    case 1: return '月'
    case 3: return '季'
    case 6: return '半年'
    case 12: return '年'
    case 24: return '两年'
    case 36: return '三年'
  }
  return p.count % 12 === 0 ? `${p.count / 12} 年` : `${p.count} 个月`
}

type PeriodRule = [RegExp, (m: RegExpExecArray) => { period: PricePeriod, text: string } | null]

const std = (period: PricePeriod) => ({ period, text: standardLabel(period) })
const nMonths = (n: number) => (n >= 1 && n <= 120 ? { period: { unit: 'month', count: n } as PricePeriod, text: n === 1 ? '月' : `${n} 个月` } : null)
const nYears = (n: number) => (n >= 1 && n <= 10 ? std({ unit: 'month', count: 12 * n }) : null)
const nDays = (n: number) => (n >= 1 && n <= 3650 ? std({ unit: 'day', count: n }) : null)

// The match that starts first wins; at one position the rule listed first (「3个月」 before 「月」).
const PERIOD_RULES: PeriodRule[] = [
  [/一次性|永久|终身|买断|lifetime|one[- ]?time|\bonce\b/, () => std({ unit: 'once' })],
  [/(\d+)\s*个?月/, m => nMonths(Number(m[1]))],
  [/(\d+)\s*(?:months?|mos?)(?![a-z])/, m => nMonths(Number(m[1]))],
  [/(\d+)\s*(?:年|years?|yrs?(?![a-z]))/, m => nYears(Number(m[1]))],
  [/(\d+)\s*(?:[天日](?!元)|days?(?![a-z]))/, m => nDays(Number(m[1]))],
  [/(\d+)\s*(?:周|weeks?|wks?(?![a-z]))/, m => nDays(7 * Number(m[1]))],
  [/三年|triennial/, () => std({ unit: 'month', count: 36 })],
  [/两年|二年|biennial/, () => std({ unit: 'month', count: 24 })],
  [/半年|semi-?annual|half[- ]?year/, () => std({ unit: 'month', count: 6 })],
  [/年|annual|yearly|year|\/\s*yr?\b/, () => std({ unit: 'month', count: 12 })],
  [/季|quarter|qtr|\/\s*q\b/, () => std({ unit: 'month', count: 3 })],
  [/月|month|monthly|\/\s*mo?\b/, () => std({ unit: 'month', count: 1 })],
  [/周|week|\/\s*wk?\b/, () => std({ unit: 'day', count: 7 })],
  // a bare 天 / 日 only as 「/天」 「每日」 「按天」 「日付」 (not 「天翼云」, not 「日元」)
  [/(?:[/每按]\s*[天日]|[天日]付)(?!元)|daily|(?:\/|\bper|\ba)\s*d(?:ay)?\b/, () => std({ unit: 'day', count: 1 })],
]

/** the earliest period in t (lower case) and how the chip names it */
function firstPeriod(t: string): { period: PricePeriod, text: string, index: number } | null {
  let best: { period: PricePeriod, text: string, index: number } | null = null
  for (const [re, make] of PERIOD_RULES) {
    for (const m of t.matchAll(new RegExp(re.source, 'g'))) {
      if (best && m.index >= best.index)
        break
      const r = make(m as RegExpExecArray)
      if (r) {
        best = { ...r, index: m.index }
        break
      }
    }
  }
  return best
}

/**
 * The period and how the chip names it (「3个月」 stays 「3 个月」, 「季付」 is 「季」): the first one
 * after the amount (「$1.5/月，续费2年」 is per month), else one written before it (「季付 ¥30」).
 */
function parsePeriod(after: string, before: string): { period: PricePeriod, text: string } {
  const p = firstPeriod(after.toLowerCase()) ?? firstPeriod(before.toLowerCase())
  return p ? { period: p.period, text: p.text } : std(null)
}

/** 「¥99/年」 → CNY 99 per 12 months; null when there is no number (「联系客服」), nothing written, or an unknown 「X$」 */
export function parsePrice(text: string | undefined | null): ParsedPrice | null {
  if (!text)
    return null
  const s = normalize(text)
  if (!s)
    return null
  // 「R$」, 「MX$」 …: a currency we do not know; better skipped (and counted) than read as US dollars
  for (const m of s.matchAll(/([a-z]+)\$/gi)) {
    if (!KNOWN_DOLLAR_PREFIX.has(m[1]!.toUpperCase()))
      return null
  }
  const cur = findCurrency(s)
  const num = findAmount(s, cur)
  if (!num) {
    if (/免费|free/i.test(s))
      return { currency: 'CNY', assumed: true, amount: 0, period: null, periodText: '' }
    return null
  }
  const amount = Number(num.text.replace(/,/g, ''))
  if (!Number.isFinite(amount))
    return null
  // the period is read without the amount: 「$10/3个月」 → 3 months, not 10
  const pp = parsePeriod(s.slice(num.index + num.text.length), s.slice(0, num.index))
  return { currency: cur?.currency ?? 'CNY', assumed: !cur, amount, period: pp.period, periodText: pp.text }
}

/** days one price covers; null for 一次性 and no period */
export function periodDays(p: PricePeriod): number | null {
  if (!p || p.unit === 'once')
    return null
  return p.unit === 'month' ? MONTH_DAYS * p.count : p.count
}

function decimals(c: Currency): number {
  return c === 'JPY' || c === 'KRW' ? 0 : 2
}

/** 「¥31,555.51」 (JPY / KRW without decimals) */
export function formatMoney(currency: Currency, amount: number): string {
  const d = decimals(currency)
  const n = new Intl.NumberFormat('en-US', { minimumFractionDigits: d, maximumFractionDigits: d }).format(Number.isFinite(amount) ? amount : 0)
  return `${CURRENCY_SYMBOL[currency]}${n}`
}

/**
 * a narrow box: 「HK$1,014」 from 1000 on (no cents), 「$34.08」 below; the full amount
 * (formatMoney) goes in the title
 */
export function formatMoneyShort(currency: Currency, amount: number): string {
  const v = Number.isFinite(amount) ? amount : 0
  if (Math.abs(v) < 1000)
    return formatMoney(currency, v)
  const n = new Intl.NumberFormat('en-US', { maximumFractionDigits: 0 }).format(v)
  return `${CURRENCY_SYMBOL[currency]}${n}`
}

/** the card chip: 「$2.69/月」, 「$10/3 个月」, 「¥500 · 一次性」, 「¥99」, 「免费」 */
export function formatPriceChip(p: ParsedPrice): string {
  if (p.amount === 0 && !p.period)
    return '免费'
  const n = new Intl.NumberFormat('en-US', { minimumFractionDigits: 0, maximumFractionDigits: 2 }).format(p.amount)
  const money = `${CURRENCY_SYMBOL[p.currency]}${n}`
  if (p.period?.unit === 'once')
    return `${money} · 一次性`
  const per = p.periodText || standardLabel(p.period)
  return per ? `${money}/${per}` : money
}

/** why a price is not in 剩余价值: unreadable price, no expiry date, one-time payment without a purchase date */
export type RemainingSkip = 'price' | 'noExpiry' | 'once'

export type RemainingResult = { currency: Currency, amount: number, days: number } | { skip: RemainingSkip }

export const SKIP_TEXT: Record<RemainingSkip, string> = {
  price: '价格看不懂',
  noExpiry: '没填到期日',
  once: '一次性付款需要购买日期',
}

function validDate(s: string | undefined): Date | null {
  if (!s || !/^\d{4}-\d{2}-\d{2}$/.test(s))
    return null
  const [y, m, d] = s.split('-').map(Number) as [number, number, number]
  const t = new Date(y, m - 1, d)
  return t.getMonth() === m - 1 ? t : null
}

/**
 * What the paid time left is worth: price per day × days left. 一次性 (or no period) is spread
 * from the purchase date to the expiry date. Expired → 0. null = no price written at all.
 */
export function remainingValue(info: ServerInfo | undefined, today: Date = new Date()): RemainingResult | null {
  if (!info?.price?.trim())
    return null
  const p = parsePrice(info.price)
  if (!p)
    return { skip: 'price' }
  const left = daysLeft(info.expiresAt, today)
  if (left === null)
    return { skip: 'noExpiry' }
  let perDay: number
  const span = periodDays(p.period)
  if (span === null) {
    const bought = validDate(info.purchasedAt)
    const total = bought ? daysLeft(info.expiresAt, bought) : null
    if (total === null || total <= 0)
      return { skip: 'once' }
    perDay = p.amount / total
  }
  else {
    perDay = p.amount / span
  }
  const days = Math.max(0, left)
  return { currency: p.currency, amount: perDay * days, days }
}

export interface RemainingSummary {
  /** CNY first, then server count desc, then CURRENCY_ORDER; amounts unrounded; count = servers in that currency */
  totals: { currency: Currency, amount: number, count: number }[]
  counted: number
  skipped: Record<RemainingSkip, number>
}

/** 剩余价值 of all servers, summed per currency (no exchange rates) */
export function remainingSummary(infos: readonly (ServerInfo | undefined)[], today: Date = new Date()): RemainingSummary {
  const by = new Map<Currency, { amount: number, count: number }>()
  const skipped: Record<RemainingSkip, number> = { price: 0, noExpiry: 0, once: 0 }
  let counted = 0
  for (const info of infos) {
    const r = remainingValue(info, today)
    if (!r)
      continue
    if ('skip' in r) {
      skipped[r.skip]++
      continue
    }
    counted++
    const cur = by.get(r.currency) ?? { amount: 0, count: 0 }
    cur.amount += r.amount
    cur.count++
    by.set(r.currency, cur)
  }
  const totals = [...by].map(([currency, v]) => ({ currency, amount: v.amount, count: v.count }))
  // CNY first, then by how many servers, then a fixed order: amounts in different currencies are
  // never compared (JP¥5,000 is not more than $50)
  const rank = (c: Currency) => (c === 'CNY' ? -1 : CURRENCY_ORDER.indexOf(c))
  totals.sort((a, b) => rank(a.currency) === -1 || rank(b.currency) === -1
    ? rank(a.currency) - rank(b.currency)
    : b.count - a.count || rank(a.currency) - rank(b.currency))
  return { totals, counted, skipped }
}

/** tooltip lines of the 剩余价值 tile */
export function remainingTipLines(s: RemainingSummary): string[] {
  const out = s.totals.map(t => `${CURRENCY_NAME[t.currency]} ${formatMoney(t.currency, t.amount)}（${t.count} 台）`)
  const sk = s.skipped
  const parts = [
    sk.price ? `价格看不懂 ${sk.price} 台` : '',
    sk.noExpiry ? `没填到期日 ${sk.noExpiry} 台` : '',
    sk.once ? `一次性付款没填购买日期 ${sk.once} 台` : '',
  ].filter(Boolean)
  if (parts.length)
    out.push(`没算进来：${parts.join(' · ')}`)
  out.push('按「剩余天数 × 每天的价格」估算，不换算汇率；没写货币的价格按人民币算')
  return out
}
