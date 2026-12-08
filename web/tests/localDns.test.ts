// 本地解析 (v0.34): the pure helpers of utils/localDns.ts. The rules mirror the server's
// NormalizeLocalDNS (internal/model/localdns.go).
import type { LocalDnsRow } from '../src/utils/localDns.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  checkLocalDnsIp,
  checkLocalDnsRows,
  compactLocalDnsRows,
  LOCAL_DNS_MSG,
  localDnsProblem,
  localDnsRecords,
  localDnsRowEmpty,
  localDnsRows,
  MAX_LOCAL_DNS,
  normalizeLocalDnsDomain,
} from '../src/utils/localDns.ts'

const row = (domain: string, ips = '', note = ''): LocalDnsRow => ({ domain, ips, note })
const dom = (s: string) => normalizeLocalDnsDomain(s)

test('domain: canonical form', () => {
  for (const [typed, want] of [
    ['git.lingyu.org.cn', 'git.lingyu.org.cn'],
    ['  Git.Lingyu.ORG.cn. ', 'git.lingyu.org.cn'],
    ['https://Git.X.com:3000/a?b#c', 'git.x.com'],
    ['http://nas.home/', 'nas.home'],
    ['git.x.com:8443', 'git.x.com'],
    ['ssh://git@Git.X.com:2222/u/r.git', 'git.x.com'],
    ['例子.中国', 'xn--fsqu00a.xn--fiqs8s'],
    ['nas.home', 'nas.home'],
    ['*.home.example.com', '*.home.example.com'],
    ['.home.example.com', '*.home.example.com'],
    ['+.home.example.com', '*.home.example.com'],
    ['*.Example.COM.', '*.example.com'],
    ['a-b.example.com', 'a-b.example.com'],
    ['1.example.com', '1.example.com'],
  ] as const)
    assert.deepEqual(dom(typed), { domain: want, problem: '' }, typed)
  assert.deepEqual(dom('   '), { domain: '', problem: '' })
})

test('domain: problems', () => {
  for (const [typed, want] of [
    ['*example.com', LOCAL_DNS_MSG.wildcard],
    ['a.*.b', LOCAL_DNS_MSG.wildcard],
    ['git.*', LOCAL_DNS_MSG.wildcard],
    ['*', LOCAL_DNS_MSG.wildcard],
    ['*.com', LOCAL_DNS_MSG.wildcard],
    ['a+b.com', LOCAL_DNS_MSG.wildcard],
    ['nas', LOCAL_DNS_MSG.short],
    ['10.10.10.107', LOCAL_DNS_MSG.ipAsDomain],
    ['*.10.0.0.1', LOCAL_DNS_MSG.ipAsDomain],
    ['fd00::1', LOCAL_DNS_MSG.ipAsDomain],
    ['[::1]', LOCAL_DNS_MSG.ipAsDomain],
    ['nas.local', LOCAL_DNS_MSG.local],
    ['*.local', LOCAL_DNS_MSG.local],
    ['NAS.Local.', LOCAL_DNS_MSG.local],
    ['-a.com', LOCAL_DNS_MSG.domain],
    ['a-.com', LOCAL_DNS_MSG.domain],
    ['a.123', LOCAL_DNS_MSG.domain],
    ['a.99999999999999999999', LOCAL_DNS_MSG.domain],
    ['a_b.com', LOCAL_DNS_MSG.domain],
    ['a..com', LOCAL_DNS_MSG.domain],
    ['a b.com', LOCAL_DNS_MSG.domain],
    ['.', LOCAL_DNS_MSG.domain],
    [`${'a'.repeat(64)}.com`, LOCAL_DNS_MSG.domain],
    [`${'abcdefghi.'.repeat(25)}info`, LOCAL_DNS_MSG.domain], // 254 characters
  ] as const)
    assert.equal(dom(typed).problem, want, typed)
  // 253 characters at most, "*." included
  const name250 = `${'abcdefghi.'.repeat(24)}abcdefg.co`
  assert.equal(name250.length, 250)
  assert.equal(dom(name250).problem, '')
  assert.equal(dom(`*.${name250}`).problem, '')
  assert.equal(dom(`*.a.${name250}`).problem, LOCAL_DNS_MSG.domain)
})

