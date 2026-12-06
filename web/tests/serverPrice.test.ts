// v0.31 我的服务器: free-text price → currency / amount / period, and 剩余价值.
import type { ServerInfo } from '../src/api/types.ts'
import type { Currency, PricePeriod } from '../src/utils/serverPrice.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { formatMoney, formatMoneyShort, formatPriceChip, parsePrice, periodDays, remainingSummary, remainingTipLines, remainingValue } from '../src/utils/serverPrice.ts'

const M = (count: number): PricePeriod => ({ unit: 'month', count })

const CASES: [string, Currency, boolean, number, PricePeriod][] = [
  ['¥99/年', 'CNY', false, 99, M(12)],
  ['$2.69 / 月', 'USD', false, 2.69, M(1)],
  ['￥140/月', 'CNY', false, 140, M(1)],
  ['99元/年', 'CNY', false, 99, M(12)],
  ['HK$ 50/月', 'HKD', false, 50, M(1)],
  ['€3.5/mo', 'EUR', false, 3.5, M(1)],
  ['25.99 USD/year', 'USD', false, 25.99, M(12)],
  ['$9.9 年付', 'USD', false, 9.9, M(12)],
  ['季付 ¥30', 'CNY', false, 30, M(3)],
  ['¥300/两年', 'CNY', false, 300, M(24)],
  ['¥300/2年', 'CNY', false, 300, M(24)],
  ['¥450/三年', 'CNY', false, 450, M(36)],
  ['¥60/半年', 'CNY', false, 60, M(6)],
  ['$10/3个月', 'USD', false, 10, M(3)],
  ['$5/12个月', 'USD', false, 5, M(12)],
  ['¥1,299/年', 'CNY', false, 1299, M(12)],
  ['¥500 一次性', 'CNY', false, 500, { unit: 'once' }],
  ['$1/周', 'USD', false, 1, { unit: 'day', count: 7 }],
  ['99/年', 'CNY', true, 99, M(12)],
  ['£4/月', 'GBP', false, 4, M(1)],
  ['NT$100/月', 'TWD', false, 100, M(1)],
  ['JP¥1000/月', 'JPY', false, 1000, M(1)],
  ['1000円/月', 'JPY', false, 1000, M(1)],
  ['US$5/mo', 'USD', false, 5, M(1)],
  ['$2.69/月（优惠码 ABC）', 'USD', false, 2.69, M(1)],
  ['¥99/年 续费¥120/年', 'CNY', false, 99, M(12)],
  ['¥99', 'CNY', false, 99, null],
  ['免费', 'CNY', true, 0, null],
  // extras
  ['１２０元／季', 'CNY', false, 120, M(3)],
  ['¥7/10天', 'CNY', false, 7, { unit: 'day', count: 10 }],
  ['$15 annually', 'USD', false, 15, M(12)],
  ['C$8/month', 'CAD', false, 8, M(1)],
  ['A$12/mo', 'AUD', false, 12, M(1)],
  ['S$9/月', 'SGD', false, 9, M(1)],
  ['20 刀/年', 'USD', false, 20, M(12)],
  ['$30 lifetime', 'USD', false, 30, { unit: 'once' }],
  // review: English 「N months / N years」, the period nearest after the amount
  ['$10/3 months', 'USD', false, 10, M(3)],
  ['$36 every 3 months', 'USD', false, 36, M(3)],
  ['$5 per 6 months', 'USD', false, 5, M(6)],
  ['$100/2 years', 'USD', false, 100, M(24)],
  ['$20/1 yr', 'USD', false, 20, M(12)],
  ['$3/30 days', 'USD', false, 3, { unit: 'day', count: 30 }],
  ['$1.5/月，续费2年', 'USD', false, 1.5, M(1)],
  ['$4.99/mo (年付 $49)', 'USD', false, 4.99, M(1)],
  // review: per day
  ['¥2/天', 'CNY', false, 2, { unit: 'day', count: 1 }],
  ['¥2 每日', 'CNY', false, 2, { unit: 'day', count: 1 }],
  ['$1/day', 'USD', false, 1, { unit: 'day', count: 1 }],
  ['$0.5 per day', 'USD', false, 0.5, { unit: 'day', count: 1 }],
  ['$1 daily', 'USD', false, 1, { unit: 'day', count: 1 }],
  ['天翼云 ¥99', 'CNY', false, 99, null],
  ['1000日元/月', 'JPY', false, 1000, M(1)],
  // review: the number next to the currency, not the first number; CA$ / AU$ / NZ$
  ['2核4G $5/月', 'USD', false, 5, M(1)],
  ['2核4G 99/年', 'CNY', true, 99, M(12)],
  ['1C1G 10Mbps ¥15/月', 'CNY', false, 15, M(1)],
  ['CA$10/月', 'CAD', false, 10, M(1)],
  ['NZ$10/mo', 'NZD', false, 10, M(1)],
  ['AU$5/mo', 'AUD', false, 5, M(1)],
  ['USD$5/mo', 'USD', false, 5, M(1)],
  ['SG$9/月', 'SGD', false, 9, M(1)],
]

