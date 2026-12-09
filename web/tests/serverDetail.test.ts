import type { RelayJobStep } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import { followOutside, jobLine, jobLineShort, jobVerb, missedFinish, protocolsSnapshot, protocolsUpdateBody, sectionFromQuery, serverDeployLabel, serverDetailLocation, serverJobTitle, serverTestMessage, serverTestOk } from '../src/utils/serverDetail.ts'

const exitInbound = [{ key: 'a' }] as any

test('server page: card actions open the right section', () => {
  assert.deepEqual(serverDetailLocation(7), { name: 'server', params: { id: '7' }, query: {} })
  assert.deepEqual(serverDetailLocation(7, 'info').query, { section: 'info' })
  assert.deepEqual(serverDetailLocation(7, 'share').query, { section: 'protocols' })
  assert.deepEqual(serverDetailLocation(7, 'protocols').query, { section: 'protocols', edit: 'protocols' })
  assert.deepEqual(serverDetailLocation(7, 'nodes').query, { section: 'relay', pick: 'nodes' })
  assert.equal(sectionFromQuery('info'), 'info')
  assert.equal(sectionFromQuery(['relay']), 'relay')
  assert.equal(sectionFromQuery('jobs'), null)
  assert.equal(sectionFromQuery(undefined), null)
})

test('server page: deploy button and job titles', () => {
  assert.equal(serverDeployLabel({ deployedAt: '', inbounds: exitInbound } as any), '继续部署')
  assert.equal(serverDeployLabel({ deployedAt: '', inbounds: [] } as any), '部署')
  assert.equal(serverDeployLabel({ deployedAt: 'x', pendingDeploy: true, upgradeAvailable: true } as any), '立即部署')
  assert.equal(serverDeployLabel({ deployedAt: 'x', upgradeAvailable: true } as any), '升级')
  assert.equal(serverDeployLabel({ deployedAt: 'x' } as any), '重新部署')
  assert.equal(serverJobTitle({ deployedAt: 'x' } as any, 'uninstall'), '卸载服务')
  assert.equal(serverJobTitle({ deployedAt: 'x' } as any, 'deploy', true), '接管旧安装')
  assert.equal(serverJobTitle({ deployedAt: '' } as any, 'deploy'), '部署')
  assert.equal(serverJobTitle({ deployedAt: 'x', pendingDeploy: true } as any, 'deploy'), '部署改动')
})

test('server page: 检测 message', () => {
  const tcpOk = { ok: true, error: '' }
  const tcpBad = { ok: false, error: 'refused' }
  const delay = { ok: false, error: 'timeout', latencyMs: 0 } as any
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ delayMs: 10 }, { delayMs: 20 }] } as any), { type: 'success', text: '服务器正常：2/2 个协议可用' })
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ delayMs: 10 }, { delayMs: -1 }] } as any), { type: 'warning', text: '部分可用：1/2 个协议可用' })
  // a failed UDP-only protocol names the UDP port to open
  const ibs = [{ key: 'r', label: 'VLESS Reality', port: 443, l4: ['tcp'] }, { key: 'h', label: 'Hysteria2', port: 443, l4: ['udp'] }] as any
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ key: 'r', delayMs: 10 }, { key: 'h', delayMs: -1, error: 'delay test "node-1": Timeout' }] } as any, ibs).text, '部分可用：1/2 个协议可用。Hysteria2 只走 UDP，请确认安全组/防火墙（或端口映射）放行了 UDP 443')
  // not a timeout (certificate…): no firewall advice
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ key: 'r', delayMs: 10 }, { key: 'h', delayMs: -1, error: 'tls: certificate expired' }] } as any, ibs).text, '部分可用：1/2 个协议可用')
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ key: 'r', delayMs: -1 }, { key: 'h', delayMs: 10 }] } as any, ibs).text, '部分可用：1/2 个协议可用')
  assert.deepEqual(serverTestMessage({ tcp: tcpBad, delay, inbounds: [{ delayMs: -1, error: 'eof' }] } as any), { type: 'error', text: '连不上：eof' })
  assert.deepEqual(serverTestMessage({ tcp: tcpBad, delay, inbounds: [] } as any), { type: 'error', text: '连不上中转机：refused' })
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay: { ok: true, latencyMs: 88 }, inbounds: [] } as any), { type: 'success', text: '中转机正常：经中转 88 ms' })
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [] } as any), { type: 'warning', text: '端口可连接，但经中转测速失败：timeout' })
  assert.equal(serverTestOk({ tcp: tcpBad, inbounds: [{ delayMs: 5 }] } as any), true)
  assert.equal(serverTestOk({ tcp: tcpBad, inbounds: [{ delayMs: -1 }] } as any), false)
})

