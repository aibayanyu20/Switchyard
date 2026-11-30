import type { BackupInspectResult, BackupLastRestore, BackupManifest, BackupRestoreResult } from '../src/api/types.ts'
import type { RestoreState } from '../src/utils/backup.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  BACKUP_MAX_BYTES,
  BACKUP_SEEN_KEY,
  backupError,
  backupTimeText,
  checkBackupFile,
  countParts,
  fallbackBackupName,
  filenameFromDisposition,
  fileSizeText,
  hasErrors,
  initialRestore,
  isAfterRestore,
  manifestRows,
  manifestSummary,
  pendingRestoreText,
  restartCommand,
  RESTORE_FAILED_WAIT_MS,
  RESTORE_MIN_WAIT_MS,
  RESTORE_NOTICE_MAX_AGE_MS,
  RESTORE_RESTART_TIMEOUT_MS,
  restoreFields,
  restoreNotice,
  restorePhaseText,
  restoreStep,
  setupFields,
  stamp,
  validateExport,
} from '../src/utils/backup.ts'

const manifest: BackupManifest = {
  format: 1,
  appVersion: 'v0.14.0',
  schema: 21,
  createdAt: new Date(2026, 10, 30, 9, 5).toISOString(),
  hostname: 'vps-tokyo',
  counts: { servers: 3, nodes: 12, devices: 5, subscribers: 2, externalSubs: 1, globalRules: 8 },
}
const okInspect: BackupInspectResult = { manifest, compatible: true, problem: '' }
const restarting: BackupRestoreResult = { restarting: true, mode: 'panel', message: '正在重启' }
const manual: BackupRestoreResult = { restarting: false, mode: 'manual', message: '请手动重启 Switchyard' }

function err(status: number, code = '', message = '') {
  return { status, code, message }
}

test('backupError: codes map to fields and Chinese text', () => {
  assert.deepEqual(backupError(err(403, 'bad_admin_password', 'x')), { field: 'adminPassword', text: '当前管理员密码不对' })
  assert.deepEqual(backupError(err(400, 'weak_password')), { field: 'password', text: '备份密码至少 8 位' })
  assert.deepEqual(backupError(err(400, 'bad_password')), { field: 'password', text: '密码不对，或者文件已损坏' })
  assert.equal(backupError(err(400, 'bad_file')).field, 'file')
  // too_new: the server's sentence names the version
  const tn = '这个备份来自更新的版本 v0.20.0，请先把本机升级到同版本或更新'
  assert.deepEqual(backupError(err(409, 'too_new', tn)), { field: 'file', text: tn })
  assert.match(backupError(err(409, 'too_new', 'backup too new')).text, /更新的版本/)
  assert.equal(backupError(err(403, 'token_expired')).field, 'token')
  assert.equal(backupError(err(403, 'token_invalid')).field, 'token')
  assert.match(backupError(err(0)).text, /连不上/)
  assert.match(backupError(err(413)).text, /512 MB/)
  assert.match(backupError({ ...err(429), retryAfter: 30 }).text, /30 秒/)
  assert.match(backupError(err(404)).text, /升级/)
  assert.deepEqual(backupError(err(500, '', '内部错误')), { field: 'general', text: '内部错误' })
  assert.match(backupError(err(500)).text, /HTTP 500/)
  assert.equal(backupError(err(400, 'token_first')).field, 'general')
  assert.match(backupError(err(409, 'applying')).text, /无法取消/)
})

test('request fields: credentials before the file', () => {
  // the file is appended after these; the server refuses a file that comes first
  assert.deepEqual(Object.keys(restoreFields('admin-pw', 'backup-pw', { keepLocal: true, keepAccount: false })), ['adminPassword', 'password', 'keepLocal', 'keepAccount'])
  assert.deepEqual(restoreFields('a', 'b', { keepLocal: true, keepAccount: false }), { adminPassword: 'a', password: 'b', keepLocal: '1', keepAccount: '0' })
  assert.deepEqual(Object.keys(setupFields('tok', 'pw')), ['token', 'password'])
})

