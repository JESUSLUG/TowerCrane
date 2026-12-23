import { FormEvent, ReactNode, useEffect, useState } from 'react'
import { apiError, type NewGrant, type ProjectScope } from '../api/admin'
import { roleDescriptions, roleLabels, roles, type Role } from '../lib/roles'
import { cn } from '../lib/utils'
import { Alert } from './ui/Alert'
import { Button } from './ui/Button'
import { Dialog } from './ui/Dialog'
import { Field, Select } from './ui/Field'

/**
 * Asks for a role and where it applies: everything, a project, or some of its
 * groups and Applications. children are the fields that say who gets it.
 */
export function GrantDialog({
  open,
  title,
  description,
  submitLabel,
  projects,
  onSubmit,
  onClose,
  children,
}: {
  open: boolean
  title: ReactNode
  description?: ReactNode
  submitLabel: string
  projects: ProjectScope[]
  /** Rejects to keep the dialog open and show the reason. */
  onSubmit: (grant: NewGrant) => Promise<void>
  onClose: () => void
  children?: ReactNode
}) {
  const [role, setRole] = useState<Role>('read-only')
  // null: not chosen yet, so nobody gets a role everywhere by accident.
  const [projectId, setProjectId] = useState<string | null>(null)
  const [groups, setGroups] = useState<string[]>([])
  const [applications, setApplications] = useState<string[]>([])
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!open) return
    setRole('read-only')
    setProjectId(null)
    setGroups([])
    setApplications([])
    setError(null)
  }, [open])

  const project = role === 'admin' ? undefined : projects.find((p) => p.project_id === projectId)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setSaving(true)
    setError(null)
    try {
      await onSubmit(project ? { role, project_id: project.project_id, groups, applications } : { role })
    } catch (err) {
      setError(apiError(err, 'Failed to save the permission'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      dismissable={!saving}
      title={title}
      description={description}
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            Cancel
          </Button>
          <Button type="submit" form="grant-form" variant="primary" loading={saving}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form id="grant-form" onSubmit={submit} className="space-y-4">
        {error && <Alert>{error}</Alert>}
        {children}
        <Field label="Role" hint={roleDescriptions[role]}>
          <Select value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {roles.map((r) => (
              <option key={r} value={r}>
                {roleLabels[r]}
              </option>
            ))}
          </Select>
        </Field>
        {role !== 'admin' && (
          <Field label="Where">
            <Select
              required
              value={projectId ?? 'choose'}
              onChange={(e) => {
                setProjectId(e.target.value)
                setGroups([])
                setApplications([])
              }}
              // The placeholder isn't an answer.
              ref={(el) => el?.setCustomValidity(projectId === null ? 'Choose where it applies' : '')}
            >
              <option value="choose" disabled>
                Choose a project
              </option>
              {projects.map((p) => (
                <option key={p.project_id} value={p.project_id}>
                  {p.name}
                </option>
              ))}
              <option value="">Everything</option>
            </Select>
          </Field>
        )}
        {project && (
          <>
            <Choices
              label="Groups"
              hint="None: the whole project."
              options={project.groups}
              selected={groups}
              onChange={(next) => {
                setGroups(next)
                // An Application that none of the chosen groups has is no choice.
                const left = applicationNames(project, next)
                setApplications((names) => names.filter((n) => left.includes(n)))
              }}
            />
            <Choices
              label="Applications"
              hint={groups.length > 0 ? 'None: all of them in those groups.' : 'None: all of them. Those you choose, in every group they are in.'}
              options={applicationNames(project, groups)}
              selected={applications}
              onChange={setApplications}
            />
            <p className="text-xs text-muted">
              Applies to <span className="text-ink">{places(project, groups, applications).join(', ')}</span>
            </p>
          </>
        )}
        {project && !project.known && (
          <p className="text-xs text-muted">TowerCrane couldn't read all the manifests of this project, so some groups or Applications may be missing here.</p>
        )}
      </form>
    </Dialog>
  )
}

/** The Applications of a project, or only the ones in some groups. */
function applicationNames(project: ProjectScope, groups: string[]): string[] {
  const inGroups = project.applications.filter((a) => groups.length === 0 || groups.includes(a.group ?? ''))
  return [...new Set(inGroups.map((a) => a.application))].sort()
}

/** What the choices give, as the backend resolves them. */
function places(project: ProjectScope, groups: string[], applications: string[]): string[] {
  if (applications.length > 0) {
    return project.applications
      .filter((a) => applications.includes(a.application) && (groups.length === 0 || groups.includes(a.group ?? '')))
      .map((a) => [project.name, a.group, a.application].filter(Boolean).join(' / '))
  }
  return groups.length > 0 ? groups.map((g) => `${project.name} / ${g}`) : [`all of ${project.name}`]
}

function Choices({
  label,
  hint,
  options,
  selected,
  onChange,
}: {
  label: string
  hint: string
  options: string[]
  selected: string[]
  onChange: (selected: string[]) => void
}) {
  if (options.length === 0) return null
  return (
    <fieldset>
      <legend className="mb-1.5 text-sm font-medium text-ink">{label}</legend>
      <div className="flex max-h-40 flex-wrap gap-2 overflow-y-auto">
        {options.map((o) => (
          <label
            key={o}
            className={cn(
              'flex cursor-pointer items-center gap-2 rounded-control border px-3 py-1.5 text-sm transition',
              selected.includes(o) ? 'border-primary text-ink' : 'border-line-strong text-muted hover:text-ink'
            )}
          >
            <input
              type="checkbox"
              className="accent-primary"
              checked={selected.includes(o)}
              onChange={(e) => onChange(e.target.checked ? [...selected, o] : selected.filter((x) => x !== o))}
            />
            {o}
          </label>
        ))}
      </div>
      <p className="mt-1 text-xs text-muted">{hint}</p>
    </fieldset>
  )
}
