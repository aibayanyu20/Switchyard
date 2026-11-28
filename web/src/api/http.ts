import type { ApiErrorBody, ApplyResult } from './types'

export class ApiError extends Error {
  readonly status: number
  readonly problems: string[]

  constructor(status: number, message: string, problems: string[] = []) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.problems = problems
  }
}

export interface RequestOptions {
  /** Do not show the global error notification (caller handles it). */
  silent?: boolean
  /** Do not redirect to /login on 401 (used by auth endpoints). */
  noAuthRedirect?: boolean
}

interface HttpHooks {
  onUnauthorized: () => void
  onError: (err: ApiError) => void
  onApply: (apply: ApplyResult) => void
}

const hooks: HttpHooks = {
  onUnauthorized: () => {
    if (location.pathname !== '/login')
      location.assign('/login')
  },
  onError: () => {},
  onApply: () => {},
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
    if (!opts.silent)
      hooks.onError(err)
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

  if (!res.ok) {
    const err = isErrorBody(data)
      ? new ApiError(res.status, data.error, data.problems ?? [])
      : new ApiError(res.status, `请求失败（HTTP ${res.status}）`)
    if (res.status === 401 && !opts.noAuthRedirect) {
      hooks.onUnauthorized()
      throw err
    }
    if (!opts.silent)
      hooks.onError(err)
    throw err
  }

  if (data && typeof data === 'object' && 'apply' in data) {
    const apply = (data as { apply: unknown }).apply
    if (isApplyResult(apply))
      hooks.onApply(apply)
  }
  return data as T
}

export const http = {
  get: <T>(path: string, opts?: RequestOptions) => request<T>('GET', path, undefined, opts),
  post: <T>(path: string, body?: unknown, opts?: RequestOptions) => request<T>('POST', path, body ?? {}, opts),
  put: <T>(path: string, body: unknown, opts?: RequestOptions) => request<T>('PUT', path, body, opts),
  del: <T>(path: string, opts?: RequestOptions) => request<T>('DELETE', path, undefined, opts),
}
