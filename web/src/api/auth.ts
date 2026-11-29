import type { AuthState } from './types'
import { http } from './http'

// v0.8 auth endpoints (docs/API.md §auth). Every call opts out of the global 401 → /login
// redirect and the error toast: the auth pages show their own inline errors.
const quiet = { noAuthRedirect: true } as const
const silent = { ...quiet, silent: true } as const

export const authApi = {
  state: () => http.get<AuthState>('/auth/state', quiet),
  setupCheck: (token: string) => http.post<{ valid: boolean, expired: boolean }>('/auth/setup/check', { token }, silent),
  setup: (body: { username: string, password: string, token?: string }) => http.post<void>('/auth/setup', body, silent),
  /** an empty username sends the password only (the server then checks the password alone) */
  login: (username: string, password: string) => http.post<void>('/auth/login', username ? { username, password } : { password }, silent),
  /** 401 code wrong_password = the current password is wrong; any other 401 = the session is gone */
  changeAccount: (body: { old: string, username?: string, new?: string }) => http.post<void>('/auth/account', body, silent),
  logout: () => http.post<void>('/auth/logout', undefined, quiet),
}
