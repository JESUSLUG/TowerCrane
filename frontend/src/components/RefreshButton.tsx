import { useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { Button } from './ui/Button'
import { apiError, repoAPI } from '../api/admin'
import { toast } from '../lib/toast'

interface RefreshButtonProps {
  repoId: string
  /** Called after a refresh (new commit being processed, or the current one re-read) to reload the view. */
  onProcessing?: () => void
  size?: 'sm' | 'md'
}

/**
 * "Refresh": asks TowerCrane to check GitHub right now instead
 * of waiting for the next poll. When already up to date the toast offers to
 * plan the current commit again ("hard refresh").
 */
export function RefreshButton({ repoId, onProcessing, size = 'md' }: RefreshButtonProps) {
  const [busy, setBusy] = useState(false)

  const run = async (force: boolean) => {
    setBusy(true)
    try {
      const res = await repoAPI.refresh(repoId, force)
      const text = `${res.message} (${res.commit_sha.slice(0, 7)})`
      if (res.processing) toast.success(text)
      else toast.info(text, { action: { label: 'Plan again', onClick: () => run(true) } })
      onProcessing?.()
    } catch (err) {
      toast.error(apiError(err, 'Refresh failed'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Button variant="secondary" size={size} onClick={() => run(false)} loading={busy} title="Check GitHub for new commits now">
      {!busy && <RefreshCw className="h-4 w-4" />}
      Refresh
    </Button>
  )
}
