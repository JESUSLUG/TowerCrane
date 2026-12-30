import axios from 'axios'
import type { Access, Grant, Role } from '../lib/roles'
import { API_URL } from './url'

function authHeaders() {
  return { Authorization: `Bearer ${localStorage.getItem('auth_token')}` }
}

export interface TeamUser extends Access {
  id: string
  github_login: string
  email: string
  name: string
  avatar_url: string
  /** Signs in with email and password. */
  local: boolean
}

/** Who (a person or a GitHub team) + role + where. */
export interface Permission extends Grant {
  id: string
  user_id?: string
  created_at: string
  /** Why it gives nothing: what it points to no longer exists, or the team's organization is not connected. */
  missing?: string
  /** For a team: the Project manifest that gives it, and where to see it. */
  file?: string
  url?: string
}

/**
 * A role to give, in one or more places. Reads like spec.access in
 * project.yaml: no project = everything, no groups or applications = all of it.
 */
export interface NewGrant {
  role: Role
  project_id?: string
  groups?: string[]
  applications?: string[]
}

/** What a permission can point to in a project. */
export interface ProjectScope {
  project_id: string
  name: string
  /** false: the manifests couldn't be read completely, the lists may be incomplete. */
  known: boolean
  groups: string[]
  applications: { application: string; group?: string }[]
}

export function apiError(err: unknown, fallback: string): string {
  return (axios.isAxiosError(err) && err.response?.data?.error) || fallback
}

export const adminAPI = {
  async listUsers(): Promise<TeamUser[]> {
    const res = await axios.get(`${API_URL}/admin/users`, { headers: authHeaders() })
    return res.data.users
  },
  /** Ends their session; they can't sign in until invited again. */
  async removeUser(userId: string): Promise<void> {
    await axios.delete(`${API_URL}/admin/users/${userId}`, { headers: authHeaders() })
  },
  /** admin_teams: the GitHub teams in TOWERCRANE_ADMINS. */
  async listPermissions(): Promise<{ permissions: Permission[]; admin_teams: string[] }> {
    const res = await axios.get(`${API_URL}/admin/permissions`, { headers: authHeaders() })
    return res.data
  },
  /** Gives a person a role in one or more places, or changes the one given there. Teams get theirs from project.yaml. */
  async setPermission(userId: string, grant: NewGrant): Promise<Grant[]> {
    const res = await axios.put(`${API_URL}/admin/permissions`, { ...grant, user_id: userId }, { headers: authHeaders() })
    return res.data.permissions
  },
  async deletePermission(id: string): Promise<void> {
    await axios.delete(`${API_URL}/admin/permissions/${id}`, { headers: authHeaders() })
  },
  /** Reads every project.yaml and the members of the GitHub teams now. problems: what couldn't be read or applied. */
  async refreshPermissions(): Promise<string[]> {
    const res = await axios.post(`${API_URL}/admin/permissions/refresh`, {}, { headers: authHeaders() })
    return res.data.problems
  },
  async listScopes(): Promise<ProjectScope[]> {
    const res = await axios.get(`${API_URL}/admin/scopes`, { headers: authHeaders() })
    return res.data.projects
  },
}

export interface Invitation {
  id: string
  email: string
  permissions: Grant[]
  created_at: string
  expires_at: string
  accepted_by?: string
  accepted_at?: string
}

export const invitationAPI = {
  async list(): Promise<Invitation[]> {
    const res = await axios.get(`${API_URL}/admin/invitations`, { headers: authHeaders() })
    return res.data.invitations
  },
  async create(email: string, grant: NewGrant): Promise<{ invitation: Invitation; invite_url: string }> {
    const res = await axios.post(`${API_URL}/admin/invitations`, { ...grant, email }, { headers: authHeaders() })
    return res.data
  },
  async revoke(id: string): Promise<void> {
    await axios.delete(`${API_URL}/admin/invitations/${id}`, { headers: authHeaders() })
  },
}

export interface Installation {
  installation_id: number
  account_login: string
  account_type: 'Organization' | 'User'
  repository_selection: 'all' | 'selected'
  created_at: string
}

