import type { AuthState } from '@/api/types'
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { authApi } from '@/api'

export const useAuthStore = defineStore('auth', () => {
  const state = ref<AuthState | null>(null)

  async function refresh(): Promise<AuthState> {
    state.value = await authApi.state()
    return state.value
  }

  async function ensure(): Promise<AuthState> {
    return state.value ?? refresh()
  }

  async function login(password: string) {
    await authApi.login(password)
    state.value = { setup: true, loggedIn: true }
  }

  async function setup(password: string) {
    await authApi.setup(password)
    state.value = { setup: true, loggedIn: true }
  }

  async function logout() {
    try {
      await authApi.logout()
    }
    finally {
      state.value = state.value ? { ...state.value, loggedIn: false } : null
    }
  }

  function markLoggedOut() {
    if (state.value)
      state.value = { ...state.value, loggedIn: false }
  }

  return { state, refresh, ensure, login, setup, logout, markLoggedOut }
})
