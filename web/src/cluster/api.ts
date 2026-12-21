// The cluster's calls: a controller's workers, listed on Workers and managed from Settings.
import { get, post } from '../api/client'

export interface Worker {
  name: string
  daemon_id?: string
  enrolled: boolean
  online: boolean
  /** When it came online, or, offline, when it was last seen; absent if it never linked. */
  since?: string
  version?: string
  api_level?: number
  capabilities?: string[]
  runs_going: number
  waiting: number
  /** The slug of the tenant the worker's credential belongs to. */
  tenant?: string
  /** The worker's open lanes the controller knows of, kept while it is offline. */
  lanes?: LinkLane[]
  /** How many of its waiting items and lanes its last waiting frame left out to fit the link. */
  waiting_truncated?: number
  lanes_truncated?: number
  /** The user whose own worker this is, by name: who added it, or the one named. Absent for one added with the operator token. */
  owner?: string
  /** What the worker reported over its link, live: empty while offline, and absent for a
   * worker without the "repos" capability, whose version predates the report. */
  repos?: WorkerRepo[]
  agents?: string[]
  /** How many more repos the worker has than its report could carry. */
  repos_truncated?: number
  /** A daemon id that differs from the one it enrolled with: refused until confirmed. */
  pending_id?: string
  /** When an unspent enrolment code ends. */
  code_expires?: string
  /** Its recent links and drops, newest first, as the controller saw them since it started. */
  history?: LinkEvent[]
}

/** A worker's link coming up (`linked`) or going down (`dropped`), at the controller. */
export interface LinkEvent {
  at: string
  kind: 'linked' | 'dropped'
  version?: string
  why?: string
}

/** One of a worker's open lanes: its id there, its name and its repo's normalised origin. */
export interface LinkLane {
  id: number
  name: string
  origin?: string
}

/** A repo a worker has: its origin as host/path, and the worker's own name for it. */
export interface WorkerRepo {
  origin: string
  name: string
}

export interface ClusterView {
  role: 'controller' | 'worker' | 'alone'
  daemon_id: string
  workers?: Worker[]
}

export interface WorkerCode {
  name: string
  code: string
  expires: string
}

const worker = (name: string, act: string) => `/v1/cluster/workers/${encodeURIComponent(name)}/${act}`

export const cluster = {
  get: () => get<ClusterView>('/v1/cluster'),
  /** `owner` names the user whose worker it is; empty is the person adding it. */
  add: (name: string, owner = '') => post<WorkerCode>('/v1/cluster/workers', owner ? { name, owner } : { name }),
  revoke: (name: string) => post<unknown>(worker(name, 'revoke'), {}),
  remove: (name: string) => post<unknown>(worker(name, 'remove'), {}),
  confirm: (name: string) => post<unknown>(worker(name, 'confirm'), {}),
}
