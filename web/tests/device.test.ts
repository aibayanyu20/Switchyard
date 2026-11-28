import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { test } from 'node:test'
import { connectionStrings, encodeUserinfo, proxyHost, shellQuote } from '../src/utils/device.ts'

/** Runs `bash -c 'set -- <cmd>; printf "%s\n" "$@"'`-style evaluation without executing the command. */
function shellWords(cmd: string): string[] {
  const out = execFileSync('bash', ['-c', `set -f; words() { printf '%s\\0' "$@"; }; eval "words \${CMD#* }"`], {
    env: { PATH: process.env.PATH, CMD: cmd },
  }).toString()
  return out.split('\0').filter(Boolean)
}

const nasty = ['plain', 'a$(id)&b*;c', "ab'cd", '!(x)*', 'p@ss:w/rd?#', '`id`', '"q"', '\\back', 'sp ace']

test('connection strings are bash-parseable and round-trip the password', () => {
  for (const pass of nasty) {
    const s = connectionStrings('proxy.example.com', 1080, 'dev-1', pass)
    for (const cmd of [s.exportCmd, s.curlCmd])
      execFileSync('bash', ['-n', '-c', cmd]) // throws on syntax error
    const exportWords = shellWords(s.exportCmd)
    assert.equal(exportWords.length, 1, pass)
    assert.equal(exportWords[0], `ALL_PROXY=${s.socks}`, pass)
    const curlWords = shellWords(s.curlCmd)
    assert.deepEqual(curlWords, ['-x', s.socks, 'https://ifconfig.me'], pass)
    const u = new URL(s.socks)
    assert.equal(decodeURIComponent(u.password), pass, pass)
    assert.equal(decodeURIComponent(u.username), 'dev-1')
    assert.doesNotMatch(s.socks, /[!'()*$&;`"\\ ]/, pass)
  }
})

test('encodeUserinfo', () => {
  const cases: [string, string][] = [
    ['abc', 'abc'],
    ["a!'()*b", 'a%21%27%28%29%2Ab'],
    ['a:b@c', 'a%3Ab%40c'],
  ]
  for (const [in_, want] of cases)
    assert.equal(encodeUserinfo(in_), want)
})

test('shellQuote', () => {
  const cases: [string, string][] = [
    ['abc', `'abc'`],
    ["a'b", `'a'\\''b'`],
    ['', `''`],
  ]
  for (const [in_, want] of cases)
    assert.equal(shellQuote(in_), want)
})

test('proxyHost', () => {
  const cases: [string | undefined, string | undefined, string | undefined, string][] = [
    ['proxy.example.com', '0.0.0.0', 'ui.local', 'proxy.example.com'],
    ['', '0.0.0.0', '192.168.1.5', '192.168.1.5'],
    ['', '::', '192.168.1.5', '192.168.1.5'],
    ['', '[::]', 'ui.local', 'ui.local'],
    ['', '10.0.0.2', 'ui.local', '10.0.0.2'],
    ['', '', '', '<服务器地址>'],
    [undefined, undefined, 'ui.local', 'ui.local'],
  ]
  for (const [pub, listen, page, want] of cases)
    assert.equal(proxyHost(pub, listen, page), want, `${pub}|${listen}|${page}`)
})

test('IPv6 host is bracketed', () => {
  assert.equal(connectionStrings('fd00::1', 1080, 'u', 'p').endpoint, '[fd00::1]:1080')
})
