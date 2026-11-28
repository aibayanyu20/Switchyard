export type LatencyLevel = 'good' | 'fair' | 'bad' | 'timeout' | 'none'

export function latencyLevel(ms: number | null | undefined): LatencyLevel {
  if (ms === null || ms === undefined)
    return 'none'
  if (ms < 0)
    return 'timeout'
  if (ms < 100)
    return 'good'
  if (ms < 250)
    return 'fair'
  return 'bad'
}

export function latencyText(ms: number | null | undefined): string {
  if (ms === null || ms === undefined)
    return '—'
  if (ms < 0)
    return '超时'
  return `${ms} ms`
}

const dtf = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
})

export function formatTime(iso: string | null | undefined): string {
  if (!iso)
    return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000)
    return '—'
  return dtf.format(d)
}

export function hostPort(host: string, port: number): string {
  return host.includes(':') && !host.startsWith('[') ? `[${host}]:${port}` : `${host}:${port}`
}
