import { ReactNode } from 'react'
import { Link, NavLink } from 'react-router-dom'
import { LayoutDashboard, GitBranch, LogOut, Users, Plug, FolderGit2 } from 'lucide-react'
import { useAuth } from '../hooks/useAuth'
import { cn } from '../lib/utils'
import { atLeast, roleLabels } from '../lib/roles'
import { Avatar } from './ui/Avatar'
import { LogoMark } from './ui/Logo'

const navItems = [
  { to: '/dashboard', label: 'Dashboard', icon: LayoutDashboard },
  { to: '/projects', label: 'Projects', icon: FolderGit2 },
  { to: '/repositories', label: 'Repositories', icon: GitBranch },
  { to: '/team', label: 'Team', icon: Users, adminOnly: true },
  { to: '/integrations', label: 'Integrations', icon: Plug, adminOnly: true },
]

const navLinkClass = ({ isActive }: { isActive: boolean }) =>
  cn(
    'flex h-10 items-center gap-2.5 whitespace-nowrap rounded-lg px-3 text-sm transition-colors',
    'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60',
    isActive ? 'bg-primary font-semibold text-white' : 'font-medium text-white/75 hover:bg-white/10 hover:text-white'
  )

function Logo() {
  return (
    <Link to="/dashboard" className="flex items-center gap-2 rounded-lg px-1 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60">
      <LogoMark tone="color" className="h-9 w-9" />
      <span className="text-base font-bold tracking-tight text-white">TowerCrane</span>
    </Link>
  )
}

/** App shell: a sidebar on desktop, a top bar with scrolling nav on small screens. */
export function Layout({ children }: { children: ReactNode }) {
  const { user, logout } = useAuth()
  // Without permissions there is nothing to open yet.
  const visibleNav = user?.role ? navItems.filter((item) => !item.adminOnly || atLeast(user.role, 'admin')) : []
  const displayName = user ? user.name || user.github_login || user.email : ''

  return (
    <div className="min-h-screen bg-canvas text-ink">
      {/* Desktop sidebar */}
      <aside className="fixed inset-y-0 left-0 z-20 hidden w-60 flex-col bg-nav px-3 py-5 lg:flex">
        <Logo />
        <nav aria-label="Main" className="mt-8 flex flex-col gap-1">
          {visibleNav.map(({ to, label, icon: Icon }) => (
            <NavLink key={to} to={to} className={navLinkClass}>
              <Icon className="h-4 w-4" />
              {label}
            </NavLink>
          ))}
        </nav>
        {user && (
          <div className="mt-auto flex items-center gap-2.5 border-t border-white/10 px-1 pt-4">
            <Avatar src={user.avatar_url} name={displayName} />
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm font-medium text-white">{displayName}</p>
              {user.role && <p className="text-xs text-white/60">{roleLabels[user.role]}</p>}
            </div>
            <button
              type="button"
              onClick={logout}
              aria-label="Log out"
              title="Log out"
              className="rounded-lg p-2 text-white/60 transition hover:bg-white/10 hover:text-white"
            >
              <LogOut className="h-4 w-4" />
            </button>
          </div>
        )}
      </aside>

      {/* Mobile top bar */}
      <header className="sticky top-0 z-20 bg-nav lg:hidden">
        <div className="flex items-center justify-between px-4 py-3">
          <Logo />
          <button
            type="button"
            onClick={logout}
            aria-label="Log out"
            className="rounded-lg p-2 text-white/60 transition hover:bg-white/10 hover:text-white"
          >
            <LogOut className="h-4 w-4" />
          </button>
        </div>
        <nav aria-label="Main" className="flex gap-1 overflow-x-auto px-3 pb-2">
          {visibleNav.map(({ to, label, icon: Icon }) => (
            <NavLink key={to} to={to} className={navLinkClass}>
              <Icon className="h-4 w-4" />
              {label}
            </NavLink>
          ))}
        </nav>
      </header>

      <main className="lg:pl-60">
        <div className="mx-auto max-w-6xl px-4 py-8 sm:px-6 lg:px-10">{children}</div>
      </main>
    </div>
  )
}
