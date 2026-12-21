import axios from 'axios'
import type { Engine } from '../lib/engine'
import { API_URL } from './url'

function authHeaders() {
  return { Authorization: `Bearer ${localStorage.getItem('auth_token')}` }
}

/** A connected repository, as projects reference it. */
export interface ProjectRepository {
  id: string
  name: string
  full_name: string
  url: string
  default_branch: string
  private: boolean
}

/**
 * Where TowerCrane works: a configuration repository (.towercrane/: groups,
 * Applications, Jobs) plus the repositories holding the code they run
 * (spec.source.repo). Its id is the configuration repository's id.
 */
export interface Project {
  id: string
  name: string
  created_at: string
  /** Folder of the configuration repository with the manifests ("" = the whole repository). */
  manifests_dir: string
  /** The Project manifest (kind: Project) defining it; absent for projects created by hand. */
  manifest_file?: string
  /** Cloud accounts the Project manifest asks for (names); usable once an admin authorizes them. */
  requested_cloud_accounts: string[]
  /** Code repositories the manifest lists that aren't connected in TowerCrane. */
  missing_sources: string[]
  config_repository: ProjectRepository
  source_repositories: ProjectRepository[]
  /** Engine of the Applications that don't set their own (spec.engine, or the default). */
  engine: Engine
  cloud_account_ids: string[]
}

export interface NewProject {
  name: string
  config_repository_id: string
  source_repository_ids: string[]
  cloud_account_ids: string[]
  /** ".towercrane" (default) or "/" for the whole repository. */
  manifests_dir?: string
}

export const projectAPI = {
  async list(): Promise<Project[]> {
    const res = await axios.get(`${API_URL}/projects`, { headers: authHeaders() })
    return res.data.projects
  },
  async get(id: string): Promise<Project> {
    const res = await axios.get(`${API_URL}/projects/${id}`, { headers: authHeaders() })
    return res.data
  },
  async create(p: NewProject): Promise<Project> {
    const res = await axios.post(`${API_URL}/projects`, p, { headers: authHeaders() })
    return res.data
  },
  async update(
    id: string,
    changes: Partial<{ name: string; source_repository_ids: string[]; cloud_account_ids: string[]; manifests_dir: string }>
  ): Promise<Project> {
    const res = await axios.put(`${API_URL}/projects/${id}`, changes, { headers: authHeaders() })
    return res.data
  },
  async remove(id: string): Promise<void> {
    await axios.delete(`${API_URL}/projects/${id}`, { headers: authHeaders() })
  },
  /** Emergency (admins): run a Group with another cloud account than its manifest names. */
  async overrideGroupAccount(id: string, group: string, cloudAccountId: string, reason: string): Promise<CloudAccountOverride> {
    const res = await axios.put(
      `${API_URL}/projects/${id}/groups/${encodeURIComponent(group)}/cloud-account`,
      { cloud_account_id: cloudAccountId, reason },
      { headers: authHeaders() }
    )
    return res.data
  },
  /** Back to the account the Group's manifest names. */
  async clearGroupAccountOverride(id: string, group: string): Promise<void> {
    await axios.delete(`${API_URL}/projects/${id}/groups/${encodeURIComponent(group)}/cloud-account`, { headers: authHeaders() })
  },
}

/** An admin's emergency change of a Group's cloud account. */
export interface CloudAccountOverride {
  group: string
  cloud_account_id: string
  /** The account used instead. */
  cloud_account: string
  /** What the Group's manifest named when the override was made (and still names). */
  declared_account: string
  reason: string
  created_by: string
  created_at: string
}
