import axios from 'axios'
import { useMemo, useSyncExternalStore } from 'react'
import { splitInstance } from '../components/InstanceName'
import { API_URL } from './url'

/**
 * An admin's emergency stop: nothing is applied or destroyed in an
 * Application or a group until an admin unlocks it.
 */
export interface Lock {
  scope: 'application' | 'group'
  /** Instance name ("app@group") or group name. */
  name: string
  reason: string
  created_by: string
  created_at: string
}

export type LockTarget = Pick<Lock, 'scope' | 'name'>

const headers = () => ({ Authorization: `Bearer ${localStorage.getItem('auth_token')}` })
const url = (projectId: string, t: LockTarget) => `${API_URL}/projects/${projectId}/locks/${t.scope}/${encodeURIComponent(t.name)}`

export const lockAPI = {
  async lock(projectId: string, target: LockTarget, reason: string): Promise<void> {
    await axios.put(url(projectId, target), { reason }, { headers: headers() })
    await reloadLocks(projectId)
  },
  async unlock(projectId: string, target: LockTarget): Promise<void> {
    await axios.delete(url(projectId, target), { headers: headers() })
    await reloadLocks(projectId)
  },
}

// One copy per project, shared by everything on the page that shows a lock.
const NONE: Lock[] = []
const cache = new Map<string, Lock[]>()
const watchers = new Map<string, Set<() => void>>()

/** Reads a project's locks again. A failure keeps what was known. */
export async function reloadLocks(projectId: string) {
  try {
    const res = await axios.get(`${API_URL}/projects/${projectId}/locks`, { headers: headers() })
    const next: Lock[] = res.data.locks ?? NONE
    if (JSON.stringify(next) === JSON.stringify(cache.get(projectId) ?? NONE)) return
    cache.set(projectId, next)
    watchers.get(projectId)?.forEach((notify) => notify())
  } catch {
    // the server refuses what is locked anyway
  }
}

const REFRESH_MS = 15_000

function watch(projectId: string, notify: () => void) {
  if (!projectId) return () => undefined
  const set = watchers.get(projectId) ?? new Set()
  watchers.set(projectId, set)
  set.add(notify)
  // The first one watching starts the polling; the last one stops it.
  if (set.size === 1) {
    reloadLocks(projectId)
    timers.set(projectId, setInterval(() => reloadLocks(projectId), REFRESH_MS))
  }
  return () => {
    set.delete(notify)
    if (set.size > 0) return
    clearInterval(timers.get(projectId))
    timers.delete(projectId)
  }
}
const timers = new Map<string, ReturnType<typeof setInterval>>()

/** The locks of a project, and which one holds an Application or a group. */
export function useLocks(projectId: string) {
  const subscribe = useMemo(() => (notify: () => void) => watch(projectId, notify), [projectId])
  const locks = useSyncExternalStore(subscribe, () => cache.get(projectId) ?? NONE)
  return useMemo(() => {
    const ofGroup = (name?: string) => locks.find((l) => l.scope === 'group' && l.name === name)
    return {
      locks,
      ofGroup,
      /** Its group's lock counts too (and is the one shown). */
      ofApp: (name: string) => ofGroup(splitInstance(name).group) ?? locks.find((l) => l.scope === 'application' && l.name === name),
    }
  }, [locks])
}
