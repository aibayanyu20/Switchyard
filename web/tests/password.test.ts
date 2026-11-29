import assert from 'node:assert/strict'
import { test } from 'node:test'
import { generatePassword, strength, STRENGTH_LABELS, validUsername } from '../src/utils/password.ts'

test('strength levels', () => {
  assert.equal(strength(''), 0)
  assert.equal(strength('abc1234'), 0)
  assert.equal(strength('abcdefgh'), 1)
  assert.equal(strength('abcdefg1'), 2)
  assert.equal(strength('abcdefghijkl'), 2)
  assert.equal(strength('abcdefghijK1'), 3)
  assert.equal(strength('Abcdefgh1!'), 2)
  assert.deepEqual(STRENGTH_LABELS, ['太短', '弱', '还行', '强'])
})

test('generatePassword: length, alphabet, no ambiguous chars, strong', () => {
  for (let i = 0; i < 50; i++) {
    const p = generatePassword()
    assert.equal(p.length, 16)
    assert.match(p, /^[A-Za-z0-9]+$/)
    assert.doesNotMatch(p, /[0O1lI]/)
  }
  assert.equal(generatePassword(24).length, 24)
  assert.ok(strength(generatePassword()) >= 2)
})

test('validUsername matches the server rule', () => {
  assert.ok(validUsername('admin'))
  assert.ok(validUsername(' my_user-1 '))
  assert.ok(!validUsername('ab'))
  assert.ok(!validUsername('a'.repeat(33)))
  assert.ok(!validUsername('名字abc'))
  assert.ok(!validUsername('a b c'))
})
