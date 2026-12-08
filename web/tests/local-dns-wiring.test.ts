// 本地解析 (v0.34): how the card is wired into the 旁路由 page (one draft, one UnsavedBar) and what
// the editor writes to that draft. Source checks plus the draft itself (no Vue mounting).
import type { LocalDnsRow } from '../src/utils/localDns.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ref } from 'vue'
import { useDraft } from '../src/composables/useDraft.ts'
import { compactLocalDnsRows, localDnsProblem, localDnsRecords, localDnsRows } from '../src/utils/localDns.ts'

const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')

test('GatewayView: the card, its draft field, the save gate and the payload', () => {
  const page = src('views/GatewayView.vue')
  assert.ok(page.includes(`import LocalDnsField from '@/components/gateway/LocalDnsField.vue'`))
  assert.ok(page.includes('localDns: localDnsRows(s?.localDns ?? [])'), 'toForm')
  assert.ok(page.includes('localDns: localDnsRecords(v.localDns)'), 'save payload')
  // only a server that knows the key gets it (an absent key keeps the stored records)
  assert.match(page, /hasLocalDns = computed\(\(\) => !!settings\.value && 'localDns' in settings\.value\)/)
  assert.match(page, /\.\.\.\(hasLocalDns\.value \? \{ localDns: localDnsRecords\(v\.localDns\) \} : \{\}\)/)
  // a problem stops the save before commit(), says so and scrolls to the card
  const save = page.slice(page.indexOf('async function saveForm'), page.indexOf('function resetForm'))
  const gate = save.indexOf('localDnsProblem(draft.value.localDns)')
  assert.ok(gate >= 0 && gate < save.indexOf('commit()'))
  assert.ok(save.includes('localDnsTouched.value = true'))
  assert.ok(save.includes('本地解析有填写不对的地方'))
  assert.ok(save.includes(`getElementById('gw-local-dns')?.scrollIntoView(`))
  const reset = page.slice(page.indexOf('function resetForm'))
  assert.ok(reset.slice(0, reset.indexOf('}')).includes('localDnsTouched.value = false'))
  // v0.35: on its own 本地解析 tab (only on a server that knows the key), one UnsavedBar for the page
  const card = page.indexOf('id="gw-local-dns"')
  const pane = page.lastIndexOf('<div v-if="hasLocalDns" v-show="tab === \'dns\'"', card)
  assert.ok(pane > 0 && page.slice(pane, card).split('</div>').length === 1, 'the card is the dns tab body')
  assert.ok(!page.includes('<AdvancedSection'), 'no 高级 fold any more')
  assert.ok(page.includes('<LocalDnsField v-model="draft.localDns" :touched="localDnsTouched" />'))
  assert.equal(page.split('<UnsavedBar').length - 1, 1)
  assert.equal(page.split('useDraft(').length - 1, 1)
  for (const s of ['本地解析', '可选', '在家用域名访问自己的服务（Gitea、NAS…）时，直接连它的内网 IP，不绕外网。只对网关和 DNS 都指向本服务器的设备有效。', '旁路由开启后生效', '一般几分钟内生效；不生效就断开 Wi‑Fi 重连或重启浏览器'])
    assert.ok(page.includes(s), s)
  assert.ok(!page.includes('2 分钟'), 'never promise a time')
})

test('LocalDnsField: empty state, per-row errors, layout, no paste parser', () => {
  const f = src('components/gateway/LocalDnsField.vue')
  assert.ok(f.includes('defineModel<LocalDnsRow[]>({ required: true })'))
  // the draft only ever gets compacted rows: fully empty ones never reach it
  assert.match(f, /const next = compactLocalDnsRows\(rows\.value\)/)
  assert.ok(f.includes('model.value = next'))
  // empty state: explanation, example, 适合, and no inputs until 「添加一条」
  for (const s of ['还没有本地解析', 'git.example.com → 192.168.1.10', '域名在外面能打开，在家里却打不开或很慢', '添加一条'])
    assert.ok(f.includes(s), s)
  assert.match(f, /<div v-if="!rows\.length"[^>]*class="sy-ldns-empty"/)
  assert.ok(f.includes('只对填的这个域名生效（不含子域名）；要包括所有子域名写'))
  // errors per row, status on the bad box; 「还没填」 waits for the row to be left
  assert.ok(f.includes('role="alert"'))
  assert.ok(f.includes(`:status="shownRows[i]!.domain ? 'error' : undefined"`))
  assert.ok(f.includes(`:status="shownRows[i]!.ips ? 'error' : shownRows[i]!.warning ? 'warning' : undefined"`))
  assert.ok(f.includes('missing ? all : all || r.seen[f]'))
  assert.ok(f.includes('text-sy-warn'), 'public IP warning in the warning colour')
  for (const a of ['`第 ${i + 1} 条域名`', '`第 ${i + 1} 条内网 IP`', '`第 ${i + 1} 条备注`', '`删除第 ${i + 1} 条`', 'role="group"'])
    assert.ok(f.includes(a), a)
  for (const a of ['autocapitalize="off"', 'autocorrect="off"', 'spellcheck="false"', 'autocomplete="off"'])
    assert.equal(f.split(a).length - 1 >= 2, true, a)
  assert.ok(!f.includes('inputmode="decimal"'), 'normal text keyboard for the IPs')
  assert.ok(f.includes('@media (max-width: 639px)'), 'stacked below ~640px')
  assert.ok(!/@paste|onPaste/.test(f), 'no paste parser')
  assert.ok(f.includes(':disabled="disabled || full"'), '「添加一条」 off at 200')
})

