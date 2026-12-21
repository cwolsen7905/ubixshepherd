// The controller's workers (`#/workers`): a row per worker with whether it is linked, its
// version, its open lanes, what runs and waits there, and what it spent today. Selecting one
// opens its summary in the side panel, which offers its page (`#/workers/<name>`).
import { useCallback, useEffect, useMemo, useState } from 'react'
import { usd, since } from '../format'
import { useNow } from '../hooks'
import { go, href, useRoute, withOpen, type Open } from '../router'
import { useAttention, useDaemonVersion } from '../state/context'
import { EmptyState, ErrorState, ListRow, LoadingRows, StatusGlyph } from '../ui'
import { cluster, type ClusterView } from '../cluster/api'
import { useListKeys } from './parts'
import { summarise, type WorkerSummary } from './summary'
import { useClusterWork, workerOf } from './work'

/** How often the list of workers is read again, so a worker coming online shows. */
export const WORKERS_REFRESH_MS = 10_000

/** The controller's view of its workers, read again on a timer. */
export function useClusterView(): { view: ClusterView | null; error: string; reload: () => void } {
  const [view, setView] = useState<ClusterView | null>(null)
  const [error, setError] = useState('')
  const [tick, setTick] = useState(0)
  useEffect(() => {
    let live = true
    cluster.get().then(
      (v) => {
        if (!live) return
        setView(v)
        setError('')
      },
      (e: unknown) => live && setError(e instanceof Error ? e.message : String(e)),
    )
    return () => {
      live = false
    }
  }, [tick])
  useEffect(() => {
    const t = window.setInterval(() => {
      if (document.visibilityState !== 'hidden') setTick((n) => n + 1)
    }, WORKERS_REFRESH_MS)
    return () => window.clearInterval(t)
  }, [])
  const reload = useCallback(() => setTick((n) => n + 1), [])
  return { view, error, reload }
}

/** The side panel item for a worker: `open=worker:1@<name>`. */
export const workerOpen = (name: string): Open => ({ kind: 'worker', id: 1, worker: name })

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`

/** A worker's state as a glyph with its words. */
export function linkMark(s: Pick<WorkerSummary, 'online' | 'since'>, now: number): { glyph: string; tone: 'live' | 'idle'; label: string; words: string } {
  if (s.online) return { glyph: '●', tone: 'live', label: 'online', words: s.since ? `online for ${since(s.since, now) || 'a moment'}` : 'online' }
  return { glyph: '○', tone: 'idle', label: 'offline', words: s.since ? `offline, last seen ${since(s.since, now) || 'just now'} ago` : 'offline, never linked' }
}

/** The sub-line of a worker's row: version, lanes, running, waiting and spend, each named. */
export function workerFacts(s: WorkerSummary): string[] {
  const spend = s.spendToday === null ? 'spend today not read' : `${usd(s.spendToday) || '$0.00'}${s.spendPartial ? '+' : ''} today`
  return [
    s.version ? `v${s.version.replace(/^v/, '')}${s.behind ? ', update available' : ''}` : 'version not known',
    plural(s.lanes, 'open lane'),
    `${s.running} running`,
    `${s.waiting} waiting`,
    spend,
  ]
}

export function WorkersPage() {
  const { view, error, reload } = useClusterView()
  const work = useClusterWork()
  const waiting = useAttention()
  const controllerVersion = useDaemonVersion()
  const now = useNow()
  const route = useRoute()
  const rows = useMemo(
    () => (view?.workers ?? []).map((w) => summarise(w, workerOf(work, w.name), waiting?.items ?? [], controllerVersion, now)),
    [view, work, waiting, controllerVersion, now],
  )
  const open = useCallback((i: number) => {
    const r = rows[i]
    if (r) go(withOpen(window.location.hash, workerOpen(r.name)))
  }, [rows])
  const keys = useListKeys(rows.length, open, true)
  const online = rows.filter((r) => r.online).length

  return (
    <div className="page sh-workers-page" data-component="WorkersPage">
      <header className="page-head">
        <h1>Workers</h1>
        <div className="page-actions">
          {view?.role === 'controller' && (
            <span className="sh-workers-summary">
              {online} online · {rows.length - online} offline
            </span>
          )}
          <a className="sh-btn" href={href.settingsPage('workers')}>
            Add or remove
          </a>
        </div>
      </header>
      {error && !view && <ErrorState what="Workers" error={error} onRetry={reload} />}
      {!view && !error && <LoadingRows />}
      {view && view.role !== 'controller' && (
        <EmptyState title="Not a controller">
          This daemon is not a controller, so it has no workers. A hosted daemon with <code>cluster.role: controller</code> in its
          config file is one; machines then link to it as workers.
        </EmptyState>
      )}
      {view?.role === 'controller' && rows.length === 0 && (
        <EmptyState title="No worker yet">
          Add one under <a href={href.settingsPage('workers')}>Settings, Workers</a>, then run <code>shepherd cluster join</code> on that machine with
          its code.
        </EmptyState>
      )}
      {rows.length > 0 && (
        <ul className="sh-worker-list" aria-label="Workers" onKeyDown={keys.onKeyDown} data-component="WorkerRows">
          {rows.map((r, i) => {
            const mark = linkMark(r, now)
            const o = workerOpen(r.name)
            const here = route.open?.kind === 'worker' && route.open.worker === r.name
            return (
              <li key={r.name} data-worker={r.name}>
                <ListRow
                  glyph={mark.glyph}
                  tone={mark.tone}
                  glyphLabel={mark.label}
                  title={r.name}
                  sub={[mark.words, ...workerFacts(r)].join(' · ')}
                  badge={
                    r.waiting > 0 ? (
                      <span className="sh-workers-waiting">
                        <StatusGlyph glyph="?" tone="warn" label="Waiting on you" /> {plural(r.waiting, 'item')} waiting on you
                      </span>
                    ) : undefined
                  }
                  selected={here || (keys.cursor === i && !route.open)}
                  onSelect={() => {
                    keys.setCursor(i)
                    go(withOpen(window.location.hash, o))
                  }}
                />
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