test('pendingRestoreText', () => {
  const t = pendingRestoreText({ stagedAt: '2026-11-30T10:00:00Z', from: 'vps-tokyo', appVersion: 'v0.14.0', createdAt: manifest.createdAt })
  assert.equal(t.title, '已经准备好从 vps-tokyo 的备份恢复，重启 Switchyard 后生效')
  assert.match(t.detail, /备份时间 2026-11-30 09:05 · 版本 v0.14.0/)
  assert.match(pendingRestoreText(null).title, /另一台机器/)
})

test('validateExport', () => {
  const e = validateExport({ adminPassword: '', password: '', confirm: '' })
  assert.ok(e.adminPassword && e.password)
  assert.equal(e.confirm, '')
  assert.equal(validateExport({ adminPassword: 'a', password: 'short', confirm: 'short' }).password, '至少 8 位')
  assert.equal(validateExport({ adminPassword: 'a', password: 'longenough', confirm: 'other' }).confirm, '两次输入的密码不一样')
  const ok = validateExport({ adminPassword: 'a', password: 'longenough', confirm: 'longenough' })
  assert.equal(hasErrors(ok), false)
  assert.equal(hasErrors(e), true)
})

test('filenameFromDisposition', () => {
  assert.equal(filenameFromDisposition('attachment; filename="switchyard-backup-vps-20261130-0905.sybak"'), 'switchyard-backup-vps-20261130-0905.sybak')
  assert.equal(filenameFromDisposition('attachment; filename=plain.sybak'), 'plain.sybak')
  assert.equal(filenameFromDisposition('attachment; filename="a.sybak"; filename*=UTF-8\'\'%E6%9C%BA%E5%99%A8.sybak'), '机器.sybak')
  assert.equal(filenameFromDisposition('attachment; filename*="UTF-8\'\'x%20y.sybak"'), 'x y.sybak')
  // no directories
  assert.equal(filenameFromDisposition('attachment; filename="../../etc/evil.sybak"'), 'evil.sybak')
  assert.equal(filenameFromDisposition('attachment; filename="a\\\\b.sybak"'), 'b.sybak')
  // broken escapes fall back to filename=
  assert.equal(filenameFromDisposition('attachment; filename*=UTF-8\'\'%E6%ZZ; filename="ok.sybak"'), 'ok.sybak')
  assert.equal(filenameFromDisposition('attachment'), '')
  assert.equal(filenameFromDisposition(''), '')
  assert.equal(filenameFromDisposition(null), '')
})

test('fallback names and stamps', () => {
  const d = new Date(2026, 0, 2, 3, 4)
  assert.equal(stamp(d), '20260102-0304')
  assert.equal(fallbackBackupName(d), 'switchyard-backup-20260102-0304.sybak')
  assert.equal(fallbackBackupName(d, 'my host/1'), 'switchyard-backup-my-host-1-20260102-0304.sybak')
})

test('checkBackupFile / fileSizeText', () => {
  assert.equal(checkBackupFile(null), '请选择备份文件')
  assert.match(checkBackupFile({ name: 'a.sybak', size: 0 }), /空/)
  assert.match(checkBackupFile({ name: 'a.sybak', size: BACKUP_MAX_BYTES + 1 }), /512 MB/)
  assert.match(checkBackupFile({ name: 'a.zip', size: 10 }), /\.sybak/)
  assert.equal(checkBackupFile({ name: 'A.SYBAK', size: 10 }), '')
  assert.equal(fileSizeText(500), '500 B')
  assert.equal(fileSizeText(2048), '2 KB')
  assert.equal(fileSizeText(3.5 * 1024 * 1024), '3.5 MB')
})

