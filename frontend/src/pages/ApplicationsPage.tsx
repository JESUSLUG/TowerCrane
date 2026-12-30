import { useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { Boxes, Layers, Link2, Settings2, SlidersHorizontal } from 'lucide-react'
import { Layout } from '../components/Layout'
import { useLocks } from '../api/locks'
import { LockBadge } from '../components/Lock'
import { Card, CardBody } from '../components/ui/Card'
import { Button, ButtonLink } from '../components/ui/Button'
import { ProjectSettings } from '../components/ProjectSettings'
import { ProjectAlerts } from '../components/ProjectAlerts'
import { Alert } from '../components/ui/Alert'
import { Spinner } from '../components/ui/Spinner'
import { EmptyState } from '../components/ui/EmptyState'
import { PageHeader } from '../components/ui/PageHeader'
import { CommitRef } from '../components/ui/CommitRef'
import { MetaLine } from '../components/ui/MetaLine'
import { StatusBadge } from '../components/ui/StatusBadge'
import { ApplicationMeta } from '../components/ApplicationMeta'
import { RefreshMenu } from '../components/RefreshMenu'
import { timeAgo } from '../lib/utils'
import { RefreshingHint } from '../components/RefreshingHint'
import { useResourceMap } from '../hooks/useResourceMap'
import { useRefresh } from '../hooks/useRefresh'
import { useProject } from '../hooks/useProject'
import { RolloutPanel } from '../components/RolloutPanel'
import type { MapApplication } from '../api/resourceMap'
import { GroupCard } from '../components/GroupCloud'
import { InstanceName, appNames } from '../components/InstanceName'
import { useAuth } from '../hooks/useAuth'
import { atLeast, can, canProject, canSomewhere } from '../lib/roles'
import { syncStatus } from '../lib/status'
import { engineLabel } from '../lib/engine'

/** A project's home: its groups (and Applications without group), plus their rollout. */
export function ApplicationsPage() {
  const { repo_id = '' } = useParams<{ repo_id: string }>()
  const { user } = useAuth()
  const isAdmin = atLeast(user?.role, 'admin')
  // Cached: the name, Settings and alerts show at once; refreshed in the background.
  const { project, setProject, reload: reloadProject } = useProject(repo_id)
  const [settings, setSettings] = useState(false)
  const { map, error, refreshing, loading, reload: reloadMap } = useResourceMap(repo_id)
  // A new commit can change project.yaml (requested cloud accounts, code repositories).
  const load = () => {
    reloadMap()
    reloadProject()
  }

  const { busy, refresh } = useRefresh(repo_id, { onDone: () => setTimeout(load, 2000) })

  const apps = map?.applications ?? []
  const groups = map?.groups ?? []
  const ungrouped = apps.filter((a) => !a.group)

  // Every group is the whole project: also what needs a new rollout, such as a new Application.
  const onRefresh = (ids: string[], all: boolean) => {
    if (all) return refresh({}, 'project')
    if (ids.length === 0) return refresh({ manifests: true })
    const chosen = apps.filter((a) => ids.includes(a.group ?? '') && a.lifecycle !== 'job' && can(user, 'member', repo_id, a.name))
    return refresh({ group: ids }, chosen.map((a) => a.name))
  }

  return (
    <Layout>
      <PageHeader
        back={{ to: '/projects', label: 'Projects' }}
        title={project?.name || 'Project'}
        description={
          project && (
            <>
              Manifests from <code className="font-mono">{project.config_repository.full_name}</code>
              {project.manifests_dir ? (
                <>
                  {' '}
                  (<code className="font-mono">{project.manifests_dir}/</code>)
                </>
              ) : (
                ' (repository root)'
              )}
              {project.manifest_file && (
                <>
                  {' '}· defined by <code className="font-mono">{project.manifest_file}</code>
                </>
              )}
              {project.source_repositories.length > 0 && (
                <>
                  {' '}· code from{' '}
                  <code className="font-mono">{project.source_repositories.map((r) => r.full_name).join(', ')}</code>
                </>
              )}
              {' '}· engine: {engineLabel(project.engine)}
            </>
          )
        }
        meta={
          map && (
            <>
              <MetaLine
                items={[
                  map.branch,
                  map.commit_sha && <CommitRef label="manifests" repo={map.config_repo} sha={map.commit_sha} link />,
                  map.read_at && `read ${timeAgo(map.read_at)}`,
                  groups.length > 0 && `${groups.length} groups`,
                  `${apps.length} Applications`,
                  map.partial && 'you see part of this project',
                ]}
              />
              <RefreshingHint show={refreshing} />
            </>
          )
        }
        actions={
          <>
            <ProjectAlerts
              repoId={repo_id}
              project={project}
              map={map}
              isAdmin={isAdmin}
              seesAll={canProject(user, 'read-only', repo_id)}
              onMapChange={reloadMap}
            />
            <ButtonLink to={`/projects/${repo_id}/operations`}>
              <Settings2 className="h-4 w-4" /> Operations
            </ButtonLink>
            {isAdmin && project && (
              <Button variant="ghost" onClick={() => setSettings(true)}>
                <SlidersHorizontal className="h-4 w-4" /> Settings
              </Button>
            )}
            {canSomewhere(user, 'member', repo_id) && (
              <RefreshMenu
                always={{ label: 'Manifests', description: 'Projects, groups and Applications as declared in git' }}
                title="Apps of these groups"
                options={[
                  ...groups.map((g) => ({ id: g.name, label: g.name, count: apps.filter((a) => a.group === g.name).length })),
                  ...(ungrouped.length > 0 ? [{ id: '', label: 'Without group', count: ungrouped.length }] : []),
                ].map(({ count, ...o }) => ({ ...o, hint: `${count} app${count === 1 ? '' : 's'}` }))}
                busy={busy}
                onRefresh={onRefresh}
              />
            )}
          </>
        }
      />

      {project && (
        <ProjectSettings
          open={settings}
          project={project}
          map={map}
          onMapChange={reloadMap}
          onSaved={(p) => {
            setProject(p)
            setSettings(false)
            load()
          }}
          onClose={() => setSettings(false)}
        />
      )}
      {error && <Alert className="mb-6">{error}</Alert>}

      {/* With groups, each group's page holds its rollout; here only the ungrouped one. */}
      <RolloutPanel repoId={repo_id} isAdmin={isAdmin} canRetry={(app) => can(user, 'approver', repo_id, app)} ungroupedOnly={groups.length > 0} onChange={load} />

      {loading ? (
        <Spinner label="Reading the manifests..." />
      ) : apps.length === 0 && groups.length === 0 && map ? (
        <EmptyState
          icon={Boxes}
          title="No Applications yet"
          description={map.partial ? 'The Applications you have permission on show up here.' : `Add an Application manifest in ${project?.manifests_dir ? project.manifests_dir + '/' : 'the repository root'} (apiVersion: towercrane.io/v1alpha1) to let TowerCrane manage an environment.`}
        />
      ) : (
        <div className="space-y-8">
          {groups.length > 0 && (
            <section aria-labelledby="groups-heading">
              <h2 id="groups-heading" className="mb-3 flex items-center gap-2 text-base font-semibold text-ink">
                <Layers className="h-4 w-4 text-primary" aria-hidden="true" /> Groups
              </h2>
              <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
                {groups.map((g) => (
                  <GroupCard key={g.name} repoId={repo_id} group={g} apps={apps.filter((a) => a.group === g.name)} />
                ))}
              </div>
            </section>
          )}
          {ungrouped.length > 0 && (
            <section aria-label="Applications without group" className="space-y-3">
              {groups.length > 0 && (
                <h2 className="flex items-center gap-2 text-base font-semibold text-ink">
                  <Boxes className="h-4 w-4 text-primary" aria-hidden="true" /> Without group
                </h2>
              )}
              <ApplicationGrid repoId={repo_id} apps={ungrouped} />
            </section>
          )}
        </div>
      )}
    </Layout>
  )
}

export function ApplicationGrid({ repoId, apps }: { repoId: string; apps: MapApplication[] }) {
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
      {apps.map((app) => (
        <ApplicationCard key={app.name} repoId={repoId} app={app} />
      ))}
    </div>
  )
}

