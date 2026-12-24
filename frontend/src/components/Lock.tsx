import { FormEvent, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Lock as LockIcon, LockOpen } from 'lucide-react'
import { apiError } from '../api/admin'
import { lockAPI, type Lock, type LockTarget } from '../api/locks'
import { toast } from '../lib/toast'
import { timeAgo } from '../lib/utils'
import { Alert } from './ui/Alert'
import { Badge } from './ui/Badge'
import { Button } from './ui/Button'
import { useConfirm } from './ui/ConfirmDialog'
import { Dialog } from './ui/Dialog'
import { Field, Input } from './ui/Field'

/** Admins: stops every apply and destroy of an Application or a group. */
export function LockButton({ repoId, target }: { repoId: string; target: LockTarget }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant="ghost" className="text-danger hover:bg-danger-soft hover:text-danger" onClick={() => setOpen(true)}>
        <LockIcon className="h-4 w-4" /> {target.scope === 'group' ? 'Lock group' : 'Lock'}
      </Button>
      <LockDialog open={open} onClose={() => setOpen(false)} repoId={repoId} target={target} />
    </>
  )
}

function LockDialog({ open, onClose, repoId, target }: { open: boolean; onClose: () => void; repoId: string; target: LockTarget }) {
  const [reason, setReason] = useState('')
  const [typed, setTyped] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const group = target.scope === 'group'

  useEffect(() => {
    if (!open) return
    setReason('')
    setTyped('')
    setError(null)
  }, [open])

  // A whole group is a bigger stop: it asks for its name.
  const ready = reason.trim().length >= 5 && (!group || typed.trim() === target.name)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!ready || saving) return
    setSaving(true)
    setError(null)
    try {
      await lockAPI.lock(repoId, target, reason.trim())
      toast.success(`${target.name} is locked`)
      onClose()
    } catch (err) {
      setError(apiError(err, 'Failed to lock it'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissable={!saving}
      title={
        <span className="flex items-center gap-2">
          <LockIcon className="h-5 w-5 text-danger" aria-hidden="true" /> Lock {target.name}
        </span>
      }
      description={
        group
          ? 'Nothing is applied or destroyed in any Application of this group until an admin unlocks it.'
          : 'Nothing is applied or destroyed in this Application until an admin unlocks it.'
      }
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            Cancel
          </Button>
          <Button type="submit" form="lock-form" variant="danger" loading={saving} disabled={!ready}>
            {!saving && <LockIcon className="h-4 w-4" />} {group ? 'Lock group' : 'Lock'}
          </Button>
        </>
      }
    >
      <form id="lock-form" onSubmit={submit} className="space-y-4">
        {error && <Alert onDismiss={() => setError(null)}>{error}</Alert>}
        <ul className="list-disc space-y-1 pl-5 text-sm text-muted">
          <li>Merges and Refresh still plan, but nobody can say “yes”.</li>
          <li>Jobs don't run.</li>
          <li>An apply that already started is left to finish.</li>
          <li>Admins can still use emergency mode.</li>
        </ul>
        <Field label="Why" hint="Shown to everyone while it is locked.">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="e.g. incident #123, destroyed on purpose" required data-autofocus />
        </Field>
        {group && (
          <Field
            label={
              <>
                Type <code className="rounded bg-subtle px-1 font-mono text-ink">{target.name}</code> to confirm
              </>
            }
          >
            <Input mono value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
          </Field>
        )}
      </form>
    </Dialog>
  )
}

export function UnlockButton({ repoId, lock }: { repoId: string; lock: Lock }) {
  const confirm = useConfirm()
  const [busy, setBusy] = useState(false)
  const unlock = async () => {
    const ok = await confirm({
      title: `Unlock ${lock.name}?`,
      description: 'Nothing is applied by itself: what was planned meanwhile waits for a “yes”.',
      confirmLabel: 'Unlock',
      tone: 'primary',
    })
    if (!ok) return
    setBusy(true)
    try {
      await lockAPI.unlock(repoId, lock)
      toast.success(`${lock.name} is unlocked`)
    } catch (err) {
      toast.error(apiError(err, 'Failed to unlock it'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Button size="sm" variant="secondary" onClick={unlock} loading={busy}>
      {!busy && <LockOpen className="h-4 w-4" />} Unlock
    </Button>
  )
}

/** At the top of a locked Application or group, for everyone. */
export function LockBanner({ repoId, lock, page, isAdmin }: { repoId: string; lock?: Lock; page: Lock['scope']; isAdmin: boolean }) {
  if (!lock) return null
  const inherited = page === 'application' && lock.scope === 'group'
  return (
    <Alert tone="danger" className="mb-6">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="min-w-0 space-y-0.5">
          <p className="font-semibold">
            {inherited ? (
              <>
                Locked with its group{' '}
                <Link to={`/projects/${repoId}/groups/${encodeURIComponent(lock.name)}`} className="underline">
                  {lock.name}
                </Link>
              </>
            ) : (
              'Locked'
            )}{' '}
            by {lock.created_by} {timeAgo(lock.created_at)}: {lock.reason}
          </p>
          <p>Nothing is applied or destroyed {page === 'group' ? 'in this group ' : ''}until an admin unlocks it.</p>
        </div>
        {isAdmin && !inherited && <UnlockButton repoId={repoId} lock={lock} />}
      </div>
    </Alert>
  )
}

export function LockBadge({ lock }: { lock?: Lock }) {
  if (!lock) return null
  return (
    <Badge tone="danger" title={`Locked by ${lock.created_by}: ${lock.reason}`}>
      <LockIcon className="h-3 w-3" /> Locked
    </Badge>
  )
}

/** The choice inside the confirm dialog of an apply or destroy: lock the Application too. */
export function LockToo({ recommended, onChange }: { recommended: boolean; onChange: (checked: boolean) => void }) {
  const [checked, setChecked] = useState(recommended)
  return (
    <label className="flex cursor-pointer items-start gap-2 text-sm text-ink">
      <input
        type="checkbox"
        className="mt-0.5 accent-danger"
        checked={checked}
        onChange={(e) => {
          setChecked(e.target.checked)
          onChange(e.target.checked)
        }}
      />
      <span>
        <span className="font-semibold">Also lock this Application{recommended && ' (recommended)'}</span>
        <span className="block text-xs text-muted">Until an admin unlocks it, a later merge can't change it again.</span>
      </span>
    </label>
  )
}