test('ip: canonical IPv4 only, with the server\'s messages', () => {
  assert.deepEqual(checkLocalDnsIp(' 10.10.10.107 '), { ip: '10.10.10.107', problem: '' })
  assert.deepEqual(checkLocalDnsIp('::ffff:10.0.0.1'), { ip: '10.0.0.1', problem: '' })
  assert.deepEqual(checkLocalDnsIp('100.64.1.2'), { ip: '100.64.1.2', problem: '' })
  assert.equal(checkLocalDnsIp('10.0.0.0/24').problem, '「10.0.0.0/24」是网段，这里只能填一个 IP')
  assert.equal(checkLocalDnsIp('fd00::/64').problem, '「fd00::/64」是网段，这里只能填一个 IP')
  assert.equal(checkLocalDnsIp('abc/24').problem, 'IP「abc/24」格式不对（例如 192.168.1.10）')
  for (const bad of ['1.2.3', '256.1.1.1', '010.0.0.1', 'git.example.com', '10.0.0.1:80', 'fe80::1%eth0'])
    assert.equal(checkLocalDnsIp(bad).problem, `IP「${bad}」格式不对（例如 192.168.1.10）`, bad)
  assert.equal(checkLocalDnsIp('fd00::20').problem, '「fd00::20」是 IPv6 地址，暂时只支持 IPv4（例如 192.168.1.10）')
  for (const bad of ['0.0.0.0', '127.0.0.1', '127.1.2.3', '224.0.0.1', '239.255.255.250', '169.254.1.1', '240.0.0.1', '255.255.255.255'])
    assert.equal(checkLocalDnsIp(bad).problem, `IP「${bad}」不能用，填局域网里那台机器的 IP`, bad)
})

test('rows: half rows, empty rows, several IPs, note', () => {
  const [ok] = checkLocalDnsRows([row('Git.X.com', '10.0.0.1，10.0.0.2、10.0.0.1  10.0.0.3', ' Gitea ')])
  assert.equal(ok!.domain, 'git.x.com')
  assert.deepEqual(ok!.ips, ['10.0.0.1', '10.0.0.2', '10.0.0.3'])
  assert.equal(ok!.domainProblem + ok!.ipsProblem + ok!.noteProblem + ok!.warning, '')

  const [empty, noIp, noDomain, noteOnly] = checkLocalDnsRows([row(' ', ' ', ' '), row('git.x.com'), row('', '10.0.0.1'), row('', '', 'x')])
  assert.ok(empty!.empty)
  assert.equal(empty!.domainProblem + empty!.ipsProblem, '')
  assert.deepEqual([noIp!.ipsProblem, noIp!.ipsMissing, noIp!.domainProblem], [LOCAL_DNS_MSG.noIp, true, ''])
  assert.deepEqual([noDomain!.domainProblem, noDomain!.domainMissing, noDomain!.ipsProblem], [LOCAL_DNS_MSG.noDomain, true, ''])
  assert.ok(noteOnly!.domainMissing && noteOnly!.ipsMissing)

  // a wrong IP is a format problem, not 「还没填」
  const [badIp] = checkLocalDnsRows([row('git.x.com', '10.0.0.1, 999.1.1.1')])
  assert.equal(badIp!.ipsMissing, false)
  assert.match(badIp!.ipsProblem, /999\.1\.1\.1/)

  // 4 addresses at most (after dedupe)
  assert.equal(checkLocalDnsRows([row('a.com', '10.0.0.1 10.0.0.2 10.0.0.3 10.0.0.4 10.0.0.1')])[0]!.ipsProblem, '')
  assert.equal(checkLocalDnsRows([row('a.com', '10.0.0.1 10.0.0.2 10.0.0.3 10.0.0.4 10.0.0.5')])[0]!.ipsProblem, LOCAL_DNS_MSG.tooManyIps)

  // note: 200 characters (not UTF-16 units), one line
  assert.equal(checkLocalDnsRows([row('a.com', '10.0.0.1', '字'.repeat(200))])[0]!.noteProblem, '')
  assert.equal(checkLocalDnsRows([row('a.com', '10.0.0.1', '😀'.repeat(200))])[0]!.noteProblem, '')
  assert.equal(checkLocalDnsRows([row('a.com', '10.0.0.1', '字'.repeat(201))])[0]!.noteProblem, LOCAL_DNS_MSG.noteLong)
  for (const nl of ['a\nb', 'a\u0085b', 'a\u2028b', 'a\u2029b'])
    assert.equal(checkLocalDnsRows([row('a.com', '10.0.0.1', nl)])[0]!.noteProblem, LOCAL_DNS_MSG.noteLine, JSON.stringify(nl))
})

test('rows: duplicates are an error on every row, exact + wildcard are different names', () => {
  const c = checkLocalDnsRows([row('git.x.com', '10.0.0.1'), row('*.x.com', '10.0.0.2'), row('', '', ''), row('GIT.x.com.', '10.0.0.3'), row('x.com', '10.0.0.4')])
  assert.equal(c[0]!.domainProblem, '第 1、4 条都是「git.x.com」，删掉一条')
  assert.equal(c[3]!.domainProblem, c[0]!.domainProblem)
  assert.ok(c[0]!.duplicate && c[3]!.duplicate)
  assert.ok(!c[1]!.duplicate && !c[4]!.duplicate)
  assert.equal(localDnsProblem([row('git.x.com', '10.0.0.1'), row('git.x.com', '10.0.0.3')]), '第 1、2 条都是「git.x.com」，删掉一条')
  // .x.com and *.x.com are the same name
  assert.ok(checkLocalDnsRows([row('.x.com', '10.0.0.1'), row('*.x.com', '10.0.0.1')])[0]!.duplicate)
})

