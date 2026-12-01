import assert from 'node:assert/strict'
import { test } from 'node:test'
import { envExportBlock, linuxPersistentScript, powershellEnv, powershellPersistent, verifyCmd } from '../src/utils/device.ts'
import { linuxGatewayCommands, macosGatewayCommands, windowsGatewayCommands, windowsGatewayUndo } from '../src/utils/gateway.ts'
import { buildMonacoTheme, clampHeight, guessSnippetLanguage, shouldUseMonaco } from '../src/utils/monaco.ts'

const ep = { host: '192.168.1.10', port: 1080, username: 'vm1', password: 'p@ss' }

test('clampHeight stays inside [minLines, maxLines] plus padding', () => {
  assert.equal(clampHeight(10, 19, 1, 16), 19 + 20)
  assert.equal(clampHeight(100, 19, 1, 16), 100)
  assert.equal(clampHeight(5000, 19, 1, 16), 16 * 19 + 20)
  assert.equal(clampHeight(0, 20, 10, 28), 220)
  assert.equal(clampHeight(Number.NaN, 20, 10, 28), 220)
  assert.equal(clampHeight(300.2, 20, 10, 28), 301)
})

test('guessSnippetLanguage on real snippet outputs', () => {
  assert.equal(guessSnippetLanguage(windowsGatewayCommands('192.168.1.2', '192.168.1.50')), 'bat')
  assert.equal(guessSnippetLanguage(windowsGatewayUndo()), 'bat')
  assert.equal(guessSnippetLanguage(macosGatewayCommands('192.168.1.2')), 'shell')
  assert.equal(guessSnippetLanguage(linuxGatewayCommands('192.168.1.2')), 'shell')
  assert.equal(guessSnippetLanguage(envExportBlock(ep)), 'shell')
  assert.equal(guessSnippetLanguage(linuxPersistentScript(ep)), 'shell')
  assert.equal(guessSnippetLanguage(verifyCmd(ep, 'socks')), 'shell')
  assert.equal(guessSnippetLanguage(powershellEnv(ep)), 'powershell')
  assert.equal(guessSnippetLanguage(powershellPersistent(ep)), 'powershell')
  assert.equal(guessSnippetLanguage(verifyCmd(ep, 'http').replace(/^curl /, 'curl.exe ')), 'powershell')
  assert.equal(guessSnippetLanguage(''), 'shell')
})

test('shouldUseMonaco matrix', () => {
  assert.equal(shouldUseMonaco({ readOnly: true, coarsePointer: false }), true)
  assert.equal(shouldUseMonaco({ readOnly: true, coarsePointer: true }), false)
  assert.equal(shouldUseMonaco({ readOnly: false, coarsePointer: false }), true)
  assert.equal(shouldUseMonaco({ readOnly: false, coarsePointer: true }), false)
})

test('buildMonacoTheme uses tokens, drops # in rules and falls back on bad vars', () => {
  const light = buildMonacoTheme({ '--sy-surface': ' #ABCDEF ', '--sy-accent': '#123', '--sy-fg': '' }, false)
  assert.equal(light.base, 'vs')
  assert.equal(light.inherit, true)
  assert.equal(light.colors['editor.background'], '#abcdef')
  assert.equal(light.colors['editor.foreground'], '#151b26') // empty → light fallback
  assert.equal(light.colors['editorCursor.foreground'], '#112233')
  assert.equal(light.colors['scrollbarSlider.background'], '#e2e7ee99')
  const key = light.rules.find(r => r.token === 'string.key.json')
  assert.equal(key?.foreground, '112233')
  // v0.16 YAML keys share the JSON key colour
  assert.equal(light.rules.find(r => r.token === 'type.yaml')?.foreground, '112233')
  assert.ok(light.rules.some(r => r.token === 'keyword.yaml') && light.rules.some(r => r.token === 'operators.yaml'))
  for (const r of light.rules)
    assert.ok(r.foreground && !r.foreground.startsWith('#'), r.token)

  const dark = buildMonacoTheme({ '--sy-surface': 'rgb(1, 2, 3)' }, true)
  assert.equal(dark.base, 'vs-dark')
  assert.equal(dark.colors['editor.background'], '#151c25')
  assert.equal(dark.colors['editorError.foreground'], '#f2817a')
})
