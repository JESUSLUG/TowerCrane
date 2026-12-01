import { FormEvent, useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { CheckCircle2, Layers, Trash2, XCircle } from 'lucide-react'
import { projectAPI, type Project, type ProjectRepository } from '../api/projects'
import { apiError, integrationAPI, type CloudAccount } from '../api/admin'
import { listConnectedRepositories } from '../pages/ProjectsPage'
import { Dialog } from './ui/Dialog'
import { useConfirm } from './ui/ConfirmDialog'
import { Button } from './ui/Button'
import { Alert } from './ui/Alert'
import { Field, Input } from './ui/Field'
import { ChipPicker } from './ChipPicker'
import { toast } from '../lib/toast'
import { forgetProject } from '../hooks/useProject'
import type { ResourceMap } from '../api/resourceMap'
import { GroupAccountActions, OverrideSummary } from './GroupAccountOverride'
import { cloudAccountStatus } from './GroupCloud'
import { StatusBadge } from './ui/StatusBadge'

/** Admins: rename a project, change its code repositories and cloud accounts, or delete it. */
export function ProjectSettings({
  project,
  open,
  map,
  onSaved,
  onClose,
  onMapChange,
}: {
  project: Project
  open: boolean
  /** The manifests' view: its groups and the account each one runs with. */
  map?: ResourceMap | null
  onSaved: (p: Project) => void
  onClose: () => void
  onMapChange: () => void
}) {
  const navigate = useNavigate()
  const confirm = useConfirm()
  const [repos, setRepos] = useState<ProjectRepository[]>([])
  const [accounts, setAccounts] = useState<CloudAccount[]>([])
  const [name, setName] = useState(project.name)
  const [sources, setSources] = useState(project.source_repositories.map((r) => r.id))
  const [cloud, setCloud] = useState(project.cloud_account_ids)
  const [manifestsDir, setManifestsDir] = useState(project.manifests_dir || '/')
  const [saving, setSaving] = useState(false)
  const managed = Boolean(project.manifest_file)
  const [error, setError] = useState<string | null>(null)
  // Each time it opens, start from the saved project (not a half-edited form).
  useEffect(() => {
    if (!open) return
    setName(project.name)
    setSources(project.source_repositories.map((r) => r.id))
    setCloud(project.cloud_account_ids)
    setManifestsDir(project.manifests_dir || '/')
    setError(null)
  }, [open, project])

  useEffect(() => {
    if (!open) return
    listConnectedRepositories()
      .then(setRepos)
      .catch(() => undefined)
    integrationAPI
      .cloudAccounts()
      .then(setAccounts)
      .catch(() => undefined)
  }, [open])

  const save = async (e?: FormEvent) => {
    e?.preventDefault()
    setSaving(true)
    setError(null)
    try {
      onSaved(
        await projectAPI.update(
          project.id,
          { name, source_repository_ids: sources, cloud_account_ids: cloud, manifests_dir: manifestsDir },
        ),
      )
      toast.success('Project settings saved')
    } catch (err) {
      setError(apiError(err, 'Failed to save the project'))
    } finally {
      setSaving(false)
    }
  }

  const remove = async () => {
    const ok = await confirm({
      title: `Delete project ${project.name}?`,
      description: 'TowerCrane forgets the project and its history. Its repositories stay connected and nothing in the cloud is touched.',
      confirmLabel: 'Delete project',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await projectAPI.remove(project.id)
      forgetProject(project.id)
      toast.success(`Project ${project.name} deleted`)
      navigate('/projects')
    } catch (err) {
      toast.error(apiError(err, 'Failed to delete the project'))
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissable={!saving}
      size="lg"
      title="Project settings"
      description={
        <>
          Manifests come from <code className="font-mono">{project.config_repository.full_name}</code>.{' '}
          {managed
            ? `Everything else is defined in ${project.manifest_file}: change it with a pull request.`
            : 'Applications can only run code from the repositories and use the cloud accounts chosen here.'}
        </>
      }
      footer={
        <>
          {managed ? (
            <span className="mr-auto text-xs text-muted">To remove the project, delete {project.manifest_file}.</span>
          ) : (
            <Button variant="ghost" className="mr-auto text-danger hover:bg-danger-soft hover:text-danger" onClick={remove} disabled={saving}>
              <Trash2 className="h-4 w-4" /> Delete project
            </Button>
          )}
          {managed ? (
            <Button variant="secondary" onClick={onClose}>
              Close
            </Button>
          ) : (
            <>
              <Button variant="secondary" onClick={onClose} disabled={saving}>
                Cancel
              </Button>
              <Button type="submit" form="project-settings-form" variant="primary" loading={saving}>
                Save changes
              </Button>
            </>
          )}
        </>
      }
    >
      <form id="project-settings-form" onSubmit={save} className="space-y-5">
        {error && (
          <Alert onDismiss={() => setError(null)}>{error}</Alert>
        )}
        {!managed && (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <Field label="Name">
              <Input value={name} onChange={(e) => setName(e.target.value)} required data-autofocus />
            </Field>
            <Field label="Manifests folder" hint="/ = the whole repository is configuration">
              <Input mono value={manifestsDir} onChange={(e) => setManifestsDir(e.target.value)} />
            </Field>
          </div>
        )}
        {!managed && (
          <div>
            <p className="mb-2 text-sm font-medium text-ink">Code repositories</p>
            <ChipPicker
              options={repos.filter((r) => r.id !== project.id).map((r) => ({ id: r.id, label: r.full_name }))}
              selected={sources}
              onChange={setSources}
              empty="Connect more repositories in Repositories"
            />
          </div>
        )}
        {managed ? (
          <ManagedCloudAccounts project={project} accounts={accounts} />
        ) : (
          <div>
            <p className="mb-2 text-sm font-medium text-ink">Cloud accounts</p>
            <ChipPicker
              options={accounts.map((a) => ({ id: a.id, label: a.name }))}
              selected={cloud}
              onChange={setCloud}
              empty="Add cloud accounts in Integrations"
            />
          </div>
        )}
        {(map?.groups?.length ?? 0) > 0 && (
          <div>
            <p className="mb-1 text-sm font-medium text-ink">Groups</p>
            <p className="mb-2 text-xs text-muted">
              Each group runs with the account its manifest names. In an emergency you can switch one to another account; it is recorded and
              ends when you go back or the manifest changes.
            </p>
            <ul className="divide-y divide-line rounded-lg border border-line">
              {map!.groups!.map((g) => (
                <li key={g.name} className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
                  <div className="min-w-0 space-y-1">
                    <p className="flex flex-wrap items-center gap-2 text-sm">
                      <Layers className="h-4 w-4 text-primary" aria-hidden="true" />
                      <span className="font-semibold text-ink">{g.name}</span>
                      <code className="font-mono text-xs text-ink">{g.override?.cloud_account ?? g.cloud_account}</code>
                      {g.override && <code className="font-mono text-xs text-muted line-through">{g.cloud_account}</code>}
                      {g.cloud_account_status !== 'attached' && <StatusBadge {...cloudAccountStatus[g.cloud_account_status]} />}
                    </p>
                    <OverrideSummary group={g} />
                  </div>
                  <GroupAccountActions projectId={project.id} group={g} onChanged={onMapChange} />
                </li>
              ))}
            </ul>
          </div>
        )}
      </form>
    </Dialog>
  )
}

/** Cloud accounts of a project defined by project.yaml: the ones it declares, read-only (GitOps). */
function ManagedCloudAccounts({ project, accounts }: { project: Project; accounts: CloudAccount[] }) {
  const declared = project.requested_cloud_accounts
  const known = new Set(accounts.map((a) => a.name))

  return (
    <div>
      <p className="mb-1 text-sm font-medium text-ink">Cloud accounts</p>
      <p className="mb-2 text-xs text-muted">
        Declared in <code className="font-mono">spec.cloudAccounts</code> of {project.manifest_file}: usable as soon as they are merged. Any
        other account is only reachable with an emergency switch below.
      </p>
      {declared.length === 0 ? (
        <p className="text-sm text-muted">{project.manifest_file} declares none.</p>
      ) : (
        <ul className="flex flex-wrap gap-1.5">
          {declared.map((name) =>
            known.has(name) || accounts.length === 0 ? (
              <li key={name} className="inline-flex h-7 items-center gap-1 rounded-full bg-primary-soft px-3 font-mono text-xs text-primary-ink">
                <CheckCircle2 className="h-3 w-3" aria-hidden="true" /> {name}
              </li>
            ) : (
              <li
                key={name}
                title="Not in TowerCrane: create it in Integrations"
                className="inline-flex h-7 items-center gap-1 rounded-full bg-danger-soft px-3 font-mono text-xs text-danger-ink"
              >
                <XCircle className="h-3 w-3" aria-hidden="true" /> {name} · missing
              </li>
            )
          )}
        </ul>
      )}
    </div>
  )
}