export interface GitHubIntegration {
  app_configured: boolean
  app_slug?: string
  install_url?: string
  webhook_secret: boolean
  /** 0 = polling disabled. */
  poll_interval_seconds: number
  installations: Installation[]
  /** On GitHub but not registered in TowerCrane yet. */
  pending_installations?: Omit<Installation, 'created_at'>[]
  app_error?: string
}

export interface CloudAccount {
  id: string
  name: string
  provider: 'aws'
  aws_account_id: string
  access_key_id: string // masked
  region: string
  endpoint_url?: string
  created_at: string
  verified_at?: string
  verify_error?: string
}

export interface NewCloudAccount {
  name: string
  aws_account_id: string
  access_key_id: string
  secret_access_key: string
  region: string
  endpoint_url?: string
}

export const integrationAPI = {
  async github(): Promise<GitHubIntegration> {
    const res = await axios.get(`${API_URL}/integrations/github`, { headers: authHeaders() })
    return res.data
  },
  async addInstallation(installationId: number): Promise<Installation> {
    const res = await axios.post(
      `${API_URL}/integrations/github/installations`,
      { installation_id: installationId },
      { headers: authHeaders() }
    )
    return res.data
  },
  async removeInstallation(installationId: number): Promise<void> {
    await axios.delete(`${API_URL}/integrations/github/installations/${installationId}`, { headers: authHeaders() })
  },
  async cloudAccounts(): Promise<CloudAccount[]> {
    const res = await axios.get(`${API_URL}/cloud-accounts`, { headers: authHeaders() })
    return res.data.accounts
  },
  async createCloudAccount(data: NewCloudAccount): Promise<CloudAccount> {
    const res = await axios.post(`${API_URL}/cloud-accounts`, { provider: 'aws', ...data }, { headers: authHeaders() })
    return res.data
  },
  /** Empty keys (both) keep the stored ones. */
  async updateCloudAccount(id: string, data: NewCloudAccount): Promise<CloudAccount> {
    const res = await axios.put(`${API_URL}/cloud-accounts/${id}`, data, { headers: authHeaders() })
    return res.data
  },
  async verifyCloudAccount(id: string): Promise<CloudAccount> {
    const res = await axios.post(`${API_URL}/cloud-accounts/${id}/verify`, {}, { headers: authHeaders() })
    return res.data
  },
  async deleteCloudAccount(id: string): Promise<void> {
    await axios.delete(`${API_URL}/cloud-accounts/${id}`, { headers: authHeaders() })
  },
  /** The cloud accounts a repository's manifests may use (replaces the list). */
  async setRepositoryCloudAccounts(repoId: string, cloudAccountIds: string[]): Promise<void> {
    await axios.put(
      `${API_URL}/repositories/${repoId}/cloud-accounts`,
      { cloud_account_ids: cloudAccountIds },
      { headers: authHeaders() }
    )
  },
}

export interface RefreshResult {
  commit_sha: string
  processing: boolean
  /** Some of what was chosen can only be deployed by refreshing the whole project. */
  needs_project?: boolean
  message: string
}

/** What to refresh; nothing set = the whole project. */
export interface RefreshParams {
  /** Plan everything again, even if nothing changed. */
  force?: true
  /** Only read the manifests, without planning anything. */
  manifests?: true
  /** Only these Applications (instance names). */
  application?: string[]
  /** Only the Applications of these groups ('' = the ones without group). */
  group?: string[]
}

export const repoAPI = {
  /** Check GitHub now instead of waiting for the next poll. */
  async refresh(repoId: string, { force, manifests, application = [], group = [] }: RefreshParams = {}): Promise<RefreshResult> {
    const params = new URLSearchParams()
    if (force) params.set('force', 'true')
    if (manifests) params.set('manifests', 'true')
    application.forEach((a) => params.append('application', a))
    group.forEach((g) => params.append('group', g))
    const res = await axios.post(`${API_URL}/repositories/${repoId}/refresh`, {}, { params, headers: authHeaders() })
    return res.data
  },
}
