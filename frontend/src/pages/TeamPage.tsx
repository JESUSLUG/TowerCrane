import { useCallback, useEffect, useState } from 'react'
import { Navigate } from 'react-router-dom'
import { Check, Copy, KeyRound, Mail, Plus, RefreshCw, Trash2, UserMinus, Users, X } from 'lucide-react'
import { Layout } from '../components/Layout'
import { GrantDialog } from '../components/GrantDialog'
import { RoleBadge } from '../components/RoleBadge'
import { GithubIcon } from '../components/ui/GithubIcon'
import { Card, CardBody, CardHeader, CardTitle } from '../components/ui/Card'
import { Button } from '../components/ui/Button'
import { Badge } from '../components/ui/Badge'
import { Alert } from '../components/ui/Alert'
import { Spinner } from '../components/ui/Spinner'
import { EmptyState } from '../components/ui/EmptyState'
import { PageHeader } from '../components/ui/PageHeader'
import { Avatar } from '../components/ui/Avatar'
import { CodeBlock } from '../components/ui/CodeBlock'
import { Field, Input } from '../components/ui/Field'
import { Dialog } from '../components/ui/Dialog'
import { useConfirm } from '../components/ui/ConfirmDialog'
import { toast } from '../lib/toast'
import { useAuth } from '../hooks/useAuth'
import { useAuthStore } from '../store/authStore'
import { adminAPI, apiError, invitationAPI, type Invitation, type NewGrant, type Permission, type ProjectScope, type TeamUser } from '../api/admin'
import { atLeast, roleDescriptions, roleLabels, roles, scopeLabel, type Grant, type Scope } from '../lib/roles'

/** Who the open dialog gives a role to. */
type Target = { kind: 'user'; user: TeamUser } | { kind: 'invite' }

const accessExample = `spec:
  access:
    - team: acme/infra
      role: approver
    - team: acme/developers
      role: approver
      groups: [sandbox, qa]`

const displayName = (u: TeamUser) => u.name || u.github_login || u.email

/**
 * Who has which role, and where. People get theirs here; GitHub teams, in the
 * project.yaml of each project, so here they are only shown.
 */
