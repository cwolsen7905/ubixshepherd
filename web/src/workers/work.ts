// The work on each worker, read through the controller: its repos, open lanes and recent
// runs. A worker's ids are its own daemon's, so every item carries its worker's name and
// every key is worker plus id; nothing here is merged into the controller's own lists.
import { asList } from '../api/client'
import type { LaneView, RunView } from '../api/types'
import { cluster, type Worker } from '../cluster/api'
import { readWorker, WorkerError, type Fresh } from './api'
import { polled, usePolled } from './poll'

/** How often the workers are read while a view shows their work. */
export const WORK_POLL_MS = 15_000
/** The newest runs read from each worker. */
export const WORKER_RUNS = 100

/** A repo as the worker's GET /v1/workspaces lists it (store.Repo). */
export interface WorkerRepoRecord {
  id: number
  workspace_id: number
  name: string
  path: string
  remote?: string
}

interface WorkspaceDetail {
  id: number
  name: string
  repos?: WorkerRepoRecord[]
}

export interface WorkerRepo {
  worker: string
  workspace: string
  repo: WorkerRepoRecord
}

export interface WorkerLane {
  worker: string
  lane: LaneView
  /** The lane's repo's remote, for routing an action on it; '' when the repo has none. */
  origin: string
}

export interface WorkerRun {
  worker: string
  run: RunView
}

export interface WorkerWork {
  /** The worker as the controller lists it, with its agents while online. */
  info: Worker
  /** How fresh the read is; null when nothing could be read. */
  fresh: Fresh | null
  /** Why nothing was read: offline and never read, a version without reads, or a failure. */
  problem?: string
  repos: WorkerRepo[]
  lanes: WorkerLane[]
  runs: WorkerRun[]
}

export interface ClusterWork {
  /** False until the first read is in. */
  ready: boolean
  /** True on a controller: only then are workers read. */
  controller: boolean
  workers: WorkerWork[]
}

/** The key of a worker's item: ids are per daemon, so the worker's name is part of it. */
export const workerKey = (worker: string, id: number) => `${worker}#${id}`

/** Workers worth reading: online, or seen once, so the controller may hold their last answers. */
export function readable(w: Worker): boolean {
  // A worker that never linked has the zero time as its since: nothing of it was ever read.
  return w.enrolled && (w.online || (Boolean(w.since) && !w.since?.startsWith('0001-')))
}

/** The fresh of several reads of one worker: stale if any is, as old as the oldest. */
export function mergeFresh(all: Fresh[]): Fresh | null {
  if (all.length === 0) return null
  const oldest = all.reduce((a, b) => (b.ageSeconds > a.ageSeconds ? b : a))
  const offlineSince = all.find((f) => f.offlineSince)?.offlineSince
  const note = all.find((f) => f.note)?.note
  return {
    online: all.every((f) => f.online),
    stale: all.some((f) => f.stale),
    ...(oldest.asOf ? { asOf: oldest.asOf } : {}),
    ageSeconds: oldest.ageSeconds,
    ...(offlineSince ? { offlineSince } : {}),
    unsupported: all.some((f) => f.unsupported),
    ...(note ? { note } : {}),
  }
}

async function readOne(info: Worker): Promise<WorkerWork> {
  const name = info.name
  const empty: WorkerWork = { info, fresh: null, repos: [], lanes: [], runs: [] }
  let ws
  try {
    ws = await readWorker<WorkspaceDetail[]>(name, 'workspaces')
  } catch (e) {
    return { ...empty, problem: e instanceof WorkerError ? e.message : String(e) }
  }
  if (ws.unsupported) return { ...empty, fresh: ws, problem: ws.note || `${name} serves no reads` }
  const spaces = asList<WorkspaceDetail>(ws.body)
  const repos = spaces.flatMap((s) => asList<WorkerRepoRecord>(s.repos).map((repo) => ({ worker: name, workspace: s.name, repo })))
  const remote = new Map(repos.map((r) => [r.repo.id, r.repo.remote ?? '']))
  const reads: Fresh[] = [ws]
  const lanes: WorkerLane[] = []
  await Promise.all(
    spaces.map(async (s) => {
      try {
        const r = await readWorker<LaneView[]>(name, `lanes?workspace_id=${s.id}`)
        reads.push(r)
        for (const lane of asList<LaneView>(r.body)) {
          if (lane.state !== 'closed') lanes.push({ worker: name, lane, origin: remote.get(lane.repo_id) ?? '' })
        }
      } catch {
        // One workspace's lanes failing leaves the others on show.
      }
    }),
  )
  let runs: WorkerRun[] = []
  try {
    const r = await readWorker<RunView[]>(name, `runs?lane_id=0&limit=${WORKER_RUNS}`)
    reads.push(r)
    runs = asList<RunView>(r.body).map((run) => ({ worker: name, run }))
  } catch {
    // The lanes still show without their runs.
  }
  lanes.sort((a, b) => a.lane.name.localeCompare(b.lane.name))
  return { info, fresh: mergeFresh(reads), repos, lanes, runs }
}

export async function readClusterWork(): Promise<ClusterWork> {
  let view
  try {
    view = await cluster.get()
  } catch {
    return { ready: true, controller: false, workers: [] }
  }
  if (view.role !== 'controller') return { ready: true, controller: false, workers: [] }
  const workers = await Promise.all((view.workers ?? []).filter(readable).map(readOne))
  return { ready: true, controller: true, workers }
}

export const EMPTY_WORK: ClusterWork = { ready: false, controller: false, workers: [] }

/** The one reader of the workers' work, shared by every view that shows it. */
export const clusterWork = polled(readClusterWork, EMPTY_WORK, WORK_POLL_MS)

export const useClusterWork = (): ClusterWork => usePolled(clusterWork)

/** A lane of a worker, by the worker's own id. */
export function findLane(work: ClusterWork, worker: string, id: number): WorkerLane | undefined {
  return work.workers.find((w) => w.info.name === worker)?.lanes.find((l) => l.lane.id === id)
}

export function workerOf(work: ClusterWork, worker: string): WorkerWork | undefined {
  return work.workers.find((w) => w.info.name === worker)
}
