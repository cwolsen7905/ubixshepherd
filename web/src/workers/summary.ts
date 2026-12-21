// What the Workers page says of each worker, from what the controller lists, the work read
// through it and the waiting list. Pure, so the pages and their tests share it.
import type { RunView, WaitingItem } from '../api/types'
import type { Worker } from '../cluster/api'
import { WORKER_RUNS, type WorkerWork } from './work'

/** The daemon sends the zero time for a worker that never linked. */
export const realTime = (t?: string): string | undefined => (t && !t.startsWith('0001-') ? t : undefined)

export interface WorkerSummary {
  name: string
  online: boolean
  /** Online: when it linked. Offline: when it was last seen. Absent when it never linked. */
  since?: string
  version?: string
  /** Its open lanes: as read through the link, else as the controller last knew them. */
  lanes: number
  /** Runs going now, from its last status. */
  running: number
  /** Items waiting on the person on it. */
  waiting: number
  /** What its runs started today cost, from the runs read; null when none were read. */
  spendToday: number | null
  /** The newest runs read reach back no further than today, so the day may have more. */
  spendPartial: boolean
  /** It runs an older version than the controller. */
  behind: boolean
}

/** Local midnight of `now`. */
export function startOfDay(now: number): number {
  const d = new Date(now)
  d.setHours(0, 0, 0, 0)
  return d.getTime()
}

/** What the runs started today cost, and whether the list read may have cut the day short. */
export function spendToday(runs: readonly RunView[], now: number): { usd: number; partial: boolean } {
  const from = startOfDay(now)
  const today = runs.filter((r) => Date.parse(r.started) >= from)
  const usd = today.reduce((n, r) => n + (r.cost_usd ?? 0), 0)
  return { usd, partial: runs.length >= WORKER_RUNS && today.length === runs.length }
}

/** A version's numbers, "v1.4.2-rc.1" as [1, 4, 2] and its pre-release; null for a build with none (a dev build). */
function parseVersion(v: string): { nums: number[]; pre: string } | null {
  const m = /^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?/.exec(v.trim())
  if (!m) return null
  return { nums: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] ?? '' }
}

/** Whether `worker` is an older release than `controller`. A version either side cannot read (a dev build) is never behind. */
export function isBehind(worker: string | undefined, controller: string | undefined): boolean {
  const a = parseVersion(worker ?? '')
  const b = parseVersion(controller ?? '')
  if (!a || !b) return false
  for (let i = 0; i < 3; i++) {
    const x = a.nums[i] ?? 0
    const y = b.nums[i] ?? 0
    if (x !== y) return x < y
  }
  // The same numbers: a pre-release is older than the release.
  return a.pre !== '' && b.pre === ''
}

export function summarise(info: Worker, work: WorkerWork | undefined, items: readonly WaitingItem[], controllerVersion: string | undefined, now: number): WorkerSummary {
  const runs = work?.runs.map((r) => r.run) ?? []
  const spend = work && work.fresh ? spendToday(runs, now) : null
  const since = realTime(info.since)
  return {
    name: info.name,
    online: info.online,
    ...(since ? { since } : {}),
    ...(info.version ? { version: info.version } : {}),
    lanes: work && work.fresh ? work.lanes.length : (info.lanes?.length ?? 0),
    running: info.online ? info.runs_going : 0,
    waiting: items.filter((it) => it.worker === info.name).length,
    spendToday: spend ? spend.usd : null,
    spendPartial: spend?.partial ?? false,
    behind: isBehind(info.version, controllerVersion),
  }
}
