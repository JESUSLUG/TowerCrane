import { useCallback, useEffect, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { History, Siren } from 'lucide-react'
import { Layout } from '../components/Layout'
import { AwaitingYesCard } from '../components/operations'
import { InstanceName } from '../components/InstanceName'
import { OperationOutput } from '../components/OperationOutput'
import { Badge } from '../components/ui/Badge'
import { ButtonLink } from '../components/ui/Button'
import { Card, CardBody, CardHeader, CardTitle } from '../components/ui/Card'
import { PlanSummary } from '../components/ui/CodeBlock'
import { commitItems } from '../components/ui/CommitRef'
import { EmptyState } from '../components/ui/EmptyState'
import { MetaLine } from '../components/ui/MetaLine'
import { PageHeader } from '../components/ui/PageHeader'
import { Spinner } from '../components/ui/Spinner'
import { StatusBadge } from '../components/ui/StatusBadge'
import { operationAPI } from '../api/operations'
import { apiError } from '../api/admin'
import { useAuth } from '../hooks/useAuth'
import { atLeast, can } from '../lib/roles'
import { operationStatus } from '../lib/status'
import type { Operation } from '../store/operationStore'

/** One operation (a plan, an apply or a destroy): where the comments on pull requests link to. */
export function OperationPage() {
  const { repo_id = '', operation_id = '' } = useParams<{ repo_id: string; operation_id: string }>()
  const navigate = useNavigate()
  const { user } = useAuth()
  const [op, setOp] = useState<Operation | null>(null)
  const [error, setError] = useState<string | null>(null)

  const load = useCallback(
    () =>
      operationAPI
        .getOperation(operation_id)
        .then((next) => {
          setOp(next)
          setError(null)
        })
        .catch((err) => setError(apiError(err, 'Failed to load the operation'))),
    [operation_id]
  )
  useEffect(() => {
    setOp(null)
    load()
  }, [load])

  // Follow it while it runs.
  const running = op?.status === 'pending' || op?.status === 'running'
  useEffect(() => {
    if (!running) return
    const t = setInterval(load, 2500)
    return () => clearInterval(t)
  }, [running, load])

  const operationPath = (id: string) => `/projects/${repo_id}/operations/${id}`

  return (
    <Layout>
      {op ? (
        <>
          <PageHeader
            back={{ to: `/projects/${repo_id}/operations`, label: 'Operations' }}
            title={
              <>
                <span className="capitalize">{op.type}</span> ·{' '}
                <InstanceName name={op.application || op.environment} className="font-mono" />
              </>
            }
            docTitle={`${op.type} ${op.application}`}
            meta={
              <>
                <StatusBadge {...operationStatus[op.status]} />
                {op.emergency && (
                  <Badge tone="danger">
                    <Siren className="h-3 w-3" /> Emergency
                  </Badge>
                )}
                {op.awaiting_confirmation && <StatusBadge state="attention" label="Waiting for yes" />}
                {op.type === 'plan' && op.status === 'success' && !op.has_changes && <Badge tone="neutral">No changes</Badge>}
                <MetaLine items={[op.working_dir, ...commitItems(op, true), new Date(op.created_at).toLocaleString()]} />
              </>
            }
            description={op.awaiting_confirmation ? undefined : op.policy_note?.split('\n')[0]}
            actions={
              <>
                {op.source_plan_id && <ButtonLink to={operationPath(op.source_plan_id)}>View its plan</ButtonLink>}
                {op.application && (
                  <ButtonLink to={`/projects/${repo_id}/apps/${encodeURIComponent(op.application)}`}>Open Application</ButtonLink>
                )}
              </>
            }
          />

          {op.type === 'plan' && op.awaiting_confirmation && (
            <AwaitingYesCard
              plans={[op]}
              canApply={(app) => can(user, 'approver', repo_id, app)}
              isAdmin={atLeast(user?.role, 'admin')}
              onChanged={(created) => (created ? navigate(operationPath(created.id)) : load())}
            />
          )}

          <Card>
            <CardHeader className="flex flex-wrap items-center justify-between gap-3">
              <CardTitle title="Output" />
              {!op.awaiting_confirmation && <PlanSummary plan={op.plan} />}
            </CardHeader>
            <CardBody>
              <OperationOutput operation={op} className="max-h-none" />
            </CardBody>
          </Card>
        </>
      ) : error ? (
        <EmptyState
          icon={History}
          title="Operation not available"
          description={error}
          action={<ButtonLink to={`/projects/${repo_id}/operations`}>See the project's operations</ButtonLink>}
        />
      ) : (
        <Spinner label="Loading operation..." />
      )}
    </Layout>
  )
}