test('manifest texts', () => {
  assert.deepEqual(countParts(manifest.counts), ['3 台服务器', '12 个节点', '5 台设备', '2 个订阅用户', '1 个外部订阅', '8 条全局规则'])
  assert.equal(countParts(undefined)[0], '0 台服务器')
  assert.equal(backupTimeText(manifest.createdAt), '2026-11-30 09:05')
  assert.equal(backupTimeText(''), '—')
  assert.equal(backupTimeText('garbage'), '—')
  assert.equal(manifestSummary(manifest), '来自 vps-tokyo（v0.14.0），2026-11-30 09:05 备份')
  const rows = manifestRows({ ...manifest, hostname: '' })
  assert.deepEqual(rows.map(r => r.label), ['来自', '版本', '备份时间', '内容'])
  assert.equal(rows[0]!.value, '未知机器')
  assert.match(rows[3]!.value, /3 台服务器 · 12 个节点/)
})

function inspected(): RestoreState {
  let s = restoreStep(initialRestore(), { type: 'inspect' })
  s = restoreStep(s, { type: 'inspected', result: okInspect })
  return s
}

test('restore flow: inspect → restore → restarting → back', () => {
  let s = restoreStep(initialRestore(), { type: 'inspect' })
  assert.equal(s.phase, 'inspecting')
  // a reset while busy is ignored
  assert.equal(restoreStep(s, { type: 'reset' }).phase, 'inspecting')
  s = restoreStep(s, { type: 'inspected', result: okInspect })
  assert.equal(s.phase, 'inspected')
  s = restoreStep(s, { type: 'restore' })
  assert.equal(s.phase, 'restoring')
  s = restoreStep(s, { type: 'accepted', result: restarting, now: 1000 })
  assert.equal(s.phase, 'restarting')
  assert.ok(isAfterRestore(s.phase))
  // the old process still answers, logged in: keep waiting
  s = restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: true }, now: 3000 })
  assert.equal(s.phase, 'restarting')
  assert.equal(restorePhaseText(s, { backupAccount: false }), '正在应用备份，马上重启…')
  // down
  s = restoreStep(s, { type: 'poll', state: null, now: 5000 })
  assert.equal(s.phase, 'restarting')
  assert.equal(s.sawDown, true)
  assert.equal(restorePhaseText(s, { backupAccount: false }), '正在重启…')
  // up again
  s = restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: false }, now: 9000 })
  assert.equal(s.phase, 'back')
  assert.match(restorePhaseText(s, { backupAccount: true }), /备份里的管理员账号/)
  assert.equal(restorePhaseText(s, { backupAccount: false }), '恢复完成，请重新登录')
  // a reset after the restore is ignored
  assert.equal(restoreStep(s, { type: 'reset' }).phase, 'back')
})

test('restore flow: a fresh process without a seen outage counts after the minimum wait', () => {
  let s = restoreStep(inspected(), { type: 'restore' })
  s = restoreStep(s, { type: 'accepted', result: restarting, now: 0 })
  // too soon: may still be the old process that already dropped the sessions
  s = restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: false }, now: RESTORE_MIN_WAIT_MS - 1 })
  assert.equal(s.phase, 'restarting')
  s = restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: false }, now: RESTORE_MIN_WAIT_MS })
  assert.equal(s.phase, 'back')
  // setup path: before the restore there was no admin (setup false) — never "back"
  let t = restoreStep(inspected(), { type: 'restore' })
  t = restoreStep(t, { type: 'accepted', result: restarting, now: 0 })
  t = restoreStep(t, { type: 'poll', state: { setup: false, loggedIn: false }, now: 10_000 })
  assert.equal(t.phase, 'restarting')
})

