import assert from 'node:assert/strict'
import { test } from 'node:test'
import { authRedirect, isWrongPassword, LAST_USER_KEY, readLastUser, setupViewFromCheck, setupViewFromCheckError, setupViewFromState, writeLastUser } from '../src/utils/authFlow.ts'

const to = (name: string, fullPath = '/', query: Record<string, unknown> = {}) => ({ name, fullPath, query })
const fresh = { setup: false, loggedIn: false }
const anon = { setup: true, loggedIn: false }
const owner = { setup: true, loggedIn: true }

test('authRedirect: not set up → setup, keeping ?token', () => {
  assert.equal(authRedirect(fresh, to('setup')), true)
  assert.deepEqual(authRedirect(fresh, to('devices', '/devices?token=abc', { token: 'abc' })), { name: 'setup', query: { token: 'abc' } })
  assert.deepEqual(authRedirect(fresh, to('overview')), { name: 'setup', query: {} })
  assert.deepEqual(authRedirect(fresh, to('login')), { name: 'setup', query: {} })
})

test('authRedirect: /setup after setup', () => {
  assert.deepEqual(authRedirect(owner, to('setup', '/setup?token=x', { token: 'x' })), { name: 'overview' })
  assert.deepEqual(authRedirect(owner, to('setup')), { name: 'overview' })
  assert.equal(authRedirect(anon, to('setup', '/setup?token=x', { token: 'x' })), true)
  assert.deepEqual(authRedirect(anon, to('setup')), { name: 'login', query: {} })
})

test('authRedirect: login gating and redirect', () => {
  assert.equal(authRedirect(anon, to('login')), true)
  assert.deepEqual(authRedirect(anon, to('nodes', '/nodes?import=1')), { name: 'login', query: { redirect: '/nodes?import=1' } })
  assert.deepEqual(authRedirect(anon, to('overview', '/')), { name: 'login', query: {} })
  assert.deepEqual(authRedirect(owner, to('login')), { name: 'overview' })
  assert.equal(authRedirect(owner, to('nodes', '/nodes')), true)
})

test('setupViewFromState', () => {
  assert.equal(setupViewFromState(owner, 'tok'), 'home')
  assert.equal(setupViewFromState(owner, ''), 'home')
  assert.equal(setupViewFromState(anon, 'tok'), 'claimed')
  assert.equal(setupViewFromState(anon, ''), 'login')
  assert.equal(setupViewFromState({ ...fresh, needsToken: false }, ''), 'form')
  assert.equal(setupViewFromState({ ...fresh, needsToken: true }, ''), 'need')
  assert.equal(setupViewFromState({ ...fresh, needsToken: true }, 'tok'), 'check')
})

test('setupViewFromCheck / setupViewFromCheckError', () => {
  assert.equal(setupViewFromCheck({ valid: true, expired: false }), 'form')
  assert.equal(setupViewFromCheck({ valid: false, expired: true }), 'expired')
  assert.equal(setupViewFromCheck({ valid: false, expired: false }), 'need')
  assert.equal(setupViewFromCheckError(409), 'claimed')
  assert.equal(setupViewFromCheckError(0), 'offline')
  assert.equal(setupViewFromCheckError(429), 'throttled')
  assert.equal(setupViewFromCheckError(403), 'need')
  assert.equal(setupViewFromCheckError(500), 'need')
})

test('isWrongPassword: only 401 + wrong_password', () => {
  assert.ok(isWrongPassword(401, 'wrong_password'))
  assert.ok(!isWrongPassword(401, ''))
  assert.ok(!isWrongPassword(400, 'wrong_password'))
})

test('last user prefill', () => {
  const m = new Map<string, string>()
  const st = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) }
  assert.equal(readLastUser(st), 'admin')
  writeLastUser('  Homeadmin ', st)
  assert.equal(m.get(LAST_USER_KEY), 'Homeadmin')
  assert.equal(readLastUser(st), 'Homeadmin')
  writeLastUser('', st)
  writeLastUser(undefined, st)
  assert.equal(readLastUser(st), 'Homeadmin')
  const broken = { getItem: () => { throw new Error('blocked') }, setItem: () => { throw new Error('blocked') } }
  assert.equal(readLastUser(broken), 'admin')
  assert.doesNotThrow(() => writeLastUser('x', broken))
})
