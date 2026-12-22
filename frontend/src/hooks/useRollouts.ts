import { useCallback, useEffect, useRef, useState } from 'react'
import { rolloutAPI, type Rollout } from '../api/rollouts'
import { apiError } from '../api/admin'

const POLL_MS = 4000

/** Changes whenever the latest rollout does: a new one, or an Application that moved on. */
function signature(rollouts: Rollout[]): string {
  const latest = rollouts[0]
  if (!latest) return ''
  return [latest.id, latest.status, ...latest.items.map((i) => `${i.application}:${i.status}:${i.plan_op_id ?? ''}:${i.apply_op_id ?? ''}`)].join('|')
}

/**
 * A project's rollouts, followed while the page is open: a new commit, a
 * dependency that finishes or someone else's "yes" show up on their own.
 * onChange runs when the latest rollout changes, to reload what depends on it.
 */
export function useRollouts(repoId: string, onChange?: () => void) {
  const [rollouts, setRollouts] = useState<Rollout[]>([])
  const [error, setError] = useState<string | null>(null)
  const seen = useRef<string | null>(null)
  const latestRepo = useRef(repoId)
  const notify = useRef(onChange)
  notify.current = onChange

  const reload = useCallback(() => {
    rolloutAPI
      .list(repoId)
      .then((r) => {
        if (latestRepo.current !== repoId) return
        setRollouts(r)
        setError(null)
        const now = signature(r)
        const changed = seen.current !== null && seen.current !== now
        seen.current = now
        if (changed) notify.current?.()
      })
      .catch((err) => {
        if (latestRepo.current === repoId) setError(apiError(err, 'Failed to load rollouts'))
      })
  }, [repoId])

  useEffect(() => {
    latestRepo.current = repoId
    seen.current = null
    reload()
    // A tab in the background catches up as soon as it is shown again.
    const poll = () => {
      if (!document.hidden) reload()
    }
    const t = setInterval(poll, POLL_MS)
    document.addEventListener('visibilitychange', poll)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', poll)
    }
  }, [repoId, reload])

  return { rollouts, error, reload }
}
