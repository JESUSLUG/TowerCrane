import { Link, useParams } from 'react-router-dom'
import { Boxes, Cloud, FileCode2, Layers } from 'lucide-react'
import { Layout } from '../components/Layout'
import { Card, CardBody, CardHeader, CardTitle } from '../components/ui/Card'
import { Alert } from '../components/ui/Alert'
import { Spinner } from '../components/ui/Spinner'
import { EmptyState } from '../components/ui/EmptyState'
import { PageHeader } from '../components/ui/PageHeader'
import { CommitRef } from '../components/ui/CommitRef'
import { MetaLine } from '../components/ui/MetaLine'
import { StatusBadge } from '../components/ui/StatusBadge'
import { CodeBlock } from '../components/ui/CodeBlock'
import { timeAgo } from '../lib/utils'
import { RefreshingHint } from '../components/RefreshingHint'
import { useResourceMap } from '../hooks/useResourceMap'
import { useRefresh } from '../hooks/useRefresh'
import { RefreshMenu } from '../components/RefreshMenu'
import { RolloutPanel } from '../components/RolloutPanel'
import { useAuth } from '../hooks/useAuth'
import { atLeast, can, canSomewhere } from '../lib/roles'
import { cloudAccountStatus } from '../components/GroupCloud'
import { ApplicationGrid } from './ApplicationsPage'
import { JobsPanel } from '../components/JobsPanel'
import { useLocks } from '../api/locks'
import { LockBadge, LockBanner, LockButton } from '../components/Lock'
import { GroupAccountActions, OverrideSummary } from '../components/GroupAccountOverride'