test('server page: protocols editor dirty snapshot', () => {
  const a = protocolsSnapshot([{ protocol: 'vless', port: 443 }], true, false)
  assert.equal(a, protocolsSnapshot([{ protocol: 'vless', port: 443 }], true, false))
  assert.notEqual(a, protocolsSnapshot([{ protocol: 'vless', port: 8443 }], true, false))
  assert.notEqual(a, protocolsSnapshot([{ protocol: 'vless', port: 443 }], false, false))
  assert.notEqual(a, protocolsSnapshot([], true, false))
})

test('server page: protocols editor never reverts the 设置 card', () => {
  const specs = [{ protocol: 'vless', port: 443 }] as any
  // 设置 card turned firewallAuto off meanwhile; the editor still holds the old value → not sent
  assert.deepEqual(protocolsUpdateBody(specs, false, false, { firewallAuto: false, exitAllowPrivate: false }), { inbounds: specs })
  // the user changed it in the editor → sent
  assert.deepEqual(protocolsUpdateBody(specs, true, true, { firewallAuto: false, exitAllowPrivate: false }), { inbounds: specs, firewallAuto: true, exitAllowPrivate: true })
  assert.deepEqual(protocolsUpdateBody(specs, true, false, {}), { inbounds: specs })
  // untouched editor value follows the outside change, a touched one stays
  assert.equal(followOutside(true, true, false), false)
  assert.equal(followOutside(false, true, false), false)
  assert.equal(followOutside(false, false, true), true)
  assert.equal(followOutside(true, false, true), true)
})

test('wiring: review fixes stay in place', () => {
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  // RelayEditModal: refs used by the immediate watch are declared before it (no TDZ on mount)
  const relayEdit = src('components/relays/RelayEditModal.vue')
  for (const v of ['promptOpen', 'promptError', 'promptCreds'])
    assert.ok(relayEdit.indexOf(`const ${v} =`) < relayEdit.indexOf('watch(open,'), v)
  // query-only navigations (按顺序 / 按分组) keep the scroll position
  assert.match(src('router/index.ts'), /to\.path === from\.path \? false/)
  // phones: no dropdown inside PageHeader's ⋯ popover
  const page = src('views/ServerDetailView.vue')
  assert.match(page, /<a-dropdown v-if="!mobile"/)
  assert.match(page, /skip-text="取消"/)
})

test('wiring: 经过哪台中转 keeps 额外中转 (v0.31)', () => {
  const page = readFileSync(new URL('../src/views/ServerDetailView.vue', import.meta.url), 'utf8')
  // add / remove patch the whole list right away (no draft the 15 s re-poll could reset)
  assert.match(page, /patch\('extra', addExtraBody\(s\.value, Number\(v\)\)\)/)
  assert.match(page, /patch\('extra', removeExtraBody\(s\.value, id\)\)/)
  // the primary select sends viaRelayId only (the extras stay)
  assert.match(page, /patch\('via', \{ viaRelayId: v \? Number\(v\) : null \}\)/)
  // nodes are reloaded for every change that creates or deletes generated nodes
  const reload = page.match(/if \(([^)]*)\)\n\s*void nodesStore\.load\(\)/)?.[1] ?? ''
  for (const k of ['viaRelayId', 'viaExtraIds', 'keepDirect', 'roleRelay'])
    assert.ok(reload.includes(`'${k}' in body`), k)
  assert.match(page, /viaRelaysLabel\(s\)/)
  assert.match(page, /:options="viaOptions"/)
  // at 8 extras the text says it is full (not 「最多再加 8 台」)
  assert.match(page, /已经加满 \{\{ MAX_VIA_EXTRAS \}\} 台额外中转，不能再加了/)
  assert.doesNotMatch(page, /最多再加/)
})