export function TeamPage() {
  const { user } = useAuth()
  const [users, setUsers] = useState<TeamUser[]>([])
  const [permissions, setPermissions] = useState<Permission[]>([])
  const [adminTeams, setAdminTeams] = useState<string[]>([])
  const [projects, setProjects] = useState<ProjectScope[]>([])
  const [invitations, setInvitations] = useState<Invitation[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const [target, setTarget] = useState<Target | null>(null)
  const [email, setEmail] = useState('')
  const [inviteLink, setInviteLink] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const confirm = useConfirm()

  const isAdmin = atLeast(user?.role, 'admin')
  const load = useCallback(
    () =>
      Promise.all([adminAPI.listUsers(), adminAPI.listPermissions(), adminAPI.listScopes(), invitationAPI.list()])
        .then(([u, p, s, i]) => {
          setUsers(u)
          setPermissions(p.permissions)
          setAdminTeams(p.admin_teams)
          setProjects(s)
          setInvitations(i)
          setError(null)
        })
        .catch((err) => setError(apiError(err, 'Failed to load the team')))
        .finally(() => setLoading(false)),
    []
  )
  useEffect(() => {
    if (isAdmin) load()
  }, [isAdmin, load])

  if (user && !isAdmin) {
    return <Navigate to="/dashboard" replace />
  }

  const where = (s: Scope) => scopeLabel(s, (id) => projects.find((p) => p.project_id === id)?.name)

  // Your own permissions may have changed too: the rest of the app follows them.
  const reload = async () => {
    await useAuthStore.getState().fetchCurrentUser()
    if (atLeast(useAuthStore.getState().user?.role, 'admin')) await load()
  }

  const refresh = async () => {
    setRefreshing(true)
    try {
      const problems = await adminAPI.refreshPermissions()
      if (problems.length === 0) toast.success('Team permissions are up to date with GitHub')
      else
        toast.error(
          <ul className="space-y-1">
            {problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>,
          { title: 'Not everything could be updated' }
        )
      await reload()
    } catch (err) {
      toast.error(apiError(err, 'Refresh failed'))
    } finally {
      setRefreshing(false)
    }
  }

  const open = (next: Target) => {
    setEmail('')
    setTarget(next)
  }

  const confirmOwnAdmin = () =>
    confirm({
      title: 'Remove your own admin role?',
      description: 'You lose access to Team and Integrations right away, unless a GitHub team or the server config still makes you an admin.',
      confirmLabel: 'Change my role',
      tone: 'danger',
    })

  const give = async (grant: NewGrant) => {
    if (!target) return
    if (target.kind === 'invite') {
      const res = await invitationAPI.create(email, grant)
      setInvitations((list) => [res.invitation, ...list])
      setCopied(false)
      setInviteLink(res.invite_url)
      setTarget(null)
      return
    }
    // A role on the same place replaces the one there: here, your own admin.
    if (target.user.id === user?.id && !grant.project_id && grant.role !== 'admin') {
      const isOwnAdmin = permissions.some((p) => p.user_id === user.id && p.role === 'admin')
      if (isOwnAdmin && !(await confirmOwnAdmin())) return
    }
    const given = await adminAPI.setPermission(target.user.id, grant)
    setTarget(null)
    toast.success(`${displayName(target.user)} is now ${roleLabels[grant.role]} · ${given.map(where).join(', ')}`)
    await reload()
  }

  const remove = async (p: Permission, name: string) => {
    const own = p.user_id === user?.id && p.role === 'admin'
    const ok = own
      ? await confirmOwnAdmin()
      : await confirm({
          title: 'Remove this permission?',
          description: `${name} stops being ${roleLabels[p.role]} on ${where(p)} right away. Other permissions stay.`,
          confirmLabel: 'Remove permission',
          tone: 'danger',
        })
    if (!ok) return
    try {
      await adminAPI.deletePermission(p.id)
      toast.success('Permission removed')
      await reload()
    } catch (err) {
      toast.error(apiError(err, 'Failed to remove the permission'))
    }
  }

  const removePerson = async (u: TeamUser) => {
    const ok = await confirm({
      title: `Remove ${displayName(u)}?`,
      description: 'Their session ends now and they can\'t sign in again until an admin invites them. What they did stays in the history.',
      confirmLabel: 'Remove person',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await adminAPI.removeUser(u.id)
      toast.success(`${displayName(u)} removed`)
      await load()
    } catch (err) {
      toast.error(apiError(err, 'Failed to remove this person'))
    }
  }

  const revoke = async (inv: Invitation) => {
    const ok = await confirm({
      title: 'Revoke this invitation?',
      description: `The link sent to ${inv.email} stops working. You can invite them again later.`,
      confirmLabel: 'Revoke',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await invitationAPI.revoke(inv.id)
      setInvitations((list) => list.filter((x) => x.id !== inv.id))
      toast.success(`Invitation for ${inv.email} revoked`)
    } catch (err) {
      toast.error(apiError(err, 'Failed to revoke the invitation'))
    }
  }

  const copyLink = async () => {
    if (!inviteLink) return
    try {
      await navigator.clipboard.writeText(inviteLink)
      setCopied(true)
    } catch {
      setCopied(false)
      toast.error("Couldn't copy: select the link and copy it by hand")
    }
  }

  const pendingInvitations = invitations.filter((i) => !i.accepted_at && new Date(i.expires_at).getTime() > Date.now())

  const teamPermissions = permissions.filter((p) => p.team)
  const missing = permissions.filter((p) => p.missing).length

  return (
    <Layout>
      <PageHeader
        title="Team"
        description="Who can do what, and where. Permissions add up: a person has their own and the ones of their GitHub teams."
        actions={
          <Button variant="secondary" onClick={refresh} loading={refreshing} title="Read every project.yaml and the members of the GitHub teams now">
            {!refreshing && <RefreshCw className="h-4 w-4" />}
            Refresh permissions
          </Button>
        }
        actionsNote="Reads every project.yaml and who is in each GitHub team"
      />

      {error && <Alert className="mb-6">{error}</Alert>}
      {missing > 0 && (
        <Alert tone="attention" className="mb-6">
          {missing === 1 ? 'One permission gives' : `${missing} permissions give`} nothing. The reason is next to{' '}
          {missing === 1 ? 'it' : 'each one'} below.
        </Alert>
      )}

      <GrantDialog
        open={target !== null}
        title={
          target?.kind === 'user' ? `Give ${displayName(target.user)} a role` : 'Invite someone'
        }
        description={target?.kind === 'invite' ? 'You get a link to send them. They start with this role; you can give them more later.' : undefined}
        submitLabel={target?.kind === 'invite' ? 'Create invite link' : 'Give role'}
        projects={projects}
        onSubmit={give}
        onClose={() => setTarget(null)}
      >
        {target?.kind === 'invite' && (
          <Field label="Email">
            <Input type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="name@company.com" required data-autofocus />
          </Field>
        )}
      </GrantDialog>

      <Dialog
        open={inviteLink !== null}
        onClose={() => setInviteLink(null)}
        size="sm"
        title="Invitation created"
        description="Send this link to the invitee. It is shown only once, works a single time and expires in 7 days."
        footer={
          <Button variant="primary" onClick={() => setInviteLink(null)}>
            Done
          </Button>
        }
      >
        <div className="flex items-center gap-2">
          <Input readOnly mono value={inviteLink ?? ''} onFocus={(e) => e.currentTarget.select()} aria-label="Invitation link" className="flex-1" />
          <Button variant={copied ? 'secondary' : 'primary'} onClick={copyLink} data-autofocus>
            {copied ? <Check className="h-4 w-4" /> : <Copy className="h-4 w-4" />} {copied ? 'Copied' : 'Copy'}
          </Button>
        </div>
      </Dialog>

      <div className="mb-6 grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
        {roles.map((r) => (
          <div key={r} className="rounded-xl border border-line bg-surface px-4 py-3">
            <RoleBadge role={r} />
            <p className="mt-2 text-xs text-muted">{roleDescriptions[r]}</p>
          </div>
        ))}
      </div>

      {loading ? (
        <Spinner label="Loading team..." />
      ) : (
        <div className="space-y-6">
          <Card>
            <CardHeader>
              <CardTitle title="People" />
            </CardHeader>
            <ul className="divide-y divide-line">
              {users.map((u) => {
                const own = permissions.filter((p) => p.user_id === u.id)
                const fromTeams = u.permissions.filter((p) => p.team)
                return (
                  <li key={u.id} aria-label={displayName(u)} className="flex flex-col gap-3 px-6 py-4 lg:flex-row lg:items-start">
                    <div className="flex min-w-0 items-center gap-2.5 lg:w-60 lg:flex-shrink-0">
                      <Avatar src={u.avatar_url} name={displayName(u)} className="h-7 w-7" />
                      <div className="min-w-0 text-sm">
                        <p className="truncate font-medium text-ink">{displayName(u)}</p>
                        <p className="truncate text-xs text-muted">{u.github_login ? `@${u.github_login}` : u.email}</p>
                      </div>
                    </div>
                    <ul className="min-w-0 flex-1 space-y-1.5 text-sm">
                      {u.bootstrap && (
                        <PermissionLine grant={{ role: 'admin' }} where="Everything">
                          <Badge tone="neutral" title="Listed in TOWERCRANE_ADMINS on the server, or in a team that is">
                            <KeyRound className="h-3 w-3" /> Server config
                          </Badge>
                        </PermissionLine>
                      )}
                      {own.map((p) => (
                        <PermissionLine key={p.id} grant={p} where={where(p)} missing={p.missing}>
                          <button
                            type="button"
                            onClick={() => remove(p, displayName(u))}
                            aria-label={`Remove ${roleLabels[p.role]} on ${where(p)} from ${displayName(u)}`}
                            title="Remove permission"
                            className="rounded p-1 text-muted transition hover:bg-subtle hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
                          >
                            <X className="h-3.5 w-3.5" />
                          </button>
                        </PermissionLine>
                      ))}
                      {fromTeams.map((p, i) => (
                        <PermissionLine key={i} grant={p} where={where(p)}>
                          <Badge tone="neutral" title="From a GitHub team">
                            <GithubIcon className="h-3 w-3" /> @{p.team}
                          </Badge>
                        </PermissionLine>
                      ))}
                      {!u.role && <li className="text-xs text-muted">No permissions: can sign in, but sees nothing.</li>}
                    </ul>
                    <div className="flex flex-shrink-0 items-center gap-1">
                      <Button size="sm" variant="secondary" onClick={() => open({ kind: 'user', user: u })} aria-label={`Give ${displayName(u)} a role`}>
                        <Plus className="h-4 w-4" /> Give role
                      </Button>
                      {u.id !== user?.id && !u.bootstrap && (
                        <Button size="sm" variant="ghost" onClick={() => removePerson(u)} aria-label={`Remove ${displayName(u)}`} title="Remove person">
                          <UserMinus className="h-4 w-4" />
                        </Button>
                      )}
                    </div>
                  </li>
                )
              })}
            </ul>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle
                icon={<GithubIcon className="h-5 w-5" />}
                title="GitHub teams"
                description={
                  <>
                    Each project gives its roles to teams in its <code className="font-mono">project.yaml</code>, with a pull request. Changes of
                    members in GitHub arrive within 15 minutes, or right away with Refresh permissions.
                  </>
                }
              />
            </CardHeader>
            <CardBody>
              {teamPermissions.length === 0 && adminTeams.length === 0 ? (
                <EmptyState
                  icon={Users}
                  title="No teams yet"
                  description="Give them a role in a project.yaml and merge it:"
                  action={<CodeBlock content={accessExample} className="text-left" />}
                />
              ) : (
                <ul className="divide-y divide-line rounded-lg border border-line">
                  {adminTeams.map((t) => (
                    <TeamRow key={t} team={t} grant={{ role: 'admin' }} where="Everything">
                      <span className="text-xs text-muted">Server config</span>
                    </TeamRow>
                  ))}
                  {teamPermissions.map((p) => (
                    <TeamRow key={p.id} team={p.team ?? ''} grant={p} where={where(p)} missing={p.missing}>
                      {p.project_id ? (
                        p.url && (
                          <a href={p.url} target="_blank" rel="noreferrer" className="font-mono text-xs text-primary hover:underline">
                            {p.file}
                          </a>
                        )
                      ) : (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => remove(p, `@${p.team}`)}
                          aria-label={`Remove ${roleLabels[p.role]} on ${where(p)} from @${p.team}`}
                          title="Remove permission"
                        >
                          <Trash2 className="h-4 w-4" />
                        </Button>
                      )}
                    </TeamRow>
                  ))}
                </ul>
              )}
            </CardBody>
          </Card>

          <Card>
            <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
              <CardTitle
                icon={<Mail className="h-5 w-5 text-primary" />}
                title="Invitations"
                description="People outside your connected GitHub organizations can only join with an invitation. Links are single-use and expire after 7 days."
              />
              <Button onClick={() => open({ kind: 'invite' })} className="flex-shrink-0">
                <Plus className="h-4 w-4" /> Invite someone
              </Button>
            </CardHeader>
            {pendingInvitations.length > 0 && (
              <CardBody>
                <ul className="divide-y divide-line rounded-lg border border-line">
                  {pendingInvitations.map((inv) => (
                    <li key={inv.id} className="flex flex-col gap-2 px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between sm:gap-3">
                      <div className="min-w-0">
                        <p className="truncate text-sm text-ink">{inv.email}</p>
                        <p className="text-xs text-muted">Expires {new Date(inv.expires_at).toLocaleDateString()}</p>
                      </div>
                      <div className="flex items-center justify-between gap-2">
                        <ul className="space-y-1.5 text-sm">
                          {inv.permissions.map((g, i) => (
                            <PermissionLine key={i} grant={g} where={where(g)} />
                          ))}
                        </ul>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => revoke(inv)}
                          aria-label={`Revoke invitation for ${inv.email}`}
                          title="Revoke invitation"
                        >
                          <Trash2 className="h-4 w-4" />
                        </Button>
                      </div>
                    </li>
                  ))}
                </ul>
              </CardBody>
            )}
          </Card>
        </div>
      )}
    </Layout>
  )
}

function TeamRow({ team, children, ...line }: { team: string; grant: Grant; where: string; missing?: string; children?: React.ReactNode }) {
  return (
    <li className="flex flex-col gap-2 px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between">
      <span className="min-w-0 break-all font-mono text-sm text-ink">@{team}</span>
      <ul className="text-sm">
        <PermissionLine {...line}>{children}</PermissionLine>
      </ul>
    </li>
  )
}

/** "Approver  platform / sandbox", plus what comes after it. */
function PermissionLine({ grant, where, missing, children }: { grant: Grant; where: string; missing?: string; children?: React.ReactNode }) {
  return (
    <li className="flex flex-wrap items-center gap-2">
      <RoleBadge role={grant.role} />
      <span className="text-ink">{where}</span>
      {missing && <Badge tone="attention">{missing}</Badge>}
      {children}
    </li>
  )
}
