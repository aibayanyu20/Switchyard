import type { AuthState } from './types'
import { http } from './http'

const quiet = { noAuthRedirect: true } as const

export const authApi = {
  state: () => http.get<AuthState>('/auth/state', quiet),
  setup: (password: string) => http.post<void>('/auth/setup', { password }, quiet),
  login: (password: string) => http.post<void>('/auth/login', { password }, { ...quiet, silent: true }),
  logout: () => http.post<void>('/auth/logout', undefined, quiet),
  changePassword: (oldPassword: string, newPassword: string) =>
    http.post<void>('/auth/password', { old: oldPassword, new: newPassword }),
}