test('job line: the current step only, then a short result (v0.32)', () => {
  const step = (title: string, status: RelayJobStep['status']): RelayJobStep => ({ id: title, title, status, message: '', log: '', progress: null, startedAt: null, endedAt: null, durationMs: 0 })
  const steps = [step('连接', 'done'), step('安装 sing-box', 'running'), step('启动服务', 'pending')]
  assert.equal(jobLine(null), null)
  assert.deepEqual(jobLine({ kind: 'deploy', status: 'running', steps, error: '' }), { tone: 'running', action: '查看进度', text: '正在部署：安装 sing-box…（2/3）' })
  // before the first step starts: the next pending one
  assert.equal(jobLine({ kind: 'uninstall', status: 'running', steps: [step('连接', 'pending')], error: '' })?.text, '正在卸载：连接…（1/1）')
  assert.equal(jobLine({ kind: 'deploy', status: 'running', steps: [], error: '' })?.text, '正在部署…')
  assert.deepEqual(jobLine({ kind: 'deploy', status: 'succeeded', steps: [step('连接', 'done')], error: '' }), { tone: 'ok', action: '查看详情', text: '部署成功' })
  assert.equal(jobLine({ kind: 'deploy', status: 'succeeded', steps: [step('放行防火墙', 'warn')], error: '' })?.tone, 'warn')
  assert.equal(jobLine({ kind: 'deploy', status: 'canceled', steps, error: '' })?.text, '已取消部署')
  assert.equal(jobLine({ kind: 'deploy', status: 'failed', steps, error: 'SSH 握手失败' })?.text, '部署失败：SSH 握手失败')
  assert.equal(jobLine({ kind: 'deploy', status: 'failed', steps: [step('上传', 'failed')], error: '' })?.text, '部署失败：上传没有完成')
  // the server's status message below already says why: not twice
  assert.equal(jobLine({ kind: 'deploy', status: 'failed', steps, error: 'SSH 握手失败' }, 'SSH 握手失败（检查地址和 SSH 端口）')?.text, '部署失败')
  // r14 the table's narrow name cell: step count only, no title or reason
  assert.equal(jobLineShort(null), '')
  assert.equal(jobLineShort({ kind: 'deploy', status: 'running', steps, error: '' }), '部署中 2/3')
  assert.equal(jobLineShort({ kind: 'uninstall', status: 'running', steps: [], error: '' }), '卸载中')
  assert.equal(jobLineShort({ kind: 'deploy', status: 'succeeded', steps: [step('放行防火墙', 'warn')], error: '' }), '部署完成 · 1 个提醒')
  assert.equal(jobLineShort({ kind: 'deploy', status: 'succeeded', steps, error: '' }), '部署成功')
  assert.equal(jobLineShort({ kind: 'deploy', status: 'canceled', steps, error: '' }), '已取消部署')
  assert.equal(jobLineShort({ kind: 'deploy', status: 'failed', steps, error: 'SSH 握手失败' }), '部署失败')
  assert.equal(jobVerb('suggest'), '检测节点')
})

test('wiring: deploy steps run in the progress dialog, cards show one line (v0.32)', () => {
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  // server page: the 部署 card has no inline steps, it opens ServerJobModal
  const section = src('components/servers/detail/ServerJobSection.vue')
  assert.doesNotMatch(section, /<RelayJobPanel|<DeployProgress/)
  assert.match(section, /<ServerJobModal\b/)
  assert.match(section, /<ServerJobLine :server="server" @open="show" \/>/)
  assert.match(section, /defineExpose\(\{ start, show, mode \}\)/)
  // the page still reads mode === 'run' and starts jobs through the section
  const page = src('views/ServerDetailView.vue')
  assert.match(page, /jobSection\?\.mode === 'run'/)
  assert.match(page, /jobSection\.value\?\.start\(kind, opts\)/)
  for (const id of ['deploy', 'protocols', 'relay', 'overview', 'settings', 'info'])
    assert.match(page, new RegExp(`id="sec-${id}"`), id)
  // 我的服务器: the card repeats no steps, one line + 「查看进度」 that opens the same dialog
  const card = src('components/servers/ServerCard.vue')
  assert.doesNotMatch(card, /DeployProgress|useRelayJob/)
  // (plain: one 20px line in the card's fixed status slot, no panel)
  assert.match(card, /<ServerJobLine :server="server" plain @open="\(id, k\) => emit\('job', id, k\)" \/>/)
  const list = src('views/ServersView.vue')
  assert.doesNotMatch(list, /RelayJobModal/)
  assert.match(list, /@job="\(id: string, kind: JobKind\) => showJob\(r, id, kind\)"/)
  assert.match(list, /<ServerJobModal [^>]*:job-id="jobId"/)
  // the dialog: one component for exits and relay-only records; a reopened job is attached, not restarted
  const modal = src('components/servers/ServerJobModal.vue')
  assert.match(modal, /:job-id="jobId"/)
  assert.match(modal, /:auto-start="!attached"/)
  assert.match(modal, /:exit="exit"/)
  // an attached job never flashes 「开始部署」 while its first poll runs
  assert.match(src('components/relays/RelayJobPanel.vue'), /!job && !currentJobId && !startError/)
  // the line itself: no step list
  const line = src('components/servers/ServerJobLine.vue')
  assert.doesNotMatch(line, /<DeployProgress|<ol/)
})

