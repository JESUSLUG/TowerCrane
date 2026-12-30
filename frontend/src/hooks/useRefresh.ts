import { useState } from 'react'
import { apiError, repoAPI, type RefreshParams } from '../api/admin'
import { operationAPI } from '../api/operations'
import type { Operation } from '../store/operationStore'
import { canProject } from '../lib/roles'
import { toast } from '../lib/toast'
import { useAuth } from './useAuth'

interface Options {
  /** Called after a refresh, to reload the view. */
  onDone?: () => void
  /** Called with each plan that "Plan again" starts. */
  onStarted?: (op: Operation) => void
}

/**
 * Asks TowerCrane to check GitHub now, and says in a toast what it found.
 * With nothing to deploy the toast offers to plan again what was refreshed;
 * with something only a new rollout can deploy, to refresh the project.
 */
export function useRefresh(repoId: string, { onDone, onStarted }: Options = {}) {
  const { user } = useAuth()
  const [busy, setBusy] = useState(false)

  const during = async (work: () => Promise<void>) => {
    setBusy(true)
    try {
      await work()
      onDone?.()
    } catch (err) {
      toast.error(apiError(err, 'Refresh failed'))
    } finally {
      setBusy(false)
    }
  }

  // Each plan waits for a "yes".
  const planApps = (apps: string[]) =>
    during(async () => {
      const failed: string[] = []
      for (const application of apps) {
        try {
          const op = await operationAPI.executePlan({ repository_id: repoId, application })
          onStarted?.(op)
        } catch (err) {
          failed.push(`${application}: ${apiError(err, 'the plan could not start')}`)
        }
      }
      const started = apps.length - failed.length
      if (started > 0) toast.success(started === 1 && apps.length === 1 ? `Plan started for ${apps[0]}` : `${started} plans started`)
      if (failed.length > 0) toast.error(failed.join('. '))
    })

  const planProject = () =>
    during(async () => {
      const res = await repoAPI.refresh(repoId, { force: true })
      toast[res.processing ? 'success' : 'info'](res.message)
    })

  /** again: what "Plan again" plans, the whole project (for its approvers) or some Applications. */
  const refresh = (params: RefreshParams, again?: 'project' | string[]): Promise<void> =>
    during(async () => {
      const res = await repoAPI.refresh(repoId, params)
      let action
      if (res.needs_project) action = { label: 'Refresh project', onClick: () => refresh({}, 'project') }
      else if (res.processing) action = undefined
      else if (again === 'project') action = canProject(user, 'approver', repoId) ? { label: 'Plan again', onClick: planProject } : undefined
      else if (again?.length) action = { label: 'Plan again', onClick: () => planApps(again) }
      toast[res.processing ? 'success' : 'info'](res.message, action && { action })
    })

  return { busy, refresh }
}
