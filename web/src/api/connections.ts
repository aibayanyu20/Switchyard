import type { ClosedConnList, ConnCloseResult, ConnDayPage, ConnHistory, ConnList, ConnRow, ConnSettings, ConnSortKey, RequestLogList, RequestLogResult, RequestLogRow } from './types'
import { http } from './http'

/**
 * v0.32 连接 page. The GETs are polled every 1-2 s while the page is visible: they never raise the
 * global error toast (`silent`); a failed poll leaves the last answer on screen.
 * Every GET /connections (without fast=0) renews the backend's 1 s poll lease; the other GETs keep
 * the request log / 已结束 recording on while the page is open.
 */
export interface ConnQuery {
  /** device id, or 'none' (no device) */
  device?: number | 'none'
  route?: string
  network?: 'tcp' | 'udp'
  q?: string
  sort?: ConnSortKey
  /** default desc */
  order?: 'asc' | 'desc'
  /** 0 = only totals, facets and top (the summary tiles) */
  limit?: number
  /** false = do not ask for the 1 s cadence */
  fast?: boolean
}

export interface ConnLogQuery {
  device?: number | 'none'
  route?: string
  q?: string
  /** only rows after this seq (newest first) */
  since?: number
  /** the epoch of the answer the rows came from (a restart → reset) */
  epoch?: string
  limit?: number
}

/** one page of a saved day (长期保存): never send an empty date (it is a 400 and switches to day mode) */
export interface ConnDayQuery {
  /** YYYY-MM-DD */
  date: string
  /** '' / absent = the newest rows */
  cursor?: string
  device?: number | 'none'
  route?: string
  network?: 'tcp' | 'udp'
  /** ≤ 200 bytes */
  q?: string
  /** default 200, max 1000 */
  limit?: number
}

function qs(p: Record<string, string | number | undefined>): string {
  const u = new URLSearchParams()
  for (const [k, v] of Object.entries(p)) {
    if (v !== undefined && v !== '')
      u.set(k, String(v))
  }
  const s = u.toString()
  return s ? `?${s}` : ''
}

export const connectionsApi = {
  list: (o: ConnQuery = {}) => http.get<ConnList>(`/connections${qs({ device: o.device, route: o.route, network: o.network, q: o.q, sort: o.sort, order: o.order, limit: o.limit, fast: o.fast === false ? 0 : undefined })}`, { silent: true }),
  closed: (o: ConnLogQuery = {}) => http.get<ClosedConnList>(`/connections/closed${qs({ device: o.device, route: o.route, q: o.q, since: o.since, epoch: o.epoch, limit: o.limit })}`, { silent: true }),
  clearClosed: () => http.del<{ cleared: number }>('/connections/closed'),
  log: (o: ConnLogQuery & { result?: RequestLogResult } = {}) => http.get<RequestLogList>(`/requests/log${qs({ result: o.result, device: o.device, route: o.route, q: o.q, since: o.since, epoch: o.epoch, limit: o.limit })}`, { silent: true }),
  clearLog: () => http.del<{ cleared: number }>('/requests/log'),
  /** 断开 one connection (the caller shows the outcome: silent) */
  close: (id: string) => http.del<{ closed: number }>(`/connections/${encodeURIComponent(id)}`, { silent: true }),
  /** 断开筛选出的全部: 1-500 ids */
  closeMany: (ids: string[]) => http.post<ConnCloseResult>('/connections/close', { ids }, { silent: true }),
  settings: () => http.get<ConnSettings>('/connections/settings', { silent: true }),
  /** any subset of the four settings; the answer is all four as stored */
  saveSettings: (s: Partial<ConnSettings>) => http.put<ConnSettings>('/connections/settings', s),
  /** 长期保存: state, usage, disk and the saved days (polled every 15 s) */
  history: () => http.get<ConnHistory>('/connections/history', { silent: true }),
  /** 清空历史 (no date: every file and the page's lists) or one day's files */
  clearHistory: (date?: string) => http.del<{ files: number, bytes: number }>(`/connections/history${qs({ date })}`),
  /** a saved day of 已结束 (static: not polled) */
  closedDay: (o: ConnDayQuery) => http.get<ConnDayPage<ConnRow>>(`/connections/closed${qs({ date: o.date, cursor: o.cursor, device: o.device, route: o.route, network: o.network, q: o.q, limit: o.limit })}`, { silent: true }),
  /** a saved day of 请求日志 (static: not polled) */
  logDay: (o: ConnDayQuery & { result?: RequestLogResult }) => http.get<ConnDayPage<RequestLogRow>>(`/requests/log${qs({ date: o.date, cursor: o.cursor, result: o.result, device: o.device, route: o.route, network: o.network, q: o.q, limit: o.limit })}`, { silent: true }),
}
