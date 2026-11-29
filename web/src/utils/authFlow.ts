// Pure auth-flow decisions (router guard, SetupView, login prefill). No imports: also
// loaded by node:test.

export interface AuthFlowState {
  setup: boolean
  loggedIn: boolean
  needsToken?: boolean
}

export interface GuardTarget {
  name?: string | symbol | null
  fullPath: string
  query: Record<string, unknown>
}

export type GuardResult =
  | true
  | { name: 'setup', query: { token?: string } }
  | { name: 'login', query: { redirect?: string } }
  | { name: 'overview' }

/** Where the router guard sends a navigation, given the auth state. */
export function authRedirect(st: AuthFlowState, to: GuardTarget): GuardResult {
  const token = typeof to.query.token === 'string' ? to.query.token : ''
  if (!st.setup) {
    if (to.name === 'setup')
      return true
    // keep ?token so a setup link opened at another path still works
    return { name: 'setup', query: token ? { token } : {} }
  }
  if (to.name === 'setup') {
    // the owner reopening their setup link: just go home
    if (st.loggedIn)
      return { name: 'overview' }
    // anonymous visitor with a token link: SetupView explains it was already set up
    return token ? true : { name: 'login', query: {} }
  }
  if (!st.loggedIn) {
    if (to.name === 'login')
      return true
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : {} }
  }
  if (to.name === 'login')
    return { name: 'overview' }
  return true
}

export type SetupView = 'checking' | 'need' | 'expired' | 'form' | 'claimed' | 'offline'

/** SetupView: what to show from /auth/state alone ('check' = ask the server about the token). */
export function setupViewFromState(st: AuthFlowState, token: string): SetupView | 'home' | 'login' | 'check' {
  if (st.setup) {
    if (st.loggedIn)
      return 'home'
    return token ? 'claimed' : 'login'
  }
  if (!st.needsToken)
    return 'form'
  return token ? 'check' : 'need'
}

/** SetupView: the view after POST /auth/setup/check. */
export function setupViewFromCheck(r: { valid: boolean, expired: boolean }): SetupView {
  return r.valid ? 'form' : r.expired ? 'expired' : 'need'
}

/**
 * SetupView: the view for a failed /auth/setup/check. 'throttled' = stay on 'need' and show
 * the Retry-After countdown (the token was not confirmed, so never show the form).
 */
export function setupViewFromCheckError(status: number): SetupView | 'throttled' {
  if (status === 409)
    return 'claimed'
  if (status === 0)
    return 'offline'
  if (status === 429)
    return 'throttled'
  return 'need'
}

/** AccountForm: a 401 from /auth/account means "wrong current password" only with that code. */
export function isWrongPassword(status: number, code: string): boolean {
  return status === 401 && code === 'wrong_password'
}

export const LAST_USER_KEY = 'sy-last-user'

/** login prefill: the last username used here, else admin */
export function readLastUser(storage: Pick<Storage, 'getItem'> | undefined = globalThis.localStorage): string {
  try {
    return storage?.getItem(LAST_USER_KEY)?.trim() || 'admin'
  }
  catch {
    return 'admin'
  }
}

export function writeLastUser(name: string | undefined, storage: Pick<Storage, 'setItem'> | undefined = globalThis.localStorage): void {
  const v = name?.trim()
  if (!v)
    return
  try {
    storage?.setItem(LAST_USER_KEY, v)
  }
  catch {}
}
