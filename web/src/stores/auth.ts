import type { AuthState } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { authApi } from '@/api'
import { writeLastUser } from '@/utils/authFlow'

export interface SetupInput { username: string, password: string, token?: string }

export const useAuthStore = defineStore('auth', () => {
  const state = ref<AuthState | null>(null)
  const username = computed(() => state.value?.username || 'admin')

  async function refresh(): Promise<AuthState> {
    state.value = await authApi.state()
    return state.value
  }

  async function ensure(): Promise<AuthState> {
    return state.value ?? refresh()
  }

  /** login(username, password); login(password) still works (password only). */
  async function login(a: string, b?: string) {
    const [user, pw] = b === undefined ? ['', a] : [a.trim(), b]
    await authApi.login(user, pw)
    state.value = { setup: true, loggedIn: true, username: user || state.value?.username || 'admin' }
    writeLastUser(user)
    void refresh().then(st => writeLastUser(st.username)).catch(() => {})
  }

  /** setup({username, password, token?}); setup(password) still works (username admin). */
  async function setup(input: SetupInput | string) {
    const body = typeof input === 'string' ? { username: 'admin', password: input } : { ...input, username: input.username.trim() || 'admin' }
    if (!body.token)
      delete body.token
    await authApi.setup(body)
    state.value = { setup: true, loggedIn: true, username: body.username }
    // the login page prefills this after logout / session expiry
    writeLastUser(body.username)
  }

  function setupCheck(token: string) {
    return authApi.setupCheck(token)
  }

  /** POST /auth/account; 401 wrong_password is thrown (no logout redirect, no toast). */
  async function changeAccount(body: { old: string, username?: string, new?: string }) {
    await authApi.changeAccount(body)
    if (body.username) {
      if (state.value)
        state.value = { ...state.value, username: body.username.trim() }
      writeLastUser(body.username)
    }
  }

  async function logout() {
    writeLastUser(state.value?.username)
    try {
      await authApi.logout()
    }
    finally {
      state.value = state.value ? { ...state.value, loggedIn: false, username: undefined } : null
    }
  }

  function markLoggedOut() {
    writeLastUser(state.value?.username)
    if (state.value)
      state.value = { ...state.value, loggedIn: false }
  }

  return { state, username, refresh, ensure, login, setup, setupCheck, changeAccount, logout, markLoggedOut }
})