test('types: LocalDnsRecord is {domain, ips, note}, localDns optional', () => {
  const t = src('api/types.ts')
  assert.match(t, /localDns\?: LocalDnsRecord\[\]/)
  const rec = t.slice(t.indexOf('export interface LocalDnsRecord'), t.indexOf('}', t.indexOf('export interface LocalDnsRecord')))
  assert.match(rec, /domain: string/)
  assert.match(rec, /ips: string\[\]/)
  assert.match(rec, /note: string/)
  assert.ok(!rec.includes('enabled'), 'no enabled field in v0.34')
})

// The page's draft as GatewayView builds it (only the fields this feature touches).
function pageDraft(stored: { domain: string, ips: string[], note: string }[]) {
  const saved = ref({ dnsIpv4Only: false, localDns: localDnsRows(stored) })
  let sent: unknown = null
  const d = useDraft(saved, async (v) => {
    sent = { localDns: localDnsRecords(v.localDns) }
  })
  /** what LocalDnsField writes after each keystroke */
  const type = (rows: LocalDnsRow[]) => (d.draft.value.localDns = compactLocalDnsRows(rows))
  return { d, type, sent: () => sent }
}

test('draft: type then clear leaves the page clean', () => {
  const { d, type } = pageDraft([])
  type([{ domain: '', ips: '', note: '' }]) // 「添加一条」: an empty row
  assert.equal(d.dirty.value, false)
  type([{ domain: 'g', ips: '', note: '' }])
  assert.equal(d.dirty.value, true)
  assert.equal(d.count.value, 1)
  type([{ domain: '', ips: '', note: '' }])
  assert.equal(d.dirty.value, false)
  type([{ domain: ' ', ips: '  ', note: ' ' }]) // spaces only = empty too
  assert.equal(d.dirty.value, false)

  // with stored records: an added row typed and cleared again is no change either
  const p = pageDraft([{ domain: 'git.x.com', ips: ['10.0.0.1'], note: '' }])
  const kept = { domain: 'git.x.com', ips: '10.0.0.1', note: '' }
  p.type([kept, { domain: '10.', ips: '', note: '' }])
  assert.equal(p.d.dirty.value, true)
  p.type([kept, { domain: '', ips: '', note: '' }])
  assert.equal(p.d.dirty.value, false)
  // deleting the only record is a change (the PUT clears them with [])
  p.type([])
  assert.equal(p.d.dirty.value, true)
})

test('draft: the saved payload has the canonical shape', async () => {
  const { d, type, sent } = pageDraft([])
  type([
    { domain: ' Git.Lingyu.org.cn. ', ips: '10.10.10.107， 10.10.10.107', note: ' Gitea ' },
    { domain: '', ips: '', note: '' },
    { domain: '.Home.Example.com', ips: '192.168.1.20 192.168.1.21', note: '' },
  ])
  assert.equal(localDnsProblem(d.draft.value.localDns), '')
  await d.commit()
  const body = JSON.parse(JSON.stringify(sent()))
  assert.deepEqual(body, {
    localDns: [
      { domain: 'git.lingyu.org.cn', ips: ['10.10.10.107'], note: 'Gitea' },
      { domain: '*.home.example.com', ips: ['192.168.1.20', '192.168.1.21'], note: '' },
    ],
  })
  for (const r of body.localDns)
    assert.deepEqual(Object.keys(r), ['domain', 'ips', 'note'])
  // a cleared list is sent as [] (clears the stored records)
  const p = pageDraft([{ domain: 'git.x.com', ips: ['10.0.0.1'], note: '' }])
  p.type([])
  await p.d.commit()
  assert.deepEqual(p.sent(), { localDns: [] })
})
