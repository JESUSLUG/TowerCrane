import { ReactNode, useState } from 'react'
import { Check, PlayCircle, Rocket, Siren, ThumbsUp, Trash2, X } from 'lucide-react'
import { operationAPI } from '../api/operations'
import { apiError } from '../api/admin'
import type { Operation } from '../store/operationStore'
import { Card, CardBody, CardHeader, CardTitle } from './ui/Card'
import { Button } from './ui/Button'
import { Badge } from './ui/Badge'
import { commitItems } from './ui/CommitRef'
import { MetaLine } from './ui/MetaLine'
import { CodeBlock, PlanSummary } from './ui/CodeBlock'
import { InstanceName } from './InstanceName'
import { cn } from '../lib/utils'
import { toast } from '../lib/toast'
import { useConfirm } from './ui/ConfirmDialog'
import { reloadLocks, useLocks } from '../api/locks'
import { LockBadge, LockToo } from './Lock'

/**
 * Plans waiting for an approver's "yes". Confirming applies exactly the plan
 * shown; discarding drops it.
 */
export function AwaitingYesCard({
  plans,
  canApply,
  isAdmin,
  onChanged,
}: {
  plans: Operation[]
  /** Whether the user may answer for an Application (instance name). */
  canApply: (application: string) => boolean
  isAdmin: boolean
  onChanged: (created?: Operation) => void
}) {
  const [busy, setBusy] = useState<string | null>(null)
  const { ofApp } = useLocks(plans[0]?.repository_id ?? '')
  if (plans.length === 0) return null

  const act = async (op: Operation, kind: 'confirm' | 'discard') => {
    setBusy(op.id + kind)
    try {
      if (kind === 'confirm') {
        onChanged(await operationAPI.confirmPlan(op.id))
        toast.success(<>Applying the plan of <InstanceName name={op.application} className="font-mono font-semibold" /></>)
      } else {
        await operationAPI.discardPlan(op.id)
        onChanged()
        toast.info(<>Plan of <InstanceName name={op.application} className="font-mono font-semibold" /> discarded</>)
      }
    } catch (err) {
      toast.error(apiError(err, kind === 'confirm' ? 'Failed to confirm the plan' : 'Failed to discard the plan'))
    } finally {
      setBusy(null)
    }
  }

  return (
    <Card highlight="attention" className="mb-6">
      <CardHeader>
        <CardTitle
          icon={<ThumbsUp className="h-5 w-5 text-attention-ink" />}
          title="Waiting for your yes"
          description="Confirming applies exactly the plan shown (not a new one). It fails safely if the branch moved on since."
        />
      </CardHeader>
      <CardBody className="space-y-3">
        {plans.map((op) => {
          const allowed = op.emergency ? isAdmin : canApply(op.application)
          const lock = op.emergency ? undefined : ofApp(op.application)
          return (
            <div key={op.id} className="space-y-3 rounded-lg border border-line p-4">
              <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
                <div className="min-w-0 space-y-1.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <InstanceName name={op.application} className="font-mono text-sm font-semibold text-ink" />
                    {op.emergency && (
                      <Badge tone="danger">
                        <Siren className="h-3 w-3" /> Emergency
                      </Badge>
                    )}
                    <LockBadge lock={lock} />
                    <MetaLine items={[op.working_dir, ...commitItems(op, true)]} />
                  </div>
                  {op.policy_note && <p className="whitespace-pre-wrap break-words text-xs text-muted">{op.policy_note}</p>}
                </div>
                <PlanSummary plan={op.plan} />
              </div>
              {op.plan && (
                <details className="group">
                  <summary className="cursor-pointer text-sm font-medium text-primary hover:text-primary-hover">Show plan</summary>
                  <CodeBlock diff content={op.plan} className="mt-2 max-h-96" />
                </details>
              )}
              <div className="flex justify-end gap-2">
                {allowed ? (
                  <>
                    <Button size="sm" variant="secondary" disabled={busy !== null} onClick={() => act(op, 'discard')}>
                      <X className="h-4 w-4" /> Discard
                    </Button>
                    <Button size="sm" variant="attention" loading={busy === op.id + 'confirm'} disabled={busy !== null || Boolean(lock)} title={lock ? 'Locked: an admin has to unlock it first' : undefined} onClick={() => act(op, 'confirm')}>
                      <Check className="h-4 w-4" /> Yes, apply
                    </Button>
                  </>
                ) : (
                  <Badge tone="attention">{op.emergency ? 'Needs an admin' : 'Needs an approver'}</Badge>
                )}
              </div>
            </div>
          )
        })}
      </CardBody>
    </Card>
  )
}

type OpKind = 'plan' | 'apply' | 'destroy'

/**
 * Plan one Application: applying is saying "yes" to its plan. Admins also get
 * emergency mode, which applies or destroys right away, without the policy.
 */
