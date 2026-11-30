import assert from 'node:assert/strict'
import { test } from 'node:test'
import { anyFetchServer, FETCH_DIRECT_LABEL, fetchServerOptions, fetchServerUnusable, viaChips, viaChoiceOf, viaPatch } from '../src/utils/fetchVia.ts'

const ok = { id: 1, name: '东京', hasCredentials: true, hostKeyFingerprint: 'SHA256:x' }
const noCreds = { id: 2, name: '大阪', hasCredentials: false, hostKeyFingerprint: 'SHA256:y' }
const noFp = { id: 3, name: '首尔', hasCredentials: true, hostKeyFingerprint: '' }

test('fetchServerUnusable mirrors the backend reasons', () => {
  assert.equal(fetchServerUnusable(ok), '')
  assert.equal(fetchServerUnusable(noCreds), '没有保存 SSH 凭据')
  assert.equal(fetchServerUnusable(noFp), '还没有确认主机指纹')
})

test('fetchServerOptions: direct first, unusable servers disabled with a hint', () => {
  const o = fetchServerOptions([ok, noCreds, noFp])
  assert.deepEqual(o.map(x => [x.value, x.disabled]), [[0, false], [1, false], [2, true], [3, true]])
  assert.equal(o[0]!.label, FETCH_DIRECT_LABEL)
  assert.equal(o[2]!.hint, '没有保存 SSH 凭据')
  // the saved choice stays selectable (shown with its hint)
  const cur = fetchServerOptions([noCreds], 2)
  assert.equal(cur[1]!.disabled, false)
  assert.equal(cur[1]!.hint, '没有保存 SSH 凭据')
  assert.equal(anyFetchServer([noCreds, noFp]), false)
  assert.equal(anyFetchServer([noCreds, ok]), true)
})

test('viaChips names both choices', () => {
  const servers = [ok, noCreds]
  assert.deepEqual(viaChips({ fetchServerId: null, nodesRelayId: null }, servers), [])
  assert.deepEqual(viaChips({ fetchServerId: 1, nodesRelayId: 2 }, servers), ['经 东京 下载', '节点经 大阪'])
  assert.deepEqual(viaChips({ nodesRelayId: 9 }, servers), ['节点经 #9'])
})

test('viaPatch sends only changes, 0 as null', () => {
  assert.deepEqual(viaPatch({ fetchServerId: 0, nodesRelayId: 0 }), {})
  assert.deepEqual(viaPatch({ fetchServerId: 1, nodesRelayId: 0 }), { fetchServerId: 1 })
  const prev = viaChoiceOf({ fetchServerId: 1, nodesRelayId: 2 })
  assert.deepEqual(prev, { fetchServerId: 1, nodesRelayId: 2 })
  assert.deepEqual(viaPatch({ fetchServerId: 1, nodesRelayId: 2 }, prev), {})
  assert.deepEqual(viaPatch({ fetchServerId: 0, nodesRelayId: 3 }, prev), { fetchServerId: null, nodesRelayId: 3 })
  assert.deepEqual(viaChoiceOf(null), { fetchServerId: 0, nodesRelayId: 0 })
})
