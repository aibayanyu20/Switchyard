// Maps a raw sing-box / apply error into one plain-language title with fix actions.
// Pure (unit-tested with node:test).

export type ApplyAction = 'mirror' | 'retry' | 'logs' | 'port' | 'proxyAll'

export interface MappedApplyError {
  title: string
  /** first meaningful line of the raw error (after noise is stripped) */
  reason?: string
  actions: ApplyAction[]
  /** the original text (shown under 「技术细节」) */
  raw: string
}

export const APPLY_ACTION_LABELS: Readonly<Record<ApplyAction, string>> = {
  mirror: '开启下载加速',
  retry: '重试',
  logs: '查看日志命令',
  port: '改端口',
  proxyAll: '改成全部走代理',
}

/** Navigation target for actions that just open a page (mirror / port); others are handled by the caller. */
export const APPLY_ACTION_ROUTES: Readonly<Partial<Record<ApplyAction, { path: string, query: Record<string, string> }>>> = {
  mirror: { path: '/system', query: { tab: 'advanced', focus: 'githubMirror' } },
  port: { path: '/system', query: { tab: 'general', focus: 'port' } },
}

/** ApplyResult.held / ConfigVersion.held: nothing is broken, the change only waits for a download */
export const HELD_TITLE = '改动已保存，规则集下载好后自动生效'
export const HELD_ACTIONS: readonly ApplyAction[] = ['mirror', 'retry']

export const LOGS_COMMAND = 'journalctl -u switchyard -n 100'

const NOISE = [/^\s*(?:WARN|INFO|DEBUG)\b/i, /deprecated/i]

/** raw without WARN / INFO / DEBUG / deprecation lines */
export function stripNoise(raw: string): string {
  return raw.split('\n').filter(l => l.trim() && !NOISE.some(re => re.test(l))).join('\n').trim()
}

function parsePort(s: string): string | null {
  const m = /:(\d{2,5})\b[^\n]*?(?:bind|address already in use)/i.exec(s)
    ?? /port\s+(\d{2,5})/i.exec(s)
  return m ? m[1]! : null
}

export function mapApplyError(raw: string): MappedApplyError {
  const text = stripNoise(raw ?? '')
  const low = text.toLowerCase()
  const reason = text.split('\n')[0] || undefined
  const out = (title: string, actions: ApplyAction[]): MappedApplyError => ({ title, reason, actions, raw: raw ?? '' })

  if (/rule-set|\.srs\b|geosite|geoip|context canceled/.test(low))
    return out('规则集下载失败：服务器连不上 GitHub', ['mirror', 'retry', 'proxyAll'])
  if (low.includes('did not answer within') || low.includes('clash api'))
    return out('代理服务没能启动', ['retry', 'logs'])
  if (low.includes('address already in use') || low.includes('bind:')) {
    const port = parsePort(text)
    return out(port ? `端口 ${port} 被其他程序占用` : '端口被其他程序占用', ['port'])
  }
  if (low.includes('permission denied') && /tun|nft/.test(low))
    return out('旁路由需要 root 权限', ['logs'])
  return out('配置没有生效', ['retry'])
}