export function RunOperationCard({
  repoId,
  appName,
  canPlan,
  isAdmin,
  onStarted,
  children,
}: {
  repoId: string
  /** Instance name ("ecr@sandbox"); "" disables the buttons. */
  appName: string
  canPlan: boolean
  isAdmin: boolean
  onStarted: (op: Operation) => void
  /** Extra fields above the buttons (e.g. an Application selector). */
  children?: ReactNode
}) {
  const [executing, setExecuting] = useState<OpKind | null>(null)
  const [emergency, setEmergency] = useState(false)
  const confirm = useConfirm()
  const lock = useLocks(repoId).ofApp(appName)

  const run = async (kind: OpKind) => {
    if (!appName) return
    // The lock is recommended with a destroy: a later merge can't bring it back.
    let alsoLock = kind === 'destroy'
    if (
      kind !== 'plan' &&
      !(await confirm({
        title: kind === 'destroy' ? 'Destroy every resource?' : 'Apply without the policy?',
        description: (
          <>
            TowerCrane will run <code className="font-mono">{kind}</code> on{' '}
            <InstanceName name={appName} className="font-mono font-semibold text-ink" />
            , skipping its policy.{' '}
            {kind === 'destroy' && 'Every resource it manages is deleted from the cloud. This cannot be undone.'}
            {!lock && (
              <div className="mt-4">
                <LockToo recommended={kind === 'destroy'} onChange={(v) => (alsoLock = v)} />
              </div>
            )}
          </>
        ),
        confirmLabel: `Emergency ${kind}`,
        tone: 'danger',
        typeToConfirm: appName,
      }))
    ) {
      return
    }
    setExecuting(kind)
    try {
      const request = {
        repository_id: repoId,
        application: appName,
        emergency,
        confirm: emergency ? appName : undefined,
        lock: alsoLock && !lock,
      }
      const execute = kind === 'plan' ? operationAPI.executePlan : kind === 'apply' ? operationAPI.executeApply : operationAPI.executeDestroy
      onStarted(await execute(request))
      toast.success(
        <>
          {kind === 'plan' ? 'Plan' : kind === 'apply' ? 'Apply' : 'Destroy'} started for{' '}
          <InstanceName name={appName} className="font-mono font-semibold" />
        </>
      )
    } catch (err) {
      toast.error(apiError(err, `Failed to start the ${kind}`))
    } finally {
      setExecuting(null)
      if (alsoLock) reloadLocks(repoId) // also when it failed: the lock stays
    }
  }

  return (
    <Card highlight={emergency ? 'danger' : undefined} className="mb-6">
      <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <CardTitle title="Run an operation" />
        {isAdmin && (
          <label
            className={cn(
              'flex cursor-pointer items-center gap-2 rounded-control border px-3 py-1.5 text-sm font-semibold transition',
              emergency ? 'border-danger/50 bg-danger-soft text-danger-ink' : 'border-line-strong text-muted hover:text-ink'
            )}
          >
            <input
              type="checkbox"
              className="accent-danger"
              checked={emergency}
              onChange={(e) => setEmergency(e.target.checked)}
            />
            <Siren className="h-4 w-4" /> Emergency mode
          </label>
        )}
      </CardHeader>
      <CardBody className="space-y-5">
        {children}

        {emergency && (
          <div className="space-y-3 rounded-lg border border-danger/30 bg-danger-soft p-4 text-sm text-danger-ink">
            <p className="flex items-start gap-2">
              <Siren className="mt-0.5 h-4 w-4 flex-shrink-0" />
              Emergency mode skips the TowerCrane policy (editScope, reject rules, locks, the “yes” step). It is only
              available to admins, only on declared Applications, and every operation is recorded as an emergency.
            </p>
          </div>
        )}

        <div className="flex flex-col gap-3 sm:flex-row">
          <Button
            onClick={() => run('plan')}
            disabled={executing !== null || !appName || !canPlan}
            title={canPlan ? undefined : 'You can only view this Application'}
            loading={executing === 'plan'}
            variant="primary"
            className="sm:flex-1"
          >
            <PlayCircle className="h-4 w-4" />
            Plan
          </Button>
          {emergency && (
            <>
              <Button
                onClick={() => run('apply')}
                disabled={executing !== null || !appName}
                loading={executing === 'apply'}
                variant="danger"
                className="sm:flex-1"
              >
                <Rocket className="h-4 w-4" />
                Emergency apply
              </Button>
              <Button
                onClick={() => run('destroy')}
                disabled={executing !== null || !appName}
                loading={executing === 'destroy'}
                variant="danger"
                className="sm:flex-1"
              >
                <Trash2 className="h-4 w-4" />
                Emergency destroy
              </Button>
            </>
          )}
        </div>
      </CardBody>
    </Card>
  )
}