test('restore flow: first run back unclaimed = the restore failed', () => {
  let s = restoreStep(inspected(), { type: 'restore' })
  s = restoreStep(s, { type: 'accepted', result: restarting, now: 0 })
  s = restoreStep(s, { type: 'poll', state: null, now: 2000 })
  s = restoreStep(s, { type: 'poll', state: { setup: false, loggedIn: false }, now: 6000 })
  assert.equal(s.phase, 'failed')
  assert.ok(isAfterRestore(s.phase))
  assert.equal(restorePhaseText(s, { backupAccount: true }), '恢复没有成功，已回到初始状态')
  s = restoreStep(s, { type: 'failure', error: '恢复失败，已还原为恢复前的数据：x' })
  assert.equal(s.failure, '恢复失败，已还原为恢复前的数据：x')
  // nothing moves it on (the page reloads into a fresh setup)
  assert.equal(restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: false }, now: 9000 }).phase, 'failed')
  assert.equal(restoreStep(s, { type: 'reset' }).phase, 'failed')
  assert.equal(restoreStep(s, { type: 'cancelled' }).phase, 'failed')
  // a failure reason outside 'failed' is ignored
  assert.equal(restoreStep(initialRestore(), { type: 'failure', error: 'x' }).failure, '')
  // without a seen outage: only once the old process must be gone
  let t = restoreStep(inspected(), { type: 'restore' })
  t = restoreStep(t, { type: 'accepted', result: restarting, now: 0 })
  t = restoreStep(t, { type: 'poll', state: { setup: false, loggedIn: false }, now: RESTORE_FAILED_WAIT_MS - 1 })
  assert.equal(t.phase, 'restarting')
  t = restoreStep(t, { type: 'poll', state: { setup: false, loggedIn: false }, now: RESTORE_FAILED_WAIT_MS })
  assert.equal(t.phase, 'failed')
})

test('restore flow: cancelling a staged restore', () => {
  let s = restoreStep(inspected(), { type: 'restore' })
  // not while the request runs
  assert.equal(restoreStep(s, { type: 'cancelled' }).phase, 'restoring')
  s = restoreStep(s, { type: 'accepted', result: manual, now: 0 })
  assert.equal(s.phase, 'manual')
  assert.deepEqual(restoreStep(s, { type: 'cancelled' }), initialRestore())
  // a restart in progress cannot be cancelled from here
  const r = restoreStep(s, { type: 'restarted', now: 1 })
  assert.equal(restoreStep(r, { type: 'cancelled' }).phase, 'restarting')
})

test('restore flow: timeout and waiting again', () => {
  let s = restoreStep(inspected(), { type: 'restore' })
  s = restoreStep(s, { type: 'accepted', result: restarting, now: 0 })
  s = restoreStep(s, { type: 'poll', state: null, now: 1000 })
  s = restoreStep(s, { type: 'poll', state: null, now: RESTORE_RESTART_TIMEOUT_MS + 1 })
  assert.equal(s.phase, 'timeout')
  assert.match(restorePhaseText(s, { backupAccount: false }), /2 分钟/)
  // polls after the end are ignored
  assert.equal(restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: false }, now: 1 }).phase, 'timeout')
  s = restoreStep(s, { type: 'restarted', now: 200_000 })
  assert.equal(s.phase, 'restarting')
  assert.equal(s.sawDown, false)
  assert.equal(s.waitSince, 200_000)
  // the old process answering for too long also times out
  s = restoreStep(s, { type: 'poll', state: { setup: true, loggedIn: true }, now: 200_000 + RESTORE_RESTART_TIMEOUT_MS + 1 })
  assert.equal(s.phase, 'timeout')
})

test('restore flow: manual restart', () => {
  let s = restoreStep(inspected(), { type: 'restore' })
  s = restoreStep(s, { type: 'accepted', result: manual, now: 0 })
  assert.equal(s.phase, 'manual')
  assert.equal(restorePhaseText(s, { backupAccount: false }), '请手动重启 Switchyard')
  // polls do nothing until the user says it was restarted
  assert.equal(restoreStep(s, { type: 'poll', state: null, now: 1 }).phase, 'manual')
  s = restoreStep(s, { type: 'restarted', now: 50 })
  assert.equal(s.phase, 'restarting')
})