/** One group: the cloud account it applies to, its promotion order and its Applications. */
export function GroupPage() {
  const { repo_id = '', group_name = '' } = useParams<{ repo_id: string; group_name: string }>()
  const { user } = useAuth()
  const isAdmin = atLeast(user?.role, 'admin')
  const canApply = (app: string) => can(user, 'approver', repo_id, app)
  const { map, error, refreshing, loading, reload: load } = useResourceMap(repo_id)

  const { busy, refresh } = useRefresh(repo_id, { onDone: () => setTimeout(load, 2000) })

  const lock = useLocks(repo_id).ofGroup(group_name)
  const group = map?.groups?.find((g) => g.name === group_name)
  const apps = (map?.applications ?? []).filter((a) => a.group === group_name)
  const nextGroups = (map?.groups ?? []).filter((g) => g.after.includes(group_name)).map((g) => g.name)
  const groupLink = (name: string) => (
    <Link
      key={name}
      to={`/projects/${repo_id}/groups/${encodeURIComponent(name)}`}
      className="rounded-md bg-primary-soft px-2 py-0.5 font-mono text-xs font-medium text-primary-ink hover:bg-primary hover:text-white"
    >
      {name}
    </Link>
  )

  return (
    <Layout>
      {error && <Alert className="mb-6">{error}</Alert>}
      {loading ? (
        <Spinner label="Loading group..." />
      ) : map && !group ? (
        <EmptyState icon={Layers} title={`Group ${group_name} not found`} description="It may have been renamed or removed from the manifests." />
      ) : group ? (
        <>
          <PageHeader
            back={{ to: `/projects/${repo_id}`, label: 'Project' }}
            docTitle={`Group ${group.name}`}
            title={
              <span className="flex items-center gap-2">
                <Layers className="h-6 w-6 text-primary" aria-hidden="true" /> {group.name}
              </span>
            }
            meta={
              <>
                <LockBadge lock={lock} />
                <MetaLine
                  items={[
                    group.cloud_account,
                    `${apps.length} Applications`,
                    map?.commit_sha && <CommitRef label="manifests" repo={map.config_repo} sha={map.commit_sha} link />,
                    map?.read_at && `read ${timeAgo(map.read_at)}`,
                  ]}
                />
                <RefreshingHint show={refreshing} />
              </>
            }
            description={group.description}
            actions={
              <>
                {isAdmin && !lock && <LockButton repoId={repo_id} target={{ scope: 'group', name: group.name }} />}
                {canSomewhere(user, 'member', repo_id) && (
                  <RefreshMenu
                    title="All apps"
                    allChecked
                    // The ones of a Job aren't deployed by a merge.
                    options={apps
                      .filter((a) => a.lifecycle !== 'job' && can(user, 'member', repo_id, a.name))
                      .map((a) => ({ id: a.name, label: a.app }))}
                    busy={busy}
                    // All of them: the group, with the ones added since this page was loaded.
                    onRefresh={(ids, all) => refresh(all ? { group: [group_name] } : { application: ids }, ids)}
                  />
                )}
              </>
            }
          />

          <LockBanner repoId={repo_id} lock={lock} page="group" isAdmin={isAdmin} />

          {/* First thing in a group: its Applications. */}
          <section aria-labelledby="apps-heading" className="mb-6 space-y-3">
            <h2 id="apps-heading" className="flex items-center gap-2 text-base font-semibold text-ink">
              <Boxes className="h-4 w-4 text-primary" aria-hidden="true" /> Applications
            </h2>
            {apps.length === 0 ? (
              <EmptyState icon={Boxes} title="No Applications in this group" description={`Add "groups: [${group.name}]" to an Application manifest.`} />
            ) : (
              <ApplicationGrid repoId={repo_id} apps={apps} />
            )}
          </section>

          <JobsPanel repoId={repo_id} group={group.name} canRun={canApply} />

          <RolloutPanel repoId={repo_id} isAdmin={isAdmin} canRetry={canApply} group={group.name} onChange={load} />

          <div className="mb-8 mt-8 grid grid-cols-1 gap-4 lg:grid-cols-3">
            <Card className="lg:col-span-2" highlight={group.override ? 'danger' : undefined}>
              <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                <CardTitle
                  icon={<Cloud className="h-4 w-4 text-primary" />}
                  title="Cloud provider"
                  description="Every Application of this group is applied with this cloud account (spec.cloudAccount of the Group)."
                />
                {isAdmin && <GroupAccountActions projectId={repo_id} group={group} onChanged={load} />}
              </CardHeader>
              <CardBody className="space-y-3">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono text-lg font-semibold text-ink">{group.override?.cloud_account ?? group.cloud_account}</span>
                  {group.override && <span className="font-mono text-sm text-muted line-through">{group.cloud_account}</span>}
                  <StatusBadge {...cloudAccountStatus[group.cloud_account_status]} />
                  {group.account && (
                    <StatusBadge {...(group.account.verified ? { state: 'ok', label: 'Verified' } : { state: 'inert', label: 'Not verified' })} />
                  )}
                </div>
                <OverrideSummary group={group} />
                {group.account ? (
                  <dl className="grid grid-cols-1 gap-x-6 gap-y-2 text-sm sm:grid-cols-2">
                    <Detail label="Provider" value={group.account.provider.toUpperCase()} />
                    <Detail label="Region" value={group.account.region} />
                    <Detail label="Account ID" value={group.account.aws_account_id} />
                    {group.account.endpoint_url && <Detail label="Endpoint" value={group.account.endpoint_url} />}
                  </dl>
                ) : (
                  <p className="text-sm text-muted">
                    {group.cloud_account_status === 'not_requested' ? (
                      <>
                        The project manifest doesn't list this account: add it to <code className="font-mono">spec.cloudAccounts</code> in
                        project.yaml with a pull request.
                      </>
                    ) : group.cloud_account_status === 'not_authorized' ? (
                      <>
                        This project was created by hand and this isn't one of its accounts: an admin can add it in the project's{' '}
                        <Link to={`/projects/${repo_id}`} className="text-primary hover:underline">
                          Settings
                        </Link>
                        .
                      </>
                    ) : (
                      <>
                        There is no cloud account with this name in TowerCrane:{' '}
                        {isAdmin ? (
                          <Link to="/integrations?tab=cloud" className="text-primary hover:underline">
                            create it in Integrations
                          </Link>
                        ) : (
                          'an admin must create it'
                        )}
                        .
                      </>
                    )}
                  </p>
                )}
              </CardBody>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle title="Promotion" description="Groups are applied in order: a group starts once the groups it comes after applied cleanly." />
              </CardHeader>
              <CardBody className="space-y-3 text-sm">
                <div>
                  <p className="mb-1.5 text-xs font-semibold uppercase tracking-wide text-muted">After</p>
                  <div className="flex flex-wrap gap-1.5">
                    {group.after.length > 0 ? group.after.map(groupLink) : <span className="text-muted">First group</span>}
                  </div>
                </div>
                <div>
                  <p className="mb-1.5 text-xs font-semibold uppercase tracking-wide text-muted">Before</p>
                  <div className="flex flex-wrap gap-1.5">
                    {nextGroups.length > 0 ? nextGroups.map(groupLink) : <span className="text-muted">No group waits for it</span>}
                  </div>
                </div>
              </CardBody>
            </Card>
          </div>

          <h2 className="mb-3 mt-8 flex items-center gap-2 text-base font-semibold text-ink">
            <FileCode2 className="h-4 w-4 text-primary" aria-hidden="true" /> Manifest
          </h2>
          <CodeBlock content={group.manifest} className="max-h-none" />
        </>
      ) : null}
    </Layout>
  )
}

function Detail({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-muted">{label}</dt>
      <dd className="break-all font-mono text-ink">{value}</dd>
    </div>
  )
}