test('public address: a warning, not a problem', () => {
  const [c] = checkLocalDnsRows([row('git.x.com', '1.2.3.4, 10.0.0.1, 8.8.8.8')])
  assert.equal(c!.warning, '「git.x.com」指向的 1.2.3.4、8.8.8.8 不是局域网地址。如果那台机器在局域网里，改成它的内网 IP（通常 192.168.、10. 或 172.16–31. 开头）；故意的可以忽略。')
  assert.equal(localDnsProblem([row('git.x.com', '1.2.3.4')]), '')
  for (const lan of ['10.1.1.1', '172.16.0.1', '172.31.255.1', '192.168.1.10', '100.64.0.1', '100.127.1.1'])
    assert.equal(checkLocalDnsRows([row('a.com', lan)])[0]!.warning, '', lan)
  for (const pub of ['172.15.0.1', '172.32.0.1', '100.128.0.1', '192.169.0.1'])
    assert.notEqual(checkLocalDnsRows([row('a.com', pub)])[0]!.warning, '', pub)
})

test('localDnsProblem: first problem with its row, empty rows ignored, 200 at most', () => {
  assert.equal(localDnsProblem([]), '')
  assert.equal(localDnsProblem([row('', '', '')]), '')
  assert.equal(localDnsProblem([row('git.x.com', '10.0.0.1'), row('nas.local', '10.0.0.2')]), `第 2 条：${LOCAL_DNS_MSG.local}`)
  assert.equal(localDnsProblem([row('git.x.com')]), '第 1 条：还没填 IP')
  assert.equal(localDnsProblem([row('', '10.0.0.1')]), '第 1 条：还没填域名')
  assert.equal(localDnsProblem([row('10.0.0.1', 'git.x.com')]), `第 1 条：${LOCAL_DNS_MSG.ipAsDomain}`)
  assert.equal(localDnsProblem([row('git.x.com', 'fd00::1')]), '第 1 条：「fd00::1」是 IPv6 地址，暂时只支持 IPv4（例如 192.168.1.10）')
  const many = Array.from({ length: MAX_LOCAL_DNS }, (_, i) => row(`h${i}.home`, '10.0.0.1'))
  assert.equal(localDnsProblem(many), '')
  assert.equal(localDnsProblem([...many, row('h200.home', '10.0.0.1')]), LOCAL_DNS_MSG.tooMany)
  assert.equal(localDnsProblem([...many, row('', '', '')]), '')
})

test('rows ⇄ records: round trip, canonical payload, input kept as typed', () => {
  const stored = [
    { domain: 'git.lingyu.org.cn', ips: ['10.10.10.107'], note: 'Gitea' },
    { domain: '*.home.example.com', ips: ['192.168.1.20', '192.168.1.21'], note: '' },
  ]
  const rows = localDnsRows(stored)
  assert.deepEqual(rows, [
    { domain: 'git.lingyu.org.cn', ips: '10.10.10.107', note: 'Gitea' },
    { domain: '*.home.example.com', ips: '192.168.1.20, 192.168.1.21', note: '' },
  ])
  assert.deepEqual(localDnsRecords(rows), stored)
  assert.deepEqual(localDnsRows(undefined), [])
  assert.deepEqual(localDnsRows(null), [])

  // the payload is canonical: lowercase, no trailing dot, wildcard spelled *., IPs deduped, note trimmed
  assert.deepEqual(localDnsRecords([row(' Git.Lingyu.org.cn. ', ' 10.10.10.107，10.10.10.107 ::ffff:10.0.0.1', '  Gitea  '), row('', '', ''), row('+.Home.Example.com', '192.168.1.20')]), [
    { domain: 'git.lingyu.org.cn', ips: ['10.10.10.107', '10.0.0.1'], note: 'Gitea' },
    { domain: '*.home.example.com', ips: ['192.168.1.20'], note: '' },
  ])
  // nothing typed is lost: a wrong value goes out as typed (the server reports it)
  assert.deepEqual(localDnsRecords([row('nas', '999.1.1.1')]), [{ domain: 'nas', ips: ['999.1.1.1'], note: '' }])

  // the draft keeps rows as typed, minus the fully empty ones
  assert.ok(localDnsRowEmpty(row(' ', '', '  ')))
  assert.ok(!localDnsRowEmpty(row('', '', 'x')))
  const typed = [{ ...row('Git.X.com ', '10.0.0.1'), key: 3 }, row('', ' ', '')]
  assert.deepEqual(compactLocalDnsRows(typed), [row('Git.X.com ', '10.0.0.1')])
})