test('price: parsePrice table', () => {
  for (const [input, currency, assumed, amount, period] of CASES)
  {
    const p = parsePrice(input)
    assert.ok(p, input)
    assert.deepEqual({ currency: p.currency, assumed: p.assumed, amount: p.amount, period: p.period }, { currency, assumed, amount, period }, input)
  }
  // an unknown 「X$」 is skipped (counted as 价格看不懂), never read as US dollars
  for (const bad of ['', '   ', '联系客服', undefined, null, 'R$20/mês', 'MX$100/mo'])
    assert.equal(parsePrice(bad), null, String(bad))
})

test('price: period days and formatting', () => {
  assert.equal(periodDays(M(1)), 30.4375)
  assert.equal(periodDays(M(12)), 365.25)
  assert.equal(periodDays({ unit: 'day', count: 7 }), 7)
  assert.equal(periodDays({ unit: 'once' }), null)
  assert.equal(periodDays(null), null)

  assert.equal(formatMoney('CNY', 31555.505), '¥31,555.51')
  assert.equal(formatMoney('USD', 1.944), '$1.94')
  // r14: a narrow box drops the cents from 1000 on
  assert.equal(formatMoneyShort('HKD', 1013.55), 'HK$1,014')
  assert.equal(formatMoneyShort('USD', 34.084), '$34.08')
  assert.equal(formatMoneyShort('JPY', 120000), 'JP¥120,000')
  assert.equal(formatMoneyShort('USD', Number.NaN), '$0.00')
  assert.equal(formatMoney('JPY', 1234.6), 'JP¥1,235')
  assert.equal(formatMoney('HKD', 0), 'HK$0.00')

  const chip = (s: string) => formatPriceChip(parsePrice(s)!)
  assert.equal(chip('$2.69 / 月'), '$2.69/月')
  assert.equal(chip('¥99/年'), '¥99/年')
  assert.equal(chip('季付 ¥30'), '¥30/季')
  assert.equal(chip('¥60/半年'), '¥60/半年')
  assert.equal(chip('¥300/2年'), '¥300/两年')
  assert.equal(chip('¥450/三年'), '¥450/三年')
  assert.equal(chip('$10/3个月'), '$10/3 个月')
  assert.equal(chip('$1/周'), '$1/周')
  assert.equal(chip('¥7/10天'), '¥7/10 天')
  assert.equal(chip('¥500 一次性'), '¥500 · 一次性')
  assert.equal(chip('¥99'), '¥99')
  assert.equal(chip('免费'), '免费')
  assert.equal(chip('¥1,299.50/年'), '¥1,299.5/年')
  assert.equal(chip('$10/3 months'), '$10/3 个月')
  assert.equal(chip('$100/2 years'), '$100/两年')
  assert.equal(chip('¥2/天'), '¥2/天')
  assert.equal(chip('2核4G $5/月'), '$5/月')
  assert.equal(chip('CA$10/月'), 'C$10/月')
  assert.equal(chip('NZ$10/mo'), 'NZ$10/月')
  // no spaces around 「/」 (a probe shows 「$6/月」)
  assert.doesNotMatch(chip('$6/月'), /\s\/|\/\s/)
})

const today = new Date(2026, 11, 5, 15, 0) // 2026-12-05 local
const info = (price: string, expiresAt = '', purchasedAt = ''): ServerInfo => ({ price, expiresAt, purchasedAt, autoRenew: false })

