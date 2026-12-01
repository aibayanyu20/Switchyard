import type { ApiErrorBody, ApplyResult } from './types'

export class ApiError extends Error {
  readonly status: number
  readonly problems: string[]
  /** v0.7: machine-readable `code` of the error body ("" if none) */
  readonly code: string
  /** the whole parsed error body (relay endpoints add fields such as jobId / nodes) */
  readonly body: Record<string, unknown>
  /** v0.8: seconds from the Retry-After header (429), undefined when absent */
  readonly retryAfter?: number

  constructor(status: number, message: string, problems: string[] = [], body: Record<string, unknown> = {}, retryAfter?: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.problems = problems
    this.body = body
    this.code = typeof body.code === 'string' ? body.code : ''
    this.retryAfter = retryAfter
  }
}

export interface RequestOptions {
  /** Do not show the global error notification (caller handles it). */
  silent?: boolean
  /** Do not redirect to /login on 401 (used by auth endpoints). */
  noAuthRedirect?: boolean
  /** The caller reports success itself: skip the generic 「已应用」 toast (failures still show the banner). */
  quietApply?: boolean
}

interface HttpHooks {
  onUnauthorized: () => void
  onError: (err: ApiError) => void
  onApply: (apply: ApplyResult, opts: RequestOptions) => void
  /** v0.8: true while the app shows the offline screen (global error toasts are skipped) */
  isOffline: () => boolean
}

const hooks: HttpHooks = {
  onUnauthorized: () => {
    if (location.pathname !== '/login')
      location.assign('/login')
  },
  onError: () => {},
  onApply: () => {},
  isOffline: () => false,
}

// identical global error toasts within 3 s are shown once
const recent = new Map<string, number>()
function reportError(err: ApiError, opts: RequestOptions) {
  if (opts.silent || hooks.isOffline())
    return
  const key = `${err.message}\n${err.problems.join('\n')}`
  const now = Date.now()
  const last = recent.get(key)
  if (last !== undefined && now - last < 3000)
    return
  recent.set(key, now)
  if (recent.size > 50) {
    for (const [k, t] of recent) {
      if (now - t >= 3000)
        recent.delete(k)
    }
  }
  hooks.onError(err)
}

function parseRetryAfter(v: string | null): number | undefined {
  if (!v)
    return undefined
  const n = Number(v)
  if (Number.isFinite(n))
    return Math.max(1, Math.ceil(n))
  const t = Date.parse(v)
  return Number.isNaN(t) ? undefined : Math.max(1, Math.ceil((t - Date.now()) / 1000))
}

/** The session ended outside a request (the live socket closed with 4401): same as an HTTP 401. */
export function notifyUnauthorized(): void {
  hooks.onUnauthorized()
}

/** Wire UI side effects (router redirect, notifications, apply banner). */
export function configureHttp(h: Partial<HttpHooks>): void {
  Object.assign(hooks, h)
}

function isApplyResult(v: unknown): v is ApplyResult {
  return typeof v === 'object' && v !== null && 'ok' in v && 'status' in v
}

function isErrorBody(v: unknown): v is ApiErrorBody {
  return typeof v === 'object' && v !== null && typeof (v as ApiErrorBody).error === 'string'
}

/** the ApiError for a non-2xx response (reported / 401-redirected as the options say) */
function fail(res: Response, data: unknown, opts: RequestOptions): ApiError {
  const retryAfter = parseRetryAfter(res.headers.get('Retry-After'))
  const err = isErrorBody(data)
    ? new ApiError(res.status, data.error, data.problems ?? [], data as unknown as Record<string, unknown>, retryAfter)
    : new ApiError(res.status, `请求失败（HTTP ${res.status}）`, [], {}, retryAfter)
  if (res.status === 401 && !opts.noAuthRedirect)
    hooks.onUnauthorized()
  else
    reportError(err, opts)
  return err
}

function parseJson(text: string): unknown {
  if (!text)
    return undefined
  try {
    return JSON.parse(text)
  }
  catch {
    return undefined
  }
}

async function send(path: string, init: RequestInit, opts: RequestOptions): Promise<Response> {
  try {
    return await fetch(`/api${path}`, { credentials: 'same-origin', ...init })
  }
  catch (e) {
    const err = new ApiError(0, `网络错误：${e instanceof Error ? e.message : String(e)}`)
    reportError(err, opts)
    throw err
  }
}

/** POST multipart/form-data (file uploads); the answer is JSON. */
export async function postForm<T>(path: string, form: FormData, opts: RequestOptions = {}): Promise<T> {
  const res = await send(path, { method: 'POST', headers: { Accept: 'application/json' }, body: form }, opts)
  const data = parseJson(res.status === 204 ? '' : await res.text())
  if (!res.ok)
    throw fail(res, data, opts)
  return data as T
}

/** POST JSON, the answer is a file: its bytes and the Content-Disposition header ("" if none). */
export async function postForBlob(path: string, body: unknown, opts: RequestOptions = {}): Promise<{ blob: Blob, disposition: string }> {
  const res = await send(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Accept': 'application/octet-stream, application/json' },
    body: JSON.stringify(body ?? {}),
  }, opts)
  if (!res.ok)
    throw fail(res, parseJson(await res.text()), opts)
  return { blob: await res.blob(), disposition: res.headers.get('Content-Disposition') ?? '' }
}

export async function request<T>(
  method: 'GET' | 'POST' | 'PUT' | 'DELETE',
  path: string,
  body?: unknown,
  opts: RequestOptions = {},
): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api${path}`, {
      method,
      credentials: 'same-origin',
      headers: body !== undefined ? { 'Content-Type': 'application/json', 'Accept': 'application/json' } : { Accept: 'application/json' },
      body: body !== undefined ? JSON.stringify(body) : undefined,
    })
  }
  catch (e) {
    const err = new ApiError(0, `网络错误：${e instanceof Error ? e.message : String(e)}`)
    reportError(err, opts)
    throw err
  }

  const text = res.status === 204 ? '' : await res.text()
  let data: unknown
  if (text) {
    try {
      data = JSON.parse(text)
    }
    catch {
      data = undefined
    }
  }

  if (!res.ok)
    throw fail(res, data, opts)

  if (data && typeof data === 'object' && 'apply' in data) {
    const apply = (data as { apply: unknown }).apply
    if (isApplyResult(apply))
      hooks.onApply(apply, opts)
  }
  return data as T
}

export const http = {
  get: <T>(path: string, opts?: RequestOptions) => request<T>('GET', path, undefined, opts),
  post: <T>(path: string, body?: unknown, opts?: RequestOptions) => request<T>('POST', path, body ?? {}, opts),
  put: <T>(path: string, body: unknown, opts?: RequestOptions) => request<T>('PUT', path, body, opts),
  del: <T>(path: string, opts?: RequestOptions) => request<T>('DELETE', path, undefined, opts),
}
