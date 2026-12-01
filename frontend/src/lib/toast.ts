import type { ReactNode } from 'react'
import { create } from 'zustand'

/**
 * Short-lived feedback for an action ("Plan started", "Couldn't delete...").
 * Use it for the result of something the user just did; keep <Alert> for
 * state that belongs to the page (a load error, a missing integration).
 */
export type ToastTone = 'success' | 'error' | 'info'

export interface ToastAction {
  label: string
  onClick: () => void
}

export interface ToastItem {
  id: number
  tone: ToastTone
  message: ReactNode
  title?: string
  action?: ToastAction
  /** Milliseconds before it hides itself; 0 keeps it until closed. */
  duration: number
}

interface ToastOptions {
  title?: string
  action?: ToastAction
  duration?: number
}

interface ToastState {
  toasts: ToastItem[]
  push: (tone: ToastTone, message: ReactNode, options?: ToastOptions) => number
  dismiss: (id: number) => void
}

const defaultDuration: Record<ToastTone, number> = { success: 5000, info: 6000, error: 10000 }
const MAX_TOASTS = 4
let nextId = 1

export const useToastStore = create<ToastState>((set) => ({
  toasts: [],
  push: (tone, message, options = {}) => {
    const id = nextId++
    const item: ToastItem = { id, tone, message, duration: options.duration ?? defaultDuration[tone], ...options }
    set((s) => ({ toasts: [...s.toasts, item].slice(-MAX_TOASTS) }))
    return id
  },
  dismiss: (id) => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),
}))

const push = (tone: ToastTone) => (message: ReactNode, options?: ToastOptions) =>
  useToastStore.getState().push(tone, message, options)

export const toast = {
  success: push('success'),
  error: push('error'),
  info: push('info'),
  dismiss: (id: number) => useToastStore.getState().dismiss(id),
}