test('wiring: input groups are a-space-compact in the server pages (v0.32)', () => {
  const root = new URL('../src/', import.meta.url)
  const files = ['views/ServerDetailView.vue', 'views/ServersView.vue', 'components/servers/ServerJobModal.vue', 'components/servers/ServerJobLine.vue', 'components/servers/detail/ServerJobSection.vue', 'components/servers/detail/ProtocolsEditor.vue']
  const dir = new URL('components/servers/', root)
  for (const f of readdirSync(dir))
    if (f.endsWith('.vue'))
      files.push(`components/servers/${f}`)
  for (const f of files) {
    const s = readFileSync(new URL(f, root), 'utf8')
    assert.doesNotMatch(s, /addon-(?:before|after)|addon(?:Before|After)=/, f)
  }
  // input + button pairs
  assert.match(readFileSync(new URL('components/servers/AddServerWizard.vue', root), 'utf8'), /<a-space-compact class="w-full max-w-\[360px\]">\n\s*<a-input v-model:value="acmeEmail"/)
  assert.equal(readFileSync(new URL('components/servers/ProtocolCard.vue', root), 'utf8').match(/<a-space-compact class="w-\[340px\] max-w-full">\n\s*<a-auto-complete/g)?.length, 2)
})

test('job line: a finish cleared before the line polled it is fetched once (review)', () => {
  // the dialog's poller (or the list reload) refreshed the server first: activeJobId a → null
  assert.equal(missedFinish('a', null, null), 'a')
  assert.equal(missedFinish('a', undefined, 'old'), 'a')
  // the line saw it finish itself
  assert.equal(missedFinish('a', null, 'a'), null)
  // a new job (its own line), or no job before
  assert.equal(missedFinish('a', 'b', null), null)
  assert.equal(missedFinish(null, null, null), null)
  assert.equal(missedFinish(undefined, 'b', null), null)
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  const line = src('components/servers/ServerJobLine.vue')
  assert.match(line, /missedFinish\(prev, next, last\.value\?\.id\)/)
  assert.match(line, /relaysApi\.job\(id\)/)
  assert.match(src('composables/useRelayJob.ts'), /report: onFinished/)
})

test('job line: the kind is never guessed; 重试 repeats the shown job\'s kind (review)', () => {
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  const line = src('components/servers/ServerJobLine.vue')
  // the placeholder line (activeJobId set, first poll not answered) has no 「查看进度」
  assert.match(line, /<a-button v-if="shown" type="link"/)
  assert.doesNotMatch(line, /\?\? 'deploy'\)/)
  assert.match(line, /emit\('open', shown\.value\.id, shown\.value\.kind\)/)
  const panel = src('components/relays/RelayJobPanel.vue')
  assert.match(panel, /const runKind = computed<'deploy' \| 'uninstall'>\(\(\) => \(job\.value\?\.kind === 'deploy' \|\| job\.value\?\.kind === 'uninstall' \? job\.value\.kind : props\.kind\)\)/)
  assert.match(panel, /const res = runKind\.value === 'deploy'/)
  assert.doesNotMatch(panel, /props\.kind === 'deploy'/)
})
