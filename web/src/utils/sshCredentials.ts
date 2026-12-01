import type { Relay } from '../api/types.ts'
import type { SshForm } from './relay.ts'
import { emptySshForm } from './relay.ts'

/**
 * v0.18 inline SSH credentials (replaces the CredentialsPrompt modal): an action that came back
 * with credentials_required shows a small credentials form inside the panel / dialog itself.
 */

/** a fresh credentials form for one record (login user / method copied, secrets empty) */
export function credentialsFormFor(r: Pick<Relay, 'authType' | 'sshUser' | 'host'> | null): SshForm {
  const f = emptySshForm()
  if (r) {
    f.authType = r.authType
    f.sshUser = r.sshUser
    f.host = r.host
  }
  return f
}

/** the secret for the chosen login method is filled in */
export function credentialsReady(f: Pick<SshForm, 'authType' | 'password' | 'privateKey'>): boolean {
  return f.authType === 'password' ? !!f.password : !!f.privateKey.trim()
}

/**
 * Next state of the inline ask after an attempt answered credentials_required. The error only
 * shows when the form was already open (the typed credentials were wrong); the first ask is quiet.
 */
export function askAgain(wasAsking: boolean, message: string): { asking: true, error: string } {
  return { asking: true, error: wasAsking ? message : '' }
}

/** one-line explanation above the form */
export function credentialsIntro(exit: boolean): string {
  return `面板没有保存这台${exit ? '服务器' : '中转机'}的 SSH 凭据，请再输入一次。`
}
