// Password / username helpers shared by the setup form and the account form. Pure.

export type Strength = 0 | 1 | 2 | 3

export const STRENGTH_LABELS: readonly string[] = ['太短', '弱', '还行', '强']

/** Same rule as the server (internal/api/auth.go). */
export const USERNAME_RE = /^[\w-]{3,32}$/
export const USERNAME_HINT = '3–32 位：字母、数字、- 或 _'
export const USERNAME_ERROR = '用户名需要 3–32 位，只能用字母、数字、- 或 _'

export function validUsername(s: string): boolean {
  return USERNAME_RE.test(s.trim())
}

function classes(pw: string): number {
  return [/[a-z]/, /[A-Z]/, /\d/, /[^a-z\d]/i].filter(re => re.test(pw)).length
}

/** 0 太短 (<8) · 1 弱 · 2 还行 (two classes, or ≥12) · 3 强 (≥12 with ≥3 classes) */
export function strength(pw: string): Strength {
  if (pw.length < 8)
    return 0
  const c = classes(pw)
  if (pw.length >= 12 && c >= 3)
    return 3
  if (c >= 2 || pw.length >= 12)
    return 2
  return 1
}

// no ambiguous 0 O 1 l I
const ALPHABET = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'

/** random password from crypto.getRandomValues (rejection sampling, no modulo bias) */
export function generatePassword(len = 16): string {
  const out: string[] = []
  const buf = new Uint8Array(len * 2)
  const limit = 256 - (256 % ALPHABET.length)
  while (out.length < len) {
    globalThis.crypto.getRandomValues(buf)
    for (const b of buf) {
      if (b < limit && out.length < len)
        out.push(ALPHABET[b % ALPHABET.length]!)
    }
  }
  return out.join('')
}
