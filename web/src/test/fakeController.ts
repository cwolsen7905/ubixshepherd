// A fake controller daemon for the web tests: its cluster list, its workers' reads through
// the link, the route, and actions, with every call recorded. It stands in for fetch.
import { vi } from 'vitest'
import type { Worker } from '../cluster/api'
import { lane as laneFixture, run as runFixture } from './fixtures'
import type { DecisionView, LaneView, RequestView, RunView } from '../api/types'

export interface Call {
  method: string
  path: string
  key?: string
  body?: unknown
}

/** One read's answer: the worker's body, or a stale copy, or a failure status. */
export interface ReadAnswer {
  body?: unknown
  stale?: boolean
  as_of?: string
  age_seconds?: number
  status?: number
  error?: string
  unsupported?: boolean
  note?: string
}

/** One action's answer, by the controller's HTTP status (200 by default). */
export interface ActAnswer {
  status?: number
  body?: unknown
  error?: string
  note?: string
  unsupported?: boolean
}

export interface FakeController {
  calls: Call[]
  workers: Worker[]
  /** Reads by worker, then by path with its query ("lanes?workspace_id=1"). */
  reads: Record<string, Record<string, ReadAnswer>>
  /** Each action's answers by worker and path, taken in order; the last repeats. */
  acts: Record<string, Record<string, ActAnswer[]>>
  route: { status?: number; worker?: string; why?: string; error?: string }
  /** The controller's groups, as GET /v1/groups lists them. */
  groups?: unknown[]
}

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

export const worker = (o: Partial<Worker> = {}): Worker => ({
  name: 'work', enrolled: true, online: true, since: '2026-11-28T10:00:00Z', version: '0.9.0', api_level: 1,
  capabilities: ['status', 'repos', 'read', 'act'], runs_going: 0, waiting: 0, agents: ['claude', 'copilot'], owner: 'alice', ...o,
})

/** A worker with one workspace (1), one repo (2, app) and the given lanes, runs, decisions and requests. */
export function workerReads(o: { lanes?: LaneView[]; runs?: RunView[]; decisions?: DecisionView[]; requests?: RequestView[]; stale?: Partial<ReadAnswer> } = {}): Record<string, ReadAnswer> {
  const s = o.stale ?? {}
  return {
    workspaces: { body: [{ id: 1, name: 'ws', path: '/w', created: '2026-11-01T00:00:00Z', repos: [{ id: 2, workspace_id: 1, name: 'app', path: '/w/app', remote: 'git@gitlab.example.com:group/app.git', created: '2026-11-01T00:00:00Z' }] }], ...s },
    'lanes?workspace_id=1': { body: o.lanes ?? [], ...s },
    'runs?lane_id=0&limit=100': { body: o.runs ?? [], ...s },
    'decisions?state=open': { body: o.decisions ?? [], ...s },
    'requests?state=needs_routing,pending,routed,reply_ready': { body: o.requests ?? [], ...s },
  }
}

export const workerLane = (o: Partial<LaneView> = {}) => laneFixture({ id: 4, repo_id: 2, repo: 'app', name: 'fix-login', branch: 'fix-login', ...o })
export const workerRun = (o: Partial<RunView> = {}) => runFixture({ id: 9, lane_id: 4, lane: 'fix-login', repo: 'app', ...o })

/** Installs the fake as fetch. */
export function fakeController(init: Partial<FakeController> = {}): FakeController {
  const f: FakeController = {
    calls: [],
    workers: init.workers ?? [worker()],
    reads: init.reads ?? { work: workerReads() },
    acts: init.acts ?? {},
    route: init.route ?? { worker: 'work', why: 'your own worker' },
    ...(init.groups ? { groups: init.groups } : {}),
  }
  vi.stubGlobal('fetch', vi.fn(async (input: string, req?: RequestInit) => {
    const url = new URL(input, 'http://controller.test')
    const method = req?.method ?? 'GET'
    const headers = (req?.headers ?? {}) as Record<string, string>
    const body = typeof req?.body === 'string' ? JSON.parse(req.body) : undefined
    const path = url.pathname + url.search
    f.calls.push({ method, path: decodeURIComponent(path), ...(headers['Idempotency-Key'] ? { key: headers['Idempotency-Key'] } : {}), ...(body !== undefined ? { body } : {}) })
    if (url.pathname === '/v1/web/session') return json({ role: 'web', csrf: '' })
    if (url.pathname === '/v1/cluster') return json({ role: 'controller', daemon_id: 'c-1', workers: f.workers })
    if (url.pathname === '/v1/groups' && f.groups) return json({ groups: f.groups })
    if (url.pathname === '/v1/cluster/route') {
      if (f.route.status && f.route.status !== 200) return json({ error: f.route.error ?? 'no route' }, f.route.status)
      return json({ worker: f.route.worker, why: f.route.why })
    }
    const m = /^\/v1\/cluster\/workers\/([^/]+)\/(read|act)\/(.+)$/.exec(url.pathname)
    if (m) {
      const [, name, kind, rest] = m as unknown as [string, string, string, string]
      const sub = decodeURIComponent(rest + url.search)
      if (kind === 'read') {
        const a = f.reads[name]?.[sub]
        if (!a) return json({ worker: name, online: false, error: `${name} is offline since 2026-11-28T09:00:00Z`, age_seconds: 0 }, 503)
        if (a.status && a.status !== 200) return json({ worker: name, online: false, error: a.error, age_seconds: 0 }, a.status)
        return json({ worker: name, online: !a.stale, status: 200, body: a.body, as_of: a.as_of ?? '2026-11-28T12:00:00Z', age_seconds: a.age_seconds ?? 0, stale: a.stale, unsupported: a.unsupported, note: a.note })
      }
      const list = f.acts[name]?.[sub] ?? [{ body: {} }]
      const a = (list.length > 1 ? list.shift() : list[0]) as ActAnswer
      const status = a.status ?? 200
      return json({ worker: name, online: status !== 503, status, body: a.body, unsupported: a.unsupported, note: a.note, error: a.error, age_seconds: 0 }, status)
    }
    return json({ error: `no fake for ${method} ${path}` }, 404)
  }))
  return f
}

/** The calls to one route, without the session and cluster reads around them. */
export const callsTo = (f: FakeController, re: RegExp) => f.calls.filter((c) => re.test(c.path))
