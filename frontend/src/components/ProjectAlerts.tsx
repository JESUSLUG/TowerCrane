import { ReactNode, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import {
  Bell,
  BellDot,
  CheckCircle2,
  ChevronDown,
  CircleHelp,
  Cloud,
  FileWarning,
  GitBranch,
  Info,
  Layers,
  ShieldAlert,
  Siren,
  ShieldCheck,
  XCircle,
} from 'lucide-react'
import { Lock as LockIcon } from 'lucide-react'
import { useLocks, type Lock } from '../api/locks'
import { UnlockButton } from './Lock'
import { protectionAPI, type ProtectionReport } from '../api/protection'
import type { Project } from '../api/projects'
import { integrationAPI, type CloudAccount } from '../api/admin'
import type { ResourceMap } from '../api/resourceMap'
import { GroupAccountActions } from './GroupAccountOverride'
import { cn } from '../lib/utils'

type Level = 'attention' | 'info'

interface AlertItem {
  id: string
  level: Level
  icon: typeof Info
  title: ReactNode
  detail?: ReactNode
  action?: ReactNode
  /** Extra content shown when the item is expanded. */
  more?: ReactNode
}

/**
 * The project's alerts behind a bell: GitHub protection of the manifests,
 * declared cloud accounts missing in TowerCrane, emergency account
 * overrides, repositories to connect and invalid
 * manifests. The bell jumps and turns yellow when something needs a person;
 * clicking it opens the list.
 */
export function ProjectAlerts({
  repoId,
  project,
  map,
  isAdmin,
  seesAll,
  onMapChange,
}: {
  repoId: string
  project: Project | null
  map: ResourceMap | null | undefined
  isAdmin: boolean
  /** The user sees the whole project: how its manifests are protected too. */
  seesAll: boolean
  /** After a change that shows in the manifests' view (an override removed). */
  onMapChange: () => void
}) {
  const [protection, setProtection] = useState<ProtectionReport | null>(null)
  // null: not loaded (or not readable by this user): no "doesn't exist" alerts then.
  const [accounts, setAccounts] = useState<CloudAccount[] | null>(null)
  const [open, setOpen] = useState(false)
  const wrapper = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    if (!seesAll) return
    protectionAPI
      .get(repoId)
      .then(setProtection)
      .catch(() => setProtection(null))
  }, [repoId, seesAll])

  useEffect(() => {
    integrationAPI.cloudAccounts().then(setAccounts).catch(() => undefined)
  }, [])

  // Close on a click outside or Esc (focus goes back to the bell).
  useEffect(() => {
    if (!open) return
    const onPointer = (e: MouseEvent) => {
      if (!wrapper.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false)
        button.current?.focus()
      }
    }
    document.addEventListener('mousedown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onPointer)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  const { locks } = useLocks(repoId)
  const items = collectAlerts({ locks, repoId, protection, project, map, accounts, isAdmin, onMapChange })
  const needsAttention = items.filter((i) => i.level === 'attention').length

  // The bell jumps when alerts appear or grow in number (not on every render).
  const [jump, setJump] = useState(0)
  const seen = useRef(0)
  useEffect(() => {
    if (needsAttention > seen.current) setJump((n) => n + 1)
    seen.current = needsAttention
  }, [needsAttention])

  const BellIcon = items.length > 0 ? BellDot : Bell
  const label =
    needsAttention > 0
      ? `${needsAttention} alert${needsAttention === 1 ? ' needs' : 's need'} attention`
      : items.length > 0
        ? `${items.length} notice${items.length === 1 ? '' : 's'}`
        : 'No alerts'

  return (
    <div ref={wrapper} className="relative">
      <button
        ref={button}
        type="button"
        onClick={() => setOpen(!open)}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-label={label}
        title={label}
        className={cn(
          'relative inline-flex h-10 w-10 items-center justify-center rounded-control transition-colors duration-150',
          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary focus-visible:ring-offset-2',
          needsAttention > 0
            ? 'bg-attention text-ink hover:bg-attention-hover'
            : open
              ? 'bg-subtle text-ink'
              : 'text-muted hover:bg-subtle hover:text-ink'
        )}
      >
        <span key={jump} className={cn('inline-flex', jump > 0 && 'motion-safe:animate-bell')}>
          <BellIcon className="h-5 w-5" aria-hidden="true" />
        </span>
        {needsAttention > 0 && (
          <span className="absolute -right-1.5 -top-1.5 flex h-5 min-w-5 items-center justify-center rounded-full bg-ink px-1 text-[11px] font-bold text-white ring-2 ring-canvas">
            {needsAttention}
          </span>
        )}
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Project alerts"
          className="absolute left-0 top-full z-30 mt-2 w-[min(28rem,calc(100vw-2rem))] animate-fade-in overflow-hidden rounded-xl border border-line bg-surface shadow-pop lg:left-auto lg:right-0"
        >
          <div className="flex items-center justify-between border-b border-line px-4 py-3">
            <p className="text-sm font-semibold text-ink">Alerts</p>
            <span className="text-xs text-muted">{project?.name}</span>
          </div>
          <div className="max-h-[min(70vh,32rem)] overflow-y-auto">
            {items.length === 0 ? (
              <div className="flex flex-col items-center gap-2 px-6 py-8 text-center">
                <span className="rounded-full bg-success-soft p-2.5">
                  <CheckCircle2 className="h-5 w-5 text-success" aria-hidden="true" />
                </span>
                <p className="text-sm font-semibold text-ink">All clear</p>
                <p className="text-xs text-muted">
                  {protection?.level === 'ok'
                    ? `The manifests are protected on ${protection.branch} and nothing is waiting for an admin.`
                    : 'Nothing is waiting for an admin.'}
                </p>
              </div>
            ) : (
              <ul className="divide-y divide-line">
                {items.map((item) => (
                  <AlertRow key={item.id} item={item} />
                ))}
              </ul>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

function AlertRow({ item }: { item: AlertItem }) {
  const [expanded, setExpanded] = useState(false)
  const Icon = item.icon
  return (
    <li className="px-4 py-3">
      <div className="flex items-start gap-3">
        <span
          className={cn(
            'mt-0.5 flex h-7 w-7 flex-shrink-0 items-center justify-center rounded-lg',
            item.level === 'attention' ? 'bg-attention-soft text-attention-ink' : 'bg-primary-soft text-primary'
          )}
        >
          <Icon className="h-4 w-4" aria-hidden="true" />
        </span>
        <div className="min-w-0 flex-1 text-sm">
          <p className="font-medium text-ink">{item.title}</p>
          {item.detail && <div className="mt-0.5 break-words text-xs text-muted">{item.detail}</div>}
          {(item.action || item.more) && (
            <div className="mt-2 flex flex-wrap items-center gap-2">
              {item.action}
              {item.more && (
                <button
                  type="button"
                  onClick={() => setExpanded(!expanded)}
                  aria-expanded={expanded}
                  className="inline-flex items-center gap-1 rounded text-xs font-semibold text-primary hover:text-primary-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
                >
                  {expanded ? 'Hide details' : 'Show details'}
                  <ChevronDown className={cn('h-3.5 w-3.5 transition-transform', expanded && 'rotate-180')} />
                </button>
              )}
            </div>
          )}
          {expanded && item.more && <div className="mt-2">{item.more}</div>}
        </div>
      </div>
    </li>
  )
}

function ProtectionChecks({ report }: { report: ProtectionReport }) {
  return (
    <ul className="space-y-2 rounded-lg border border-line bg-canvas px-3 py-2.5">
      {report.checks.map((c) => (
        <li key={c.id} className="flex items-start gap-2 text-xs">
          {c.state === 'ok' ? (
            <CheckCircle2 className="mt-px h-3.5 w-3.5 flex-shrink-0 text-success" aria-label="OK" />
          ) : c.state === 'missing' ? (
            <XCircle className="mt-px h-3.5 w-3.5 flex-shrink-0 text-danger" aria-label="Missing" />
          ) : (
            <CircleHelp className="mt-px h-3.5 w-3.5 flex-shrink-0 text-muted" aria-label="Unknown" />
          )}
          <span>
            <span className="font-medium text-ink">{c.label}</span>
            <span className="block text-muted">{c.detail}</span>
          </span>
        </li>
      ))}
    </ul>
  )
}

const code = (text: string) => <code className="font-mono font-semibold text-ink">{text}</code>

function collectAlerts({
  locks,
  repoId,
  protection,
  project,
  map,
  accounts,
  isAdmin,
  onMapChange,
}: {
  locks: Lock[]
  repoId: string
  onMapChange: () => void
  protection: ProtectionReport | null
  project: Project | null
  map: ResourceMap | null | undefined
  accounts: CloudAccount[] | null
  isAdmin: boolean
}): AlertItem[] {
  const items: AlertItem[] = []

  // Locks first, so nobody forgets one.
  for (const l of locks) {
    items.push({
      id: `lock-${l.scope}-${l.name}`,
      level: 'attention',
      icon: LockIcon,
      title: (
        <>
          {code(l.name)} is locked
        </>
      ),
      detail: (
        <>
          By {l.created_by}, {new Date(l.created_at).toLocaleString()}: {l.reason}. Nothing is applied or destroyed until an admin unlocks it.
        </>
      ),
      action: isAdmin ? <UnlockButton repoId={repoId} lock={l} /> : undefined,
    })
  }

  // Emergency overrides first: something runs against another account than the manifests say.
  for (const g of map?.groups ?? []) {
    const o = g.override
    if (!o) continue
    items.push({
      id: `override-${g.name}`,
      level: 'attention',
      icon: Siren,
      title: (
        <>
          {g.name} runs with {code(o.cloud_account)} instead of {code(o.declared_account)}
        </>
      ),
      detail: (
        <>
          Emergency override by {o.created_by}, {new Date(o.created_at).toLocaleString()}: {o.reason}. It ends when you go back or the Group's
          manifest names another account.
        </>
      ),
      action: isAdmin ? <GroupAccountActions projectId={repoId} group={g} onChanged={onMapChange} /> : undefined,
    })
  }

  // A group naming an account the project manifest doesn't request: its Applications fail.
  for (const g of map?.groups ?? []) {
    if (g.override || g.cloud_account_status !== 'not_requested') continue
    items.push({
      id: `not-requested-${g.name}`,
      level: 'attention',
      icon: Layers,
      title: (
        <>
          Group {g.name} uses {code(g.cloud_account)}, which the project doesn't request
        </>
      ),
      detail: (
        <>
          Add it to <code className="font-mono">spec.cloudAccounts</code> in {project?.manifest_file ? code(project.manifest_file) : 'project.yaml'} with a
          pull request.
        </>
      ),
    })
  }

  if (protection && protection.level !== 'ok') {
    const warning = protection.level === 'warning'
    const missing = protection.checks.filter((c) => c.state === 'missing').length
    items.push({
      id: 'protection',
      level: warning ? 'attention' : 'info',
      icon: warning ? ShieldAlert : ShieldCheck,
      title: warning ? 'The manifests are not protected in GitHub' : "Couldn't check every GitHub protection",
      detail: (
        <>
          TowerCrane applies what is merged on {code(protection.branch)}: GitHub decides who may change the manifests.
          {warning && ` ${missing} of ${protection.checks.length} protections are missing.`}
        </>
      ),
      more: <ProtectionChecks report={protection} />,
    })
  }

  if (project) {
    // Declared accounts are usable once merged (GitOps), as long as TowerCrane holds their credentials.
    const known = new Set((accounts ?? []).map((a) => a.name))
    for (const name of project.requested_cloud_accounts) {
      if (accounts === null || known.has(name)) continue
      items.push({
        id: `cloud-${name}`,
        level: 'attention',
        icon: Cloud,
        title: <>Cloud account {code(name)} doesn't exist in TowerCrane</>,
        detail: (
          <>
            {project.manifest_file && code(project.manifest_file)} declares it, but TowerCrane has no credentials with that name: its Applications
            fail until it is created.
          </>
        ),
        action: isAdmin ? (
          <Link to="/integrations?tab=cloud" className="text-xs font-semibold text-primary hover:text-primary-hover">
            Create it in Integrations →
          </Link>
        ) : (
          <span className="text-xs text-muted">An admin must create it.</span>
        ),
      })
    }

    if (project.missing_sources.length > 0) {
      items.push({
        id: 'sources',
        level: 'attention',
        icon: GitBranch,
        title: `${project.missing_sources.length} code ${project.missing_sources.length === 1 ? 'repository isn’t' : 'repositories aren’t'} connected`,
        detail: (
          <>
            Listed in {project.manifest_file && code(project.manifest_file)}: {code(project.missing_sources.join(', '))}
          </>
        ),
        action: isAdmin ? (
          <Link to="/repositories?tab=available" className="text-xs font-semibold text-primary hover:text-primary-hover">
            Connect them in Repositories →
          </Link>
        ) : (
          <span className="text-xs text-muted">An admin must connect them.</span>
        ),
      })
    }
  }

  const errors = map?.manifest_errors ?? []
  if (errors.length > 0) {
    items.push({
      id: 'manifest-errors',
      level: 'attention',
      icon: FileWarning,
      title: `${errors.length} invalid manifest${errors.length === 1 ? ' was' : 's were'} ignored`,
      detail: 'Fix them with a pull request; until then their Applications are not managed.',
      more: <MessageList messages={errors} />,
    })
  }

  const orphaned = map?.orphaned ?? []
  if (orphaned.length > 0) {
    items.push({
      id: 'orphaned',
      level: 'info',
      icon: Cloud,
      title: `${orphaned.length} Application${orphaned.length === 1 ? ' is' : 's are'} no longer managed`,
      detail:
        'Their manifests were removed, so TowerCrane stopped managing them; their resources are still in the cloud. ' +
        'To destroy them, restore the manifest and delete its code.',
      more: <MessageList messages={orphaned} />,
    })
  }

  const warnings = map?.manifest_warnings ?? []
  if (warnings.length > 0) {
    items.push({
      id: 'manifest-warnings',
      level: 'info',
      icon: Info,
      title: `${warnings.length} manifest warning${warnings.length === 1 ? '' : 's'}`,
      more: <MessageList messages={warnings} />,
    })
  }

  return items
}

function MessageList({ messages }: { messages: string[] }) {
  return (
    <ul className="space-y-1.5 rounded-lg border border-line bg-canvas px-3 py-2.5 font-mono text-xs text-ink">
      {messages.map((m, i) => (
        <li key={i} className="break-words">
          {m}
        </li>
      ))}
    </ul>
  )
}
