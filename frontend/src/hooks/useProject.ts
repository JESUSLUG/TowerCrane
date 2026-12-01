import { useCallback, useEffect, useRef, useState } from 'react'
import { projectAPI, type Project } from '../api/projects'
import { apiError } from '../api/admin'

/**
 * Projects change rarely (an admin saves settings, or a new commit changes
 * project.yaml), so the last copy is kept in memory and localStorage and
 * shown at once; a fresh one is fetched in the background
 * (stale-while-revalidate), and Refresh fetches it again.
 */
const memory = new Map<string, Project>()
const PROJECT_PREFIX = 'towercrane:project:'
const LIST_KEY = 'towercrane:projects'

function read<T>(storageKey: string): T | null {
  try {
    const raw = localStorage.getItem(storageKey)
    return raw ? (JSON.parse(raw) as T) : null
  } catch {
    return null
  }
}

function write(storageKey: string, value: unknown) {
  try {
    localStorage.setItem(storageKey, JSON.stringify(value))
  } catch {
    // Storage full or blocked: the in-memory copy is enough.
  }
}

function readProject(id: string): Project | null {
  const hit = memory.get(id)
  if (hit) return hit
  const stored = read<Project>(PROJECT_PREFIX + id)
  if (stored) memory.set(id, stored)
  return stored
}

/** Saves a project everywhere it is cached (after a fetch or an update). */
export function rememberProject(p: Project) {
  memory.set(p.id, p)
  write(PROJECT_PREFIX + p.id, p)
  const list = read<Project[]>(LIST_KEY)
  if (list) write(LIST_KEY, list.map((x) => (x.id === p.id ? p : x)))
}

/** Drops a deleted project from every cache. */
export function forgetProject(id: string) {
  memory.delete(id)
  try {
    localStorage.removeItem(PROJECT_PREFIX + id)
  } catch {
    // nothing persisted
  }
  const list = read<Project[]>(LIST_KEY)
  if (list) write(LIST_KEY, list.filter((x) => x.id !== id))
}

/** Forgets every cached project (on logout: another user may sign in next). */
export function clearProjectCache() {
  memory.clear()
  try {
    for (const k of Object.keys(localStorage)) {
      if (k.startsWith(PROJECT_PREFIX) || k === LIST_KEY) localStorage.removeItem(k)
    }
  } catch {
    // storage unavailable: nothing persisted
  }
}

/** One project: cached copy at once, fresh copy in the background. */
export function useProject(id: string) {
  const [project, setProjectState] = useState<Project | null>(() => readProject(id))
  const [error, setError] = useState<string | null>(null)
  const latestId = useRef(id)

  const reload = useCallback(() => {
    latestId.current = id
    projectAPI
      .get(id)
      .then((fresh) => {
        rememberProject(fresh)
        if (latestId.current !== id) return
        setProjectState(fresh)
        setError(null)
      })
      .catch((err) => {
        if (latestId.current !== id) return
        // A project that no longer exists must not stay cached.
        if ((err as { response?: { status?: number } })?.response?.status === 404) {
          forgetProject(id)
          setProjectState(null)
        }
        setError(apiError(err, 'Failed to load the project'))
      })
  }, [id])

  useEffect(() => {
    setProjectState(readProject(id))
    setError(null)
    reload()
  }, [id, reload])

  /** Use after an update (settings saved, account authorized): shows and caches it. */
  const setProject = useCallback((p: Project) => {
    rememberProject(p)
    setProjectState(p)
  }, [])

  return { project, error, reload, setProject }
}

/** Every project: cached list at once, fresh list in the background. Also warms each project's cache. */
export function useProjects() {
  const [projects, setProjects] = useState<Project[] | null>(() => read<Project[]>(LIST_KEY))
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    projectAPI
      .list()
      .then((fresh) => {
        write(LIST_KEY, fresh)
        for (const p of fresh) {
          memory.set(p.id, p)
          write(PROJECT_PREFIX + p.id, p)
        }
        setProjects(fresh)
        setError(null)
      })
      .catch((err) => setError(apiError(err, 'Failed to load projects')))
  }, [])

  return { projects, error }
}