test('price: remaining value', () => {
  const a = remainingValue(info('$2.69/月', '2026-12-27'), today)
  assert.ok(a && !('skip' in a))
  assert.equal(a.currency, 'USD')
  assert.equal(a.days, 22)
  assert.ok(Math.abs(a.amount - (2.69 * 22) / 30.4375) < 1e-9)
  assert.equal(formatMoney(a.currency, a.amount), '$1.94')

  const b = remainingValue(info('¥99/年', '2027-12-05'), today)
  assert.ok(b && !('skip' in b))
  assert.equal(b.days, 365)
  assert.equal(formatMoney(b.currency, b.amount), '¥98.93')

  assert.deepEqual(remainingValue(info('¥99/年', '2026-12-01'), today), { currency: 'CNY', amount: 0, days: 0 })
  assert.deepEqual(remainingValue(info('¥99/年'), today), { skip: 'noExpiry' })

  const once = remainingValue(info('¥500 一次性', '2027-01-01', '2026-01-01'), today)
  assert.ok(once && !('skip' in once))
  assert.ok(Math.abs(once.amount - (500 * 27) / 365) < 1e-9)
  assert.deepEqual(remainingValue(info('¥500 一次性', '2027-01-01'), today), { skip: 'once' })
  assert.deepEqual(remainingValue(info('¥99', '2027-01-01'), today), { skip: 'once' })
  assert.deepEqual(remainingValue(info('联系客服', '2027-01-01'), today), { skip: 'price' })
  assert.equal(remainingValue(info('', '2027-01-01'), today), null)
  assert.equal(remainingValue(undefined, today), null)

  // review: 「$10/3 months」 is per 3 months (≈ $6.57 for 60 days, not ≈ $19.7)
  const q = remainingValue(info('$10/3 months', '2027-02-03'), today)
  assert.ok(q && !('skip' in q))
  assert.equal(q.days, 60)
  assert.ok(Math.abs(q.amount - (10 * 60) / (3 * 30.4375)) < 1e-9)
  // review: per day is a period, not a one-time price spread over the whole span
  const d = remainingValue(info('¥2/天', '2027-11-05', '2026-11-05'), today)
  assert.ok(d && !('skip' in d))
  assert.equal(d.amount, 2 * d.days)
  assert.deepEqual(remainingValue(info('¥2/天', '2027-01-01'), today), { currency: 'CNY', amount: 54, days: 27 })
  assert.deepEqual(remainingValue(info('R$20/mês', '2027-01-01'), today), { skip: 'price' })
})

test('price: remaining summary per currency', () => {
  const s = remainingSummary([
    info('$2.69/月', '2026-12-27'),
    info('¥99/年', '2027-12-05'),
    info('€1/月', '2027-01-04'),
    info('联系客服', '2027-01-01'),
    info('¥10/月'),
    undefined,
    info(''),
  ], today)
  assert.deepEqual(s.totals.map(t => t.currency), ['CNY', 'USD', 'EUR'])
  assert.equal(formatMoney('CNY', s.totals[0]!.amount), '¥98.93')
  assert.equal(formatMoney('USD', s.totals[1]!.amount), '$1.94')
  assert.equal(formatMoney('EUR', s.totals[2]!.amount), '€0.99')
  assert.equal(s.counted, 3)
  assert.deepEqual(s.skipped, { price: 1, noExpiry: 1, once: 0 })
  const lines = remainingTipLines(s)
  assert.equal(lines[0], '人民币 ¥98.93（1 台）')
  assert.ok(lines.includes('没算进来：价格看不懂 1 台 · 没填到期日 1 台'))
  assert.match(lines.at(-1)!, /不换算汇率/)
})

test('price: remaining summary never compares amounts across currencies', () => {
  // JP¥5,000 left is not 「more」 than $50 left: equal counts → fixed currency order (USD first)
  const one = remainingSummary([info('JP¥5000/月', '2026-12-25'), info('$75/月', '2026-12-25')], today)
  assert.deepEqual(one.totals.map(t => t.currency), ['USD', 'JPY'])
  // more servers in a currency → it leads
  const two = remainingSummary([info('$75/月', '2026-12-25'), info('JP¥5000/月', '2026-12-25'), info('JP¥100/月', '2026-12-25')], today)
  assert.deepEqual(two.totals.map(t => [t.currency, t.count]), [['JPY', 2], ['USD', 1]])
  // CNY always first, whatever the count
  const cny = remainingSummary([info('$1/月', '2026-12-25'), info('$2/月', '2026-12-25'), info('¥1/月', '2026-12-25')], today)
  assert.deepEqual(cny.totals.map(t => t.currency), ['CNY', 'USD'])
  const rev = remainingSummary([info('¥1/月', '2026-12-25'), info('€1/月', '2026-12-25'), info('$1/月', '2026-12-25')], today)
  assert.deepEqual(rev.totals.map(t => t.currency), ['CNY', 'USD', 'EUR'])
})
