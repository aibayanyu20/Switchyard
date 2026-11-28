import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { test } from 'node:test'
import { mkdtempSync, readFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import {
  aptProxyScript,
  connectionStrings,
  DEFAULT_NO_PROXY,
  dockerProxyScript,
  encodeUserinfo,
  envExportBlock,
  isLoopbackListen,
  linuxPersistentScript,
  macosSocksScript,
  maskSnippet,
  PASSWORD_PLACEHOLDER,
  proxyHost,
  psQuote,
  shellQuote,
  systemdEscape,
  verifyCmd,
} from '../src/utils/device.ts'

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

// ---- environment snippets ----

const ep = (password: string) => ({ host: '192.168.10.2', port: 1080, username: 'dev-1', password })

/** Run a bash snippet with sudo stubbed out (runs the command as-is) and print selected variables. */
function runBash(script: string, vars: string[]): Record<string, string> {
  const prog = `sudo() { "$@"; }\n${script}\nfor v in ${vars.join(' ')}; do printf '%s=%s\\0' "$v" "\${!v}"; done`
  const out = execFileSync('bash', ['-c', prog], { env: { PATH: process.env.PATH } }).toString()
  const res: Record<string, string> = {}
  for (const kv of out.split('\0').filter(Boolean)) {
    const i = kv.indexOf('=')
    res[kv.slice(0, i)] = kv.slice(i + 1)
  }
  return res
}

const VARS = ['http_proxy', 'HTTPS_PROXY', 'all_proxy', 'ALL_PROXY', 'no_proxy', 'NO_PROXY']

test('env export block sets every variable to the exact URL', () => {
  for (const pass of nasty) {
    const s = connectionStrings('192.168.10.2', 1080, 'dev-1', pass)
    const block = envExportBlock(ep(pass))
    execFileSync('bash', ['-n', '-c', block])
    const got = runBash(block, VARS)
    assert.equal(got.http_proxy, s.http, pass)
    assert.equal(got.HTTPS_PROXY, s.http, pass)
    assert.equal(got.all_proxy, s.socks, pass)
    assert.equal(got.ALL_PROXY, s.socks, pass)
    assert.equal(got.no_proxy, DEFAULT_NO_PROXY.join(','))
    assert.equal(got.NO_PROXY, DEFAULT_NO_PROXY.join(','))
  }
})

test('linux persistent script writes a profile file that loads the same variables', () => {
  const dir = mkdtempSync(join(tmpdir(), 'sy-'))
  for (const pass of nasty) {
    const file = join(dir, 'switchyard-proxy.sh')
    const script = linuxPersistentScript(ep(pass), file)
    execFileSync('bash', ['-n', '-c', script])
    const got = runBash(script, VARS)
    const s = connectionStrings('192.168.10.2', 1080, 'dev-1', pass)
    assert.equal(got.http_proxy, s.http, pass)
    assert.equal(got.ALL_PROXY, s.socks, pass)
    // the file alone, in a fresh shell, gives the same result
    const again = runBash(`. ${shellQuote(file)}`, VARS)
    assert.equal(again.HTTPS_PROXY, s.http, pass)
  }
})

test('apt snippet writes a valid Acquire block', () => {
  const dir = mkdtempSync(join(tmpdir(), 'sy-'))
  const file = join(dir, '95proxy')
  const pass = "p\"a'$x"
  execFileSync('bash', ['-c', `sudo() { "$@"; }\n${aptProxyScript(ep(pass), file)}`])
  const http = connectionStrings('192.168.10.2', 1080, 'dev-1', pass).http
  assert.equal(readFileSync(file, 'utf8'), `Acquire::http::Proxy "${http}/";\nAcquire::https::Proxy "${http}/";\n`)
})

test('docker drop-in escapes % for systemd', () => {
  const dir = mkdtempSync(join(tmpdir(), 'sy-'))
  const pass = 'a@b:c%d'
  const script = dockerProxyScript(ep(pass), DEFAULT_NO_PROXY, dir)
  execFileSync('bash', ['-n', '-c', script])
  // run only the file-writing part (no systemctl)
  const writePart = script.split('\n').filter(l => !l.includes('systemctl')).join('\n')
  execFileSync('bash', ['-c', `sudo() { "$@"; }\n${writePart}`])
  const conf = readFileSync(join(dir, 'http-proxy.conf'), 'utf8')
  const http = connectionStrings('192.168.10.2', 1080, 'dev-1', pass).http
  const m = /Environment="HTTP_PROXY=(.*)"/.exec(conf)
  assert.ok(m)
  // systemd turns %% back into %
  assert.equal(m[1].replace(/%%/g, '%'), http)
  assert.doesNotMatch(m[1].replace(/%%/g, ''), /%/)
  assert.match(conf, /^\[Service\]/)
  assert.equal(systemdEscape('a%40b'), 'a%%40b')
})

test('macOS networksetup arguments survive shell quoting', () => {
  for (const pass of nasty) {
    const cmd = macosSocksScript(ep(pass), 'USB 10/100 LAN').split('\n')[0]
    execFileSync('bash', ['-n', '-c', cmd])
    assert.deepEqual(shellWords(cmd), ['-setsocksfirewallproxy', 'USB 10/100 LAN', '192.168.10.2', '1080', 'on', 'dev-1', pass], pass)
  }
})

test('psQuote doubles single quotes', () => {
  assert.equal(psQuote("a'b"), "'a''b'")
  assert.equal(psQuote('$env:x'), "'$env:x'")
})

test('verify command and masking', () => {
  const cmd = verifyCmd(ep('pw'), 'http')
  assert.deepEqual(shellWords(cmd), ['-sS', '-x', 'http://dev-1:pw@192.168.10.2:1080', 'https://www.cloudflare.com/cdn-cgi/trace'])
  const masked = maskSnippet(dockerProxyScript(ep(PASSWORD_PLACEHOLDER)), '***')
  assert.ok(masked.includes('dev-1:***@192.168.10.2:1080'))
  assert.ok(!masked.includes(PASSWORD_PLACEHOLDER))
})


test('isLoopbackListen spots listen addresses no VM can reach', () => {
  for (const h of ['127.0.0.1', '127.1.2.3', '::1', '[::1]', 'localhost', ' LOCALHOST '])
    assert.equal(isLoopbackListen(h), true, h)
  for (const h of ['0.0.0.0', '::', '', undefined, '10.10.10.20', '1270.0.0.1', '127.example.com'])
    assert.equal(isLoopbackListen(h), false, String(h))
})
