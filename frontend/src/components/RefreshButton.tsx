import { useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { Button } from './ui/Button'
import { apiError, repoAPI } from '../api/admin'
import { operationAPI } from '../api/operations'
import type { Operation } from '../store/operationStore'
import { useAuth } from '../hooks/useAuth'
import { can, canProject, canSomewhere } from '../lib/roles'
import { toast } from '../lib/toast'

interface RefreshButtonProps {
  repoId: string
  /** Called after a refresh (new commit being processed, or the current one re-read) to reload the view. */
  onProcessing?: () => void
  /** Only this Application (instance name). Its "Plan again" waits for a "yes". */
  application?: string
  /** Called with that plan. */
  onStarted?: (op: Operation) => void
}

/**
 * "Refresh": asks TowerCrane to check GitHub right now instead of waiting
 * for the next poll: the manifests and code of the whole project (on its page
 * and on its groups') or of one Application. Without anything to deploy the
 * toast offers to plan the current commit again: the whole project ("hard
 * refresh", for its approvers) or that Application. Hidden for people who can
 * only view it.
 */
export function RefreshButton({ repoId, onProcessing, application, onStarted }: RefreshButtonProps) {
  const { user } = useAuth()
  const canPlanAgain = application ? can(user, 'member', repoId, application) : canProject(user, 'approver', repoId)
  const [busy, setBusy] = useState(false)

  const run = async (again: boolean) => {
    setBusy(true)
    try {
      if (again && application) {
        onStarted?.(await operationAPI.executePlan({ repository_id: repoId, application }))
        toast.success(`Plan started for ${application}`)
        return
      }
      const res = await repoAPI.refresh(repoId, application ? { application } : again ? { force: true } : {})
      if (res.processing) toast.success(res.message)
      else toast.info(res.message, canPlanAgain ? { action: { label: 'Plan again', onClick: () => run(true) } } : undefined)
      onProcessing?.()
    } catch (err) {
      toast.error(apiError(err, 'Refresh failed'))
    } finally {
      setBusy(false)
    }
  }

  if (application ? !can(user, 'member', repoId, application) : !canSomewhere(user, 'member', repoId)) return null

  return (
    <Button variant="secondary" onClick={() => run(false)} loading={busy} title="Check GitHub for new commits now">
      {!busy && <RefreshCw className="h-4 w-4" />}
      Refresh
    </Button>
  )
}