test('restore flow: errors', () => {
  // wrong password on inspect: back to the start, error on the password field
  let s = restoreStep(initialRestore(), { type: 'inspect' })
  s = restoreStep(s, { type: 'error', error: err(400, 'bad_password') })
  assert.equal(s.phase, 'idle')
  assert.equal(s.errorField, 'password')
  assert.equal(s.error, '密码不对，或者文件已损坏')
  // the next inspect clears it
  s = restoreStep(s, { type: 'inspect' })
  assert.equal(s.error, '')
  // a wrong admin password on restore keeps the manifest, error on that field
  let a = restoreStep(inspected(), { type: 'restore' })
  a = restoreStep(a, { type: 'error', error: err(403, 'bad_admin_password') })
  assert.equal(a.phase, 'inspected')
  assert.equal(a.errorField, 'adminPassword')
  assert.ok(a.inspect)
  // a server error on restore keeps the manifest so it can be retried
  let r = restoreStep(inspected(), { type: 'restore' })
  r = restoreStep(r, { type: 'error', error: err(500, '', '磁盘满了') })
  assert.equal(r.phase, 'inspected')
  assert.ok(r.inspect)
  assert.equal(r.error, '磁盘满了')
  // a too_new on restore drops it
  let t = restoreStep(inspected(), { type: 'restore' })
  t = restoreStep(t, { type: 'error', error: err(409, 'too_new') })
  assert.equal(t.phase, 'idle')
  assert.equal(t.inspect, null)
  // errors outside a request are ignored
  assert.equal(restoreStep(initialRestore(), { type: 'error', error: err(500) }).error, '')
})

test('restore flow: incompatible backups cannot be restored; reset clears', () => {
  let s = restoreStep(initialRestore(), { type: 'inspect' })
  s = restoreStep(s, { type: 'inspected', result: { manifest, compatible: false, problem: '数据库版本太新' } })
  assert.equal(restoreStep(s, { type: 'restore' }).phase, 'inspected')
  assert.deepEqual(restoreStep(s, { type: 'reset' }), initialRestore())
  // accepted without a restore request is ignored
  assert.equal(restoreStep(initialRestore(), { type: 'accepted', result: restarting, now: 0 }).phase, 'idle')
})

test('restartCommand', () => {
  assert.equal(restartCommand('docker'), 'docker compose restart')
  assert.equal(restartCommand('panel'), 'sudo systemctl restart switchyard')
  assert.equal(restartCommand('systemd-legacy'), 'sudo systemctl restart switchyard')
  assert.equal(restartCommand('manual'), '')
})

test('restoreNotice: once per restore, recent only', () => {
  const now = Date.parse('2026-11-30T12:00:00Z')
  const last: BackupLastRestore = { restoredAt: '2026-11-30T11:00:00Z', from: 'vps-tokyo', appVersion: 'v0.14.0', ok: true, error: '', rolledBack: false }
  assert.equal(BACKUP_SEEN_KEY, 'sy-backup-restore-seen')
  assert.deepEqual(restoreNotice(last, null, now), { ok: true, text: '已从 vps-tokyo 的备份恢复' })
  assert.equal(restoreNotice(last, last.restoredAt, now), null)
  assert.equal(restoreNotice({ ...last, restoredAt: '' }, null, now), null)
  assert.equal(restoreNotice(null, null, now), null)
  assert.equal(restoreNotice(last, null, Date.parse(last.restoredAt) + RESTORE_NOTICE_MAX_AGE_MS + 1), null)
  assert.deepEqual(
    restoreNotice({ ...last, ok: false, rolledBack: true, error: '数据库校验失败' }, 'older', now),
    { ok: false, text: '恢复失败，已回到原来的数据：数据库校验失败' },
  )
  assert.equal(restoreNotice({ ...last, from: '' }, null, now)?.text, '已从 另一台机器 的备份恢复')
})
