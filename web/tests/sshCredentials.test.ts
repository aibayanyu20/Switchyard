import type { Relay } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { askAgain, credentialsFormFor, credentialsIntro, credentialsReady } from '../src/utils/sshCredentials.ts'

test('credentialsFormFor copies login user / method / host, secrets empty', () => {
  const r = { authType: 'key', sshUser: 'ubuntu', host: '203.0.113.7' } as Pick<Relay, 'authType' | 'sshUser' | 'host'>
  const f = credentialsFormFor(r)
  assert.equal(f.authType, 'key')
  assert.equal(f.sshUser, 'ubuntu')
  assert.equal(f.host, '203.0.113.7')
  assert.equal(f.password, '')
  assert.equal(f.privateKey, '')
  assert.equal(f.saveCredentials, false)
  const empty = credentialsFormFor(null)
  assert.equal(empty.authType, 'password')
  assert.equal(empty.sshUser, 'root')
})

test('credentialsReady needs the secret of the chosen method', () => {
  assert.equal(credentialsReady({ authType: 'password', password: '', privateKey: 'x' }), false)
  assert.equal(credentialsReady({ authType: 'password', password: 'p', privateKey: '' }), true)
  assert.equal(credentialsReady({ authType: 'key', password: 'p', privateKey: '  \n' }), false)
  assert.equal(credentialsReady({ authType: 'key', password: '', privateKey: '-----BEGIN' }), true)
})

test('askAgain: first ask is quiet, a repeated ask shows the error', () => {
  assert.deepEqual(askAgain(false, '需要 SSH 凭据'), { asking: true, error: '' })
  assert.deepEqual(askAgain(true, '密码不对'), { asking: true, error: '密码不对' })
})

test('credentialsIntro wording: 服务器 vs 中转机', () => {
  assert.match(credentialsIntro(true), /服务器/)
  assert.match(credentialsIntro(false), /中转机/)
})
