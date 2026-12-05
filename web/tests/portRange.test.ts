import assert from 'node:assert/strict'
import { test } from 'node:test'
import { formatPortRange, hasPortRange, normalizePortRange, outsideRangeHint, parsePortRange, portRangeSummary, rangeSize } from '../src/utils/portRange.ts'

test('parsePortRange / normalizePortRange (mirrors relay.ParsePortRange)', () => {
  for (const [text, want] of [
    ['', ''],
    ['30000-30100', '30000-30100'],
    [' 30000 - 30100 ，40000', '30000-30100, 40000'],
    ['40000, 30000-30100;30050~30200', '30000-30200, 40000'],
    ['30000:30010、30011-30020', '30000-30020'],
    ['500-2000', '500-2000'],
  ] as const)
    assert.equal(normalizePortRange(text), want, text)
  for (const [bad, why] of [['30100-30000', /写反了/], ['0-10', /1-65535/], ['30000-70000', /1-65535/], ['abc', /不是端口号/],
    ['80-443', /1024 以上/], ['1-2-3', /不是端口号/], ['30000,'.repeat(33), /最多/]] as const)
    assert.match(parsePortRange(bad).problem, why, bad)
  assert.equal(normalizePortRange('30100-30000'), '')
  assert.equal(rangeSize(parsePortRange('1000-1100, 30000').spans), 78)
  assert.equal(formatPortRange([{ from: 1, to: 1 }, { from: 5, to: 9 }]), '1, 5-9')
})

test('hasPortRange / portRangeSummary / outsideRangeHint', () => {
  const r = { portRange: '30000-30100', natPorts: [], portRangeFree: 95, portsOutsideRange: ['VLESS Reality（443）'] }
  assert.ok(hasPortRange(r))
  assert.equal(portRangeSummary(r), '放行的端口区间：30000-30100（还有 95 个空闲）')
  assert.match(outsideRangeHint(r), /VLESS Reality（443）/)
  assert.match(outsideRangeHint(r), /勾选「同时更换中转端口」/, 'names the checkbox of the redeploy dialog, not a button shown only after a failure')
  assert.equal(outsideRangeHint({ ...r, portsOutsideRange: [] }), '')
  const nat = { ...r, natPorts: [{ public: 30001, local: 443 }] }
  assert.ok(!hasPortRange(nat), 'NAT machines keep their own list')
  assert.equal(portRangeSummary(nat), '')
  assert.equal(outsideRangeHint(nat), '')
  assert.ok(!hasPortRange({ portRange: '', natPorts: [] }))
})
