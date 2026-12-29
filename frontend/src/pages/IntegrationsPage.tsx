import { FormEvent, useCallback, useEffect, useRef, useState } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import { useTabParam } from '../hooks/useTabParam'
import { Dialog } from '../components/ui/Dialog'
import { useConfirm } from '../components/ui/ConfirmDialog'
import { toast } from '../lib/toast'
import { Building2, Cloud, ExternalLink, Pencil, Plus, RefreshCw, ShieldCheck, Trash2, User as UserIcon } from 'lucide-react'
import { Layout } from '../components/Layout'
import { Card, CardBody, CardHeader, CardTitle } from '../components/ui/Card'
import { Button, ButtonLink } from '../components/ui/Button'
import { Alert } from '../components/ui/Alert'
import { Spinner } from '../components/ui/Spinner'
import { EmptyState } from '../components/ui/EmptyState'
import { PageHeader } from '../components/ui/PageHeader'
import { Tabs } from '../components/ui/Tabs'
import { StatusBadge } from '../components/ui/StatusBadge'
import { MetaLine } from '../components/ui/MetaLine'
import { Field, Input } from '../components/ui/Field'
import { GithubIcon } from '../components/ui/GithubIcon'
import { useAuth } from '../hooks/useAuth'
import { atLeast } from '../lib/roles'
import {
  apiError,
  integrationAPI,
  type CloudAccount,
  type GitHubIntegration,
  type NewCloudAccount,
} from '../api/admin'

const TABS = ['github', 'cloud'] as const

export function IntegrationsPage() {
  const { user } = useAuth()
  const [tab, setTab] = useTabParam(TABS, 'github')

  if (user && !atLeast(user.role, 'admin')) {
    return <Navigate to="/dashboard" replace />
  }

  return (
    <Layout>
      <PageHeader title="Integrations" description="Connect GitHub and the cloud accounts TowerCrane applies to." />

      <Tabs
        className="mb-6"
        aria-label="Integrations"
        value={tab}
        onChange={setTab}
        items={[
          { key: 'github', label: 'GitHub', icon: GithubIcon },
          { key: 'cloud', label: 'Cloud providers', icon: Cloud },
        ]}
      />

      {tab === 'github' ? <GitHubTab /> : <CloudTab />}
    </Layout>
  )
}

// --- GitHub ---------------------------------------------------------------------

