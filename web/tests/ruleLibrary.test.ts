import type { LibraryRuleSet } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { libraryEntryOf, missingLibrarySets, ruleSetItems, ruleSetSample, toUserRuleSet } from '../src/utils/ruleLibrary.ts'

const lib = (name: string, order: number): LibraryRuleSet => ({ name, order, since: 1, suggest: 'proxy', installed: false, kind: 'inline', label: name, rules: [{ domainSuffix: ['a.com'] }] })

test('ruleLibrary helpers', () => {
  const cat = new Map([['lib-ai', lib('lib-ai', 1)]])
  assert.equal(libraryEntryOf({ name: 'lib-ai', kind: 'inline' }, cat)?.order, 1)
  assert.equal(libraryEntryOf({ name: 'lib-ai', kind: 'remote' }, cat), undefined) // user's own set under a library name
  assert.equal(libraryEntryOf({ name: 'lib-x', kind: 'inline' }, cat), undefined)
  assert.equal(libraryEntryOf({ name: 'mine', kind: 'inline' }, cat), undefined)
  const rules = [{ domainSuffix: ['openai.com', 'chatgpt.com'], domainKeyword: ['sift'] }, { ipCidr: ['160.79.104.0/21'] }, { logical: { mode: 'and' as const, rules: [{ domain: ['x.com'] }] } }]
  assert.deepEqual(ruleSetItems(rules), ['openai.com', 'chatgpt.com', 'sift', '160.79.104.0/21', 'x.com'])
  assert.equal(ruleSetSample(rules, 2), '共 5 条：openai.com、chatgpt.com…')
  assert.equal(ruleSetSample([], 2), '')
  const missing = missingLibrarySets([lib('lib-b', 2), lib('lib-a', 1), lib('lib-c', 3)], [{ name: 'lib-b' }])
  assert.deepEqual(missing.map(s => s.name), ['lib-a', 'lib-c'])
  const plain = toUserRuleSet(lib('lib-a', 1))
  assert.deepEqual(Object.keys(plain).sort(), ['kind', 'label', 'name', 'rules'])
})

test('skipPlace / ruleSetSections', async () => {
  const { ruleSetSections, skipPlace } = await import('../src/utils/ruleLibrary.ts')
  assert.equal(skipPlace(-1, 3), '不用处理')
  assert.equal(skipPlace(0, 3), '放在 #1 之前')
  assert.equal(skipPlace(2, 3), '放在 #2 和 #3 之间')
  assert.equal(skipPlace(3, 3), '放在 #3 之后')
  const sets = [
    { name: 'lib-ai', kind: 'inline' as const },
    { name: 'c1-02', kind: 'inline' as const, group: 'A', order: 2 },
    { name: 'mine', kind: 'inline' as const },
    { name: 'c1-01', kind: 'inline' as const, group: 'A', order: 1 },
    { name: 'c2-01', kind: 'inline' as const, group: 'B', order: 1 },
  ]
  const secs = ruleSetSections(sets, s => s.name.startsWith('lib-'))
  assert.deepEqual(secs.map(s => [s.kind, s.title, s.sets.map(x => x.name).join(',')]), [
    ['library', '内置规则库', 'lib-ai'],
    ['group', 'A', 'c1-01,c1-02'],
    ['group', 'B', 'c2-01'],
    ['other', '其它规则集', 'mine'],
  ])
  assert.equal(ruleSetSections([{ name: 'x', kind: 'inline' as const }], () => false)[0]!.title, '')
})
