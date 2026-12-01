import { FormEvent, useEffect, useState } from 'react'
import { RotateCcw, Siren } from 'lucide-react'
import { projectAPI } from '../api/projects'
import { apiError, integrationAPI, type CloudAccount } from '../api/admin'
import type { MapGroup } from '../api/resourceMap'
import { Dialog } from './ui/Dialog'
import { Button } from './ui/Button'
import { Alert } from './ui/Alert'
import { Field, Input, Select } from './ui/Field'
import { useConfirm } from './ui/ConfirmDialog'
import { toast } from '../lib/toast'
import { timeAgo } from '../lib/utils'

/**
 * Admins' emergency switch of the cloud account a Group runs with, and the
 * way back to the one its manifest names. The manifest stays the truth: the
 * override ends by itself once the manifest names another account.
 */
export function GroupAccountActions({
  projectId,
  group,
  onChanged,
  size = 'sm',
}: {
  projectId: string
  group: MapGroup
  onChanged: () => void
  size?: 'sm' | 'md'
}) {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const confirm = useConfirm()
  const o = group.override

  const revert = async () => {
    if (!o) return
    const ok = await confirm({
      title: `Back to ${o.declared_account}?`,
      description: (
        <>
          Group <b className="text-ink">{group.name}</b> runs with <code className="font-mono text-ink">{o.declared_account}</code> again, as its
          manifest says, from the next plan on.
        </>
      ),
      confirmLabel: `Use ${o.declared_account}`,
      tone: 'primary',
    })
    if (!ok) return
    setBusy(true)
    try {
      await projectAPI.clearGroupAccountOverride(projectId, group.name)
      toast.success(`${group.name} is back on ${o.declared_account}`)
      onChanged()
    } catch (err) {
      toast.error(apiError(err, 'Failed to remove the override'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      {o ? (
        <Button size={size} variant="secondary" onClick={revert} loading={busy}>
          {!busy && <RotateCcw className="h-4 w-4" />} Back to {o.declared_account}
        </Button>
      ) : (
        <Button size={size} variant="ghost" className="text-danger hover:bg-danger-soft hover:text-danger" onClick={() => setOpen(true)}>
          <Siren className="h-4 w-4" /> Change account
        </Button>
      )}
      <OverrideDialog open={open} onClose={() => setOpen(false)} projectId={projectId} group={group} onDone={onChanged} />
    </>
  )
}

function OverrideDialog({
  open,
  onClose,
  projectId,
  group,
  onDone,
}: {
  open: boolean
  onClose: () => void
  projectId: string
  group: MapGroup
  onDone: () => void
}) {
  const [accounts, setAccounts] = useState<CloudAccount[] | null>(null)
  const [accountId, setAccountId] = useState('')
  const [reason, setReason] = useState('')
  const [typed, setTyped] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!open) return
    setAccountId('')
    setReason('')
    setTyped('')
    setError(null)
    integrationAPI
      .cloudAccounts()
      .then(setAccounts)
      .catch((err) => setError(apiError(err, 'Failed to load cloud accounts')))
  }, [open])

  const choices = (accounts ?? []).filter((a) => a.name !== group.cloud_account)
  const chosen = choices.find((a) => a.id === accountId)
  const ready = Boolean(chosen) && reason.trim().length >= 5 && typed.trim() === group.name

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!ready || !chosen) return
    setSaving(true)
    setError(null)
    try {
      await projectAPI.overrideGroupAccount(projectId, group.name, chosen.id, reason.trim())
      toast.success(`${group.name} now runs with ${chosen.name} (emergency override)`)
      onClose()
      onDone()
    } catch (err) {
      setError(apiError(err, 'Failed to change the account'))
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
          <Siren className="h-5 w-5 text-danger" aria-hidden="true" /> Change the cloud account of {group.name}
        </span>
      }
      description={
        <>
          An emergency switch: its manifest says <code className="font-mono text-ink">{group.cloud_account}</code>. Plans and applies of
          every Application in the group use the account you pick until you go back, or until the manifest names another account.
        </>
      }
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            Cancel
          </Button>
          <Button type="submit" form="override-form" variant="danger" loading={saving} disabled={!ready}>
            Change account
          </Button>
        </>
      }
    >
      <form id="override-form" onSubmit={submit} className="space-y-4">
        {error && <Alert onDismiss={() => setError(null)}>{error}</Alert>}
        <Alert tone="attention">
          Credentials are the point: resources created now live in the other account, and the state the group's code expects may not be
          there. It is recorded with your name and reason and shown on the project until it ends.
        </Alert>
        <Field label="Use this account instead">
          <Select value={accountId} onChange={(e) => setAccountId(e.target.value)} required data-autofocus>
            <option value="">{accounts === null ? 'Loading accounts...' : 'Choose a cloud account'}</option>
            {choices.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name} · {a.region} · {a.aws_account_id}
                {a.verified_at && !a.verify_error ? '' : ' (not verified)'}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Why" hint="Recorded with the override and shown in every operation that uses it.">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="e.g. aws-prod keys revoked, incident #123" required />
        </Field>
        <Field
          label={
            <>
              Type <code className="rounded bg-subtle px-1 font-mono text-ink">{group.name}</code> to confirm
            </>
          }
        >
          <Input mono value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
      </form>
    </Dialog>
  )
}

/** "aws-backup instead of aws-prod · by @ana 2 h ago: keys revoked" */
export function OverrideSummary({ group }: { group: MapGroup }) {
  const o = group.override
  if (!o) return null
  return (
    <p className="text-xs text-danger-ink">
      Emergency override: <code className="font-mono font-semibold">{o.cloud_account}</code> instead of{' '}
      <code className="font-mono">{o.declared_account}</code> · by {o.created_by} {timeAgo(o.created_at)}: {o.reason}
    </p>
  )
}
