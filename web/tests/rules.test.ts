import assert from 'node:assert/strict'
import { test } from 'node:test'
import { draftToMatch, emptyDraft } from '../src/utils/rules.ts'

test('domainRegex accepts RE2 syntax JS rejects (server is the authority)', () => {
  const cases: { name: string, regex: string[], problems: number }[] = [
    { name: 'inline flag', regex: ['(?i)openai\\.com$'], problems: 0 },
    { name: 'flag group', regex: ['(?i:foo)bar'], problems: 0 },
    { name: 'plain', regex: ['^.+\\.example\\.com$'], problems: 0 },
    { name: 'whitespace only is dropped', regex: ['  '], problems: 1 }, // -> no matcher at all
  ]
  for (const c of cases) {
    const d = emptyDraft()
    d.domainRegex = c.regex
    const r = draftToMatch(d)
    assert.equal(r.problems.length, c.problems, `${c.name}: ${r.problems.join('; ')}`)
    if (!c.problems)
      assert.deepEqual(r.match.domainRegex, c.regex)
  }
})
