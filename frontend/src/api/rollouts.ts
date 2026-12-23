import axios from 'axios'
import { API_URL } from './url'

function authHeaders() {
  return { Authorization: `Bearer ${localStorage.getItem('auth_token')}` }
}

export type RolloutItemStatus =
  | 'waiting'
  | 'planning'
  | 'awaiting_yes'
  | 'applying'
  | 'applied'
  | 'no_changes'
  | 'blocked'
  | 'rejected'
  | 'failed'
  | 'discarded'
  | 'skipped'
  | 'superseded'
  /** Not planned: none of its files changed since it was last applied. */
  | 'unchanged'
  /** Its code was deleted and it was destroyed. */
  | 'destroyed'

export interface RolloutItem {
  rollout_id: string
  application: string
  position: number
  depends_on: string[]
  status: RolloutItemStatus
  paused: boolean
  plan_op_id?: string
  apply_op_id?: string
  message?: string
  /** Its code's commit when the rollout started, in source_repo ("owner/name"). */
  source_sha?: string
  source_repo?: string
  updated_at: string
  /** Its code was deleted: this item destroys it (with the code of its last apply). */
  prune: boolean
}

/** What TowerCrane does with one commit: every Application, in dependsOn order. */
export interface Rollout {
  id: string
  repository_id: string
  /** The manifests' commit, in config_repo ("owner/name"). */
  commit_sha: string
  config_repo?: string
  status: 'running' | 'done' | 'superseded'
  created_at: string
  updated_at: string
  items: RolloutItem[]
  /** Applications left out because this user has no permission on them. */
  hidden_items?: number
}

export const rolloutAPI = {
  async list(repoId: string): Promise<Rollout[]> {
    const res = await axios.get(`${API_URL}/repositories/${repoId}/rollouts`, { headers: authHeaders() })
    return res.data.rollouts
  },
  async reorder(rolloutId: string, order: string[]): Promise<Rollout> {
    const res = await axios.put(`${API_URL}/rollouts/${rolloutId}/order`, { order }, { headers: authHeaders() })
    return res.data
  },
  async action(rolloutId: string, application: string, action: 'pause' | 'resume' | 'retry'): Promise<Rollout> {
    const res = await axios.post(`${API_URL}/rollouts/${rolloutId}/items/${application}/${action}`, {}, { headers: authHeaders() })
    return res.data
  },
}
