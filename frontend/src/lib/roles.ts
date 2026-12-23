export type Role = 'read-only' | 'member' | 'approver' | 'admin'

/** Every role, from the lowest to the highest. */
export const roles: Role[] = ['read-only', 'member', 'approver', 'admin']

/** Where a permission applies. Nothing set = everything. */
export interface Scope {
  project_id?: string
  group?: string
  /** The manifest's metadata.name, without the group. */
  application?: string
}

/** A role somewhere. */
export interface Grant extends Scope {
  role: Role
  /** The GitHub team ("org/slug") it comes from; absent when given to the person. */
  team?: string
}

/** What a user may do. Permissions add up, they never subtract. */
export interface Access {
  /** The highest role anywhere ('' = no permissions). It is admin only for admins, who are always global. */
  role: Role | ''
  permissions: Grant[]
  /** Listed in TOWERCRANE_ADMINS on the server, or in a team that is. */
  bootstrap: boolean
}

type MaybeAccess = Access | null | undefined

/** Whether `role` grants at least the permissions of `min`. UI-only, like the rest here: the backend enforces this too. */
export function atLeast(role: Role | '' | undefined, min: Role): boolean {
  return !!role && roles.indexOf(role) >= roles.indexOf(min)
}

const isWholeProject = (s: Scope, projectId: string) => !s.group && !s.application && (!s.project_id || s.project_id === projectId)

function allowed(access: MaybeAccess, min: Role, covers: (s: Scope) => boolean): boolean {
  if (!access) return false
  if (access.role === 'admin') return true
  return min !== 'admin' && access.permissions.some((p) => atLeast(p.role, min) && covers(p))
}

/** At least `min` on one Application instance ("app" or "app@group"). */
export function can(access: MaybeAccess, min: Role, projectId: string, instance: string): boolean {
  const [app, group = ''] = instance.split('@')
  return allowed(access, min, (s) => {
    if (isWholeProject(s, projectId)) return true
    if (s.project_id !== projectId || (s.group ?? '') !== group) return false
    return !s.application || s.application === app
  })
}

/** At least `min` on the whole project. */
export function canProject(access: MaybeAccess, min: Role, projectId: string): boolean {
  return allowed(access, min, (s) => isWholeProject(s, projectId))
}

/** At least `min` on some part of the project. */
export function canSomewhere(access: MaybeAccess, min: Role, projectId: string): boolean {
  return allowed(access, min, (s) => !s.project_id || s.project_id === projectId)
}

/** "Everything", "platform", "platform / sandbox" or "platform / sandbox / ecr". */
export function scopeLabel(s: Scope, projectName: (id: string) => string | undefined): string {
  if (!s.project_id) return 'Everything'
  return [projectName(s.project_id) ?? 'unknown project', s.group, s.application].filter(Boolean).join(' / ')
}

export const roleLabels: Record<Role, string> = {
  'read-only': 'Read-only',
  member: 'Member',
  approver: 'Approver',
  admin: 'Admin',
}

export const roleDescriptions: Record<Role, string> = {
  'read-only': 'View only',
  member: 'Read-only + refresh and run plans',
  approver: 'Member + confirm, apply, retry and run Jobs',
  admin: 'Always everywhere: destroy, emergencies, connections, settings and people',
}
