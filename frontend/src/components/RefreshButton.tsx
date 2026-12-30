import { RefreshCw } from 'lucide-react'
import { Button } from './ui/Button'
import type { Operation } from '../store/operationStore'
import { useAuth } from '../hooks/useAuth'
import { useRefresh } from '../hooks/useRefresh'
import { can } from '../lib/roles'

interface RefreshButtonProps {
  repoId: string
  /** The Application (instance name). Its "Plan again" waits for a "yes". */
  application: string
  /** Called after a refresh, to reload the view. */
  onProcessing?: () => void
  /** Called with the plan of "Plan again". */
  onStarted?: (op: Operation) => void
}

/**
 * "Refresh app": checks the manifests and code of one Application on GitHub
 * right now instead of waiting for the next poll. Hidden for people who can
 * only view it. RefreshMenu is the one of a project or a group.
 */
export function RefreshButton({ repoId, application, onProcessing, onStarted }: RefreshButtonProps) {
  const { user } = useAuth()
  const { busy, refresh } = useRefresh(repoId, { onDone: onProcessing, onStarted })
  if (!can(user, 'member', repoId, application)) return null

  return (
    <Button variant="secondary" onClick={() => refresh({ application: [application] }, [application])} loading={busy} title="Check GitHub for new commits now">
      {!busy && <RefreshCw className="h-4 w-4" />}
      Refresh app
    </Button>
  )
}