function GitHubTab() {
  const [data, setData] = useState<GitHubIntegration | null>(null)
  const [error, setError] = useState<string | null>(null)
  const confirm = useConfirm()

  const load = useCallback(() => {
    integrationAPI
      .github()
      .then(setData)
      .catch((err) => setError(apiError(err, 'Failed to load the GitHub integration')))
  }, [])
  useEffect(load, [load])

  const [registering, setRegistering] = useState<number | null>(null)
  const register = async (id: number, login: string) => {
    setRegistering(id)
    try {
      await integrationAPI.addInstallation(id)
      load()
      toast.success(`${login} connected`)
    } catch (err) {
      toast.error(apiError(err, 'Failed to connect the installation'))
    } finally {
      setRegistering(null)
    }
  }

  const remove = async (id: number, login: string) => {
    const ok = await confirm({
      title: `Disconnect ${login}?`,
      description:
        'TowerCrane stops reading its repositories and its members can no longer sign in through it. The GitHub App stays installed on GitHub; uninstall it there if you also want that.',
      confirmLabel: 'Disconnect',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await integrationAPI.removeInstallation(id)
      load()
      toast.success(`${login} disconnected`)
    } catch (err) {
      toast.error(apiError(err, 'Failed to remove the installation'))
    }
  }

  if (!data) return error ? <Alert>{error}</Alert> : <Spinner label="Loading..." />

  return (
    <div className="space-y-6">

      {!data.app_configured ? (
        <Alert tone="attention">
          <p className="font-semibold">The TowerCrane GitHub App is not configured on the server</p>
          <p className="mt-1">
            Create a GitHub App (GitHub → Settings → Developer settings → GitHub Apps), then set{' '}
            <code className="font-mono">GITHUB_APP_ID</code>, <code className="font-mono">GITHUB_APP_SLUG</code>,{' '}
            <code className="font-mono">GITHUB_APP_PRIVATE_KEY_PATH</code> and{' '}
            <code className="font-mono">GITHUB_WEBHOOK_SECRET</code> in the backend and restart it. See docs/GITHUB_APP_SETUP.md.
          </p>
        </Alert>
      ) : (
        <Card>
          <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <CardTitle
              title="Connected accounts"
              description="Install the app on an organization (or your user account) and choose all repositories or only some. Members of connected organizations can sign in to TowerCrane."
            />
            {data.install_url && (
              <ButtonLink href={data.install_url} variant="primary" className="flex-shrink-0">
                <GithubIcon className="h-4 w-4" />
                Connect organization or repos
              </ButtonLink>
            )}
          </CardHeader>
          <CardBody>
            <p className="mb-4 text-xs text-muted">
              {data.poll_interval_seconds > 0
                ? `TowerCrane checks GitHub for new commits and pull requests every ${formatInterval(data.poll_interval_seconds)}. `
                : 'Polling is disabled (TOWERCRANE_POLL_INTERVAL=off). '}
              {data.webhook_secret
                ? 'Webhooks are enabled, so changes are picked up instantly.'
                : 'Webhooks are not configured (optional): set GITHUB_WEBHOOK_SECRET once TowerCrane has a public URL to react instantly.'}
            </p>
            {data.poll_interval_seconds === 0 && !data.webhook_secret && (
              <Alert className="mb-4">
                Neither polling nor webhooks are enabled: TowerCrane won't notice new commits or pull requests.
              </Alert>
            )}
            {data.app_error && <Alert className="mb-4">{data.app_error}</Alert>}
            {(data.pending_installations?.length ?? 0) > 0 && (
              <Alert tone="attention" className="mb-4">
                <p className="mb-2">The app is installed on these accounts but TowerCrane hasn't connected them yet. Connect only the ones you know:</p>
                <ul className="space-y-2">
                  {data.pending_installations!.map((inst) => (
                    <li key={inst.installation_id} className="flex items-center justify-between gap-3">
                      <span className="text-ink">
                        <span className="font-semibold">{inst.account_login}</span>{' '}
                        <span className="text-xs">
                          ({inst.account_type}, {inst.repository_selection === 'all' ? 'all repositories' : 'selected repositories'})
                        </span>
                      </span>
                      <Button size="sm" loading={registering === inst.installation_id} onClick={() => register(inst.installation_id, inst.account_login)}>
                        Connect
                      </Button>
                    </li>
                  ))}
                </ul>
              </Alert>
            )}
            {data.installations.length === 0 ? (
              <EmptyState
                icon={Building2}
                title="No GitHub accounts connected"
                description="Use “Connect organization or repos” to install the TowerCrane app."
              />
            ) : (
              <ul className="divide-y divide-line rounded-lg border border-line">
                {data.installations.map((inst) => (
                  <li key={inst.installation_id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                    <div className="flex items-center gap-3">
                      <span className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary-soft text-primary">
                        {inst.account_type === 'Organization' ? <Building2 className="h-4 w-4" /> : <UserIcon className="h-4 w-4" />}
                      </span>
                      <div>
                        <p className="font-medium text-ink">{inst.account_login}</p>
                        <MetaLine
                          items={[
                            inst.account_type,
                            inst.repository_selection === 'all' ? 'all repositories' : 'selected repositories',
                          ]}
                        />
                      </div>
                    </div>
                    <div className="flex gap-2">
                      {data.app_slug && (
                        <ButtonLink
                          variant="ghost"
                          size="sm"
                          href={
                            inst.account_type === 'Organization'
                              ? `https://github.com/organizations/${inst.account_login}/settings/installations/${inst.installation_id}`
                              : `https://github.com/settings/installations/${inst.installation_id}`
                          }
                        >
                          <ExternalLink className="h-4 w-4" /> Change repos
                        </ButtonLink>
                      )}
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => remove(inst.installation_id, inst.account_login)}
                        aria-label={`Disconnect ${inst.account_login}`}
                        title="Disconnect"
                      >
                        <Trash2 className="h-4 w-4" />
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </CardBody>
        </Card>
      )}

      <Alert tone="info">
        <p className="flex items-center gap-1.5 font-semibold">
          <ShieldCheck className="h-4 w-4" /> Block merges until policy changes are approved
        </p>
        <p className="mt-1">
          TowerCrane reports a <code className="font-mono">towercrane/policy</code> status on every pull request. In the
          repository's branch protection rules for the default branch, enable “Require status checks to pass” and select{' '}
          <code className="font-mono">towercrane/policy</code>.
        </p>
      </Alert>
    </div>
  )
}

function formatInterval(seconds: number): string {
  if (seconds % 60 === 0) {
    const m = seconds / 60
    return m === 1 ? 'minute' : `${m} minutes`
  }
  return `${seconds} seconds`
}

/**
 * GitHub sends admins here (the app's Setup URL) after installing the app or
 * changing its repositories. Anyone can make a link to this page, and install
 * a public app, so a new account is only connected if the admin says so.
 */
export function GitHubSetupCallback() {
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const confirm = useConfirm()
  const [error, setError] = useState<string | null>(null)
  const started = useRef(false) // asks once

  useEffect(() => {
    if (started.current) return
    started.current = true
    const id = Number(params.get('installation_id'))
    const connect = async () => {
      const { installations, pending_installations = [] } = await integrationAPI.github()
      const pending = pending_installations.find((i) => i.installation_id === id)
      if (pending) {
        const ok = await confirm({
          title: `Connect ${pending.account_login}?`,
          description:
            'Its members will be able to sign in to TowerCrane, and you can connect its repositories. Continue only if you have just installed the app there.',
          confirmLabel: 'Connect',
        })
        if (!ok) return
      }
      // One already connected: its choice of repositories may have changed.
      if (pending || installations.some((i) => i.installation_id === id)) await integrationAPI.addInstallation(id)
      if (pending) toast.success(`${pending.account_login} connected`)
    }
    connect()
      .then(() => navigate('/integrations', { replace: true }))
      .catch((err) => setError(apiError(err, 'Failed to connect the installation')))
  }, [params, navigate, confirm])

  return <Layout>{error ? <Alert>{error}</Alert> : <Spinner label="Connecting GitHub..." />}</Layout>
}

// --- Cloud providers --------------------------------------------------------------

const emptyAccount: NewCloudAccount = {
  name: '',
  aws_account_id: '',
  access_key_id: '',
  secret_access_key: '',
  region: 'us-east-1',
  endpoint_url: '',
}

function CloudTab() {
  const [accounts, setAccounts] = useState<CloudAccount[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [form, setForm] = useState<NewCloudAccount>(emptyAccount)
  const [showForm, setShowForm] = useState(false)
  // The account being edited; null when adding one.
  const [editing, setEditing] = useState<CloudAccount | null>(null)
  const [saving, setSaving] = useState(false)
  const [busy, setBusy] = useState<string | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const confirm = useConfirm()

  const load = useCallback(() => {
    integrationAPI
      .cloudAccounts()
      .then(setAccounts)
      .catch((err) => setError(apiError(err, 'Failed to load cloud accounts')))
  }, [])
  useEffect(load, [load])

  const set = (key: keyof NewCloudAccount) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setForm((f) => ({ ...f, [key]: e.target.value }))

  const openForm = (account: CloudAccount | null) => {
    setEditing(account)
    setForm(
      account
        ? {
            name: account.name,
            aws_account_id: account.aws_account_id,
            access_key_id: '',
            secret_access_key: '',
            region: account.region,
            endpoint_url: account.endpoint_url ?? '',
          }
        : emptyAccount
    )
    setFormError(null)
    setShowForm(true)
  }
  // Editing keeps the stored keys unless new ones are typed (both).
  const keysRequired = !editing || !!form.access_key_id || !!form.secret_access_key

  const save = async (e: FormEvent) => {
    e.preventDefault()
    setSaving(true)
    setFormError(null)
    try {
      const saved = editing ? await integrationAPI.updateCloudAccount(editing.id, form) : await integrationAPI.createCloudAccount(form)
      setShowForm(false)
      load()
      if (saved?.verify_error) toast.error(`Saved ${form.name}, but verification failed: ${saved.verify_error}`)
      else toast.success(`Cloud account ${form.name} ${editing ? 'updated' : 'added'}`)
    } catch (err) {
      setFormError(apiError(err, 'Failed to save the cloud account'))
    } finally {
      setSaving(false)
    }
  }

  const verify = async (id: string) => {
    setBusy(id)
    try {
      const updated = await integrationAPI.verifyCloudAccount(id)
      setAccounts((list) => list?.map((a) => (a.id === id ? updated : a)) ?? null)
      if (updated.verified_at && !updated.verify_error) toast.success(`${updated.name} verified`)
      else toast.error(`${updated.name} could not be verified${updated.verify_error ? `: ${updated.verify_error}` : ''}`)
    } catch (err) {
      toast.error(apiError(err, 'Failed to verify the account'))
    } finally {
      setBusy(null)
    }
  }

  const remove = async (account: CloudAccount) => {
    const ok = await confirm({
      title: `Delete cloud account ${account.name}?`,
      description:
        'Its keys are erased from TowerCrane and Applications that use it can no longer plan or apply. Nothing in AWS is deleted.',
      confirmLabel: 'Delete account',
      tone: 'danger',
      typeToConfirm: account.name,
    })
    if (!ok) return
    const id = account.id
    setBusy(id)
    try {
      await integrationAPI.deleteCloudAccount(id)
      setAccounts((list) => list?.filter((a) => a.id !== id) ?? null)
      toast.success(`Cloud account ${account.name} deleted`)
    } catch (err) {
      toast.error(apiError(err, 'Failed to delete the account'))
    } finally {
      setBusy(null)
    }
  }

  return (
    <div className="space-y-6">
      {error && <Alert>{error}</Alert>}
      <Dialog
        open={showForm}
        onClose={() => setShowForm(false)}
        dismissable={!saving}
        title={editing ? `Edit ${editing.name}` : 'Add AWS account'}
        description="TowerCrane verifies the keys when you save. They are encrypted at rest."
        footer={
          <>
            <Button variant="secondary" onClick={() => setShowForm(false)} disabled={saving}>
              Cancel
            </Button>
            <Button type="submit" form="cloud-account-form" loading={saving}>
              Save and verify
            </Button>
          </>
        }
      >
        <form id="cloud-account-form" onSubmit={save} className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {formError && (
            <Alert className="md:col-span-2" onDismiss={() => setFormError(null)}>
              {formError}
            </Alert>
          )}
          <Field label="Name" hint="Manifests refer to the account by this name.">
            <Input value={form.name} onChange={set('name')} placeholder="floci-dev" required data-autofocus />
          </Field>
          <Field label="AWS account ID" hint="12 digits. Floci uses 000000000000.">
            <Input mono value={form.aws_account_id} onChange={set('aws_account_id')} pattern="\d{12}" inputMode="numeric" required />
          </Field>
          <Field label="Access key ID" hint={editing ? 'Leave both keys empty to keep the current ones.' : undefined}>
            <Input
              mono
              value={form.access_key_id}
              onChange={set('access_key_id')}
              placeholder={editing?.access_key_id}
              required={keysRequired}
              autoComplete="off"
            />
          </Field>
          <Field label="Secret access key">
            <Input
              mono
              type="password"
              value={form.secret_access_key}
              onChange={set('secret_access_key')}
              required={keysRequired}
              autoComplete="new-password"
            />
          </Field>
          <Field label="Region">
            <Input mono value={form.region} onChange={set('region')} required />
          </Field>
          <Field label="Endpoint URL (optional)" hint="For Floci: http://localhost:4566 (http://floci:4566 if TowerCrane runs with docker compose). Leave empty for real AWS.">
            <Input mono value={form.endpoint_url} onChange={set('endpoint_url')} />
          </Field>
        </form>
      </Dialog>

      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <CardTitle
            title="AWS accounts"
            description="Access keys are encrypted at rest and only injected into tofu for repositories that use the account. IAM role support is coming later."
          />
          <Button
            onClick={() => openForm(null)}
            className="flex-shrink-0"
          >
            <Plus className="h-4 w-4" /> Add AWS account
          </Button>
        </CardHeader>

        <CardBody>
          {accounts === null ? (
            <Spinner />
          ) : accounts.length === 0 ? (
            <EmptyState icon={Cloud} title="No cloud accounts" description="Add an AWS account so TowerCrane can plan and apply." />
          ) : (
            <ul className="divide-y divide-line rounded-lg border border-line">
              {accounts.map((a) => (
                <li key={a.id} className="flex flex-col gap-3 px-4 py-3 md:flex-row md:items-center md:justify-between">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-ink">{a.name}</span>
                      <StatusBadge {...(a.verified_at ? { state: 'ok', label: 'Verified' } : { state: 'error', label: 'Not verified' })} />
                    </div>
                    <MetaLine items={['AWS', a.aws_account_id, a.access_key_id, a.region, a.endpoint_url]} />
                    {a.verify_error && <p className="break-words text-xs text-danger">{a.verify_error}</p>}
                  </div>
                  <div className="flex flex-shrink-0 gap-2">
                    <Button variant="secondary" size="sm" onClick={() => verify(a.id)} loading={busy === a.id}>
                      {busy !== a.id && <RefreshCw className="h-4 w-4" />} Verify
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => openForm(a)}
                      disabled={busy === a.id}
                      aria-label={`Edit ${a.name}`}
                      title="Edit"
                    >
                      <Pencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => remove(a)}
                      disabled={busy === a.id}
                      aria-label={`Delete ${a.name}`}
                      title="Delete"
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </CardBody>
      </Card>
    </div>
  )
}