function ApplicationCard({ repoId, app }: { repoId: string; app: MapApplication }) {
  const lock = useLocks(repoId).ofApp(app.name)
  return (
    <Link
      to={`/projects/${repoId}/apps/${encodeURIComponent(app.name)}`}
      className="group block rounded-xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
    >
      <Card className="h-full transition group-hover:border-primary/40 group-hover:shadow-pop">
        <CardBody className="space-y-3">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <p className="min-w-0 truncate font-mono text-base font-semibold text-ink group-hover:text-primary">
              <InstanceName name={app.name} />
            </p>
            <span className="flex flex-shrink-0 items-center gap-1.5">
              <LockBadge lock={lock} />
              <StatusBadge {...syncStatus[app.status ?? 'unknown']} />
            </span>
          </div>
          <ApplicationMeta app={app} />
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line pt-3 text-xs text-muted">
            <span>{app.resource_count} blocks</span>
            {app.depends_on.length > 0 && (
              <span className="flex items-center gap-1">
                <Link2 className="h-3.5 w-3.5" /> after {appNames(app.depends_on)}
              </span>
            )}
            {app.promotion.length > 0 && <span>promoted after {groupsOf(app.promotion).join(', ')}</span>}
          </div>
        </CardBody>
      </Card>
    </Link>
  )
}

/** Distinct groups of instance names ("vpc@sandbox" -> "sandbox"). */
function groupsOf(instances: string[]): string[] {
  return [...new Set(instances.map((n) => n.split('@')[1] ?? n))]
}
