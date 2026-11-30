// The work on each worker, in the lists that show the controller's own: lanes on the Board,
// repos on Projects, runs on Runs. Each row names its worker with a chip, and opens in the
// side panel by the worker's name and its own id.
import { useCallback, useMemo } from 'react'
import type { RunView } from '../api/types'
import { since } from '../format'
import { useNow } from '../hooks'
import { go, useRoute, withOpen, type Open } from '../router'
import { GroupHeader, ListRow, type GlyphTone } from '../ui'
import { useListKeys, WorkerChip } from './parts'
import { useAttention } from '../state/context'
import { useClusterWork, workerKey, type WorkerWork } from './work'

/** A run's state as a glyph with its words. */
export function runMark(state: string): { glyph: string; tone: GlyphTone; label: string } {
  switch (state) {
    case 'running':
      return { glyph: '●', tone: 'live', label: 'running' }
    case 'succeeded':
      return { glyph: '✓', tone: 'ok', label: 'succeeded' }
    case 'failed':
    case 'interrupted':
      return { glyph: '✗', tone: 'bad', label: state }
    case 'stopped':
      return { glyph: '○', tone: 'idle', label: 'stopped' }
    default:
      return { glyph: '○', tone: 'idle', label: state || 'not started' }
  }
}

const isOpen = (route: { open?: Open }, o: Open) =>
  route.open?.kind === o.kind && route.open.id === o.id && route.open.worker === o.worker

function openIt(o: Open) {
  go(withOpen(window.location.hash, o))
}

/** The workers worth a heading: read, or with something to say about why not. */
function shown(workers: WorkerWork[]): WorkerWork[] {
  return workers.filter((w) => w.fresh !== null || w.problem)
}

function Problems({ workers }: { workers: WorkerWork[] }) {
  const bad = workers.filter((w) => w.fresh === null && w.problem)
  if (bad.length === 0) return null
  return (
    <>
      {bad.map((w) => (
        <p key={w.info.name} className="sh-worker-note" data-component="WorkerProblem">
          {w.info.name}: {w.problem}
        </p>
      ))}
    </>
  )
}

/**
 * Each worker's open lanes, newest activity first. On the Board: under a project, `only`
 * names that project's lanes (by worker and id) and the list shows nothing when none is
 * read; below the groups, `except` leaves out those already shown under one.
 */
export function WorkerLanes({ globalKeys = false, only, except, project }: { globalKeys?: boolean; only?: Set<string>; except?: Set<string>; project?: string }) {
  const work = useClusterWork()
  // What waits on the person comes up the link into the controller's own list.
  const waiting = useAttention()
  const now = useNow()
  const route = useRoute()
  const rows = useMemo(
    () =>
      work.workers.flatMap((w) =>
        w.lanes.filter((l) => {
          const k = workerKey(w.info.name, l.lane.id)
          return (!only || only.has(k)) && !except?.has(k)
        }).map((l) => {
          const latest = w.runs.filter((r) => r.run.lane_id === l.lane.id).sort((a, b) => b.run.id - a.run.id)[0]?.run
          const asks = (waiting?.items ?? []).filter((it) => it.worker === w.info.name && it.lane === l.lane.name && (!it.repo || it.repo === l.lane.repo)).length
          return { w, l, latest, asks }
        }),
      ),
    [work.workers, waiting, only, except],
  )
  const enter = useCallback((i: number) => {
    const r = rows[i]
    if (r) openIt({ kind: 'lane', id: r.l.lane.id, worker: r.w.info.name })
  }, [rows])
  const keys = useListKeys(rows.length, enter, globalKeys)
  if (!work.controller || shown(work.workers).length === 0) return null
  if (only && rows.length === 0) return null
  const headId = project === undefined ? 'worker-lanes-h' : `worker-lanes-h-${project}`
  return (
    <section className="sh-worker-section" aria-labelledby={headId} data-component="WorkerLanes" data-project={project}>
      <div role="heading" aria-level={project === undefined ? 2 : 3}>
        <GroupHeader id={headId} label={project === undefined && except?.size ? 'On workers, in no project' : 'On workers'} hint={`${rows.length} open ${rows.length === 1 ? 'lane' : 'lanes'}`} />
      </div>
      {!only && <Problems workers={work.workers} />}
      {rows.length === 0 && <p className="sh-worker-note">{except?.size ? 'No other open lane on a worker.' : 'No open lane on any worker.'}</p>}
      <ul className="sh-worker-list" onKeyDown={keys.onKeyDown}>
        {rows.map(({ w, l, latest, asks }, i) => {
          const o: Open = { kind: 'lane', id: l.lane.id, worker: w.info.name }
          const mark = asks > 0 ? { glyph: '?', tone: 'warn' as GlyphTone, label: 'waiting on you' } : latest?.state === 'running' ? runMark('running') : { glyph: '○', tone: 'idle' as GlyphTone, label: 'idle' }
          return (
            <li key={workerKey(w.info.name, l.lane.id)} data-worker={w.info.name} data-lane-id={l.lane.id}>
              <ListRow
                variant="lane"
                glyph={mark.glyph}
                tone={mark.tone}
                glyphLabel={mark.label}
                title={l.lane.name}
                titleAttr={`${l.lane.repo}:${l.lane.name} on ${w.info.name}`}
                sub={[l.lane.repo, latest ? `run ${latest.id} ${runMark(latest.state).label}` : 'no run yet', latest?.agent, asks > 0 ? `${asks} waiting on you` : ''].filter(Boolean).join(' · ')}
                badge={<WorkerChip worker={w.info.name} fresh={w.fresh} now={now} />}
                age={since(l.lane.last_activity ?? l.lane.created, now)}
                selected={isOpen(route, o) || (keys.cursor === i && !route.open)}
                onSelect={() => {
                  keys.setCursor(i)
                  openIt(o)
                }}
              />
            </li>
          )
        })}
      </ul>
    </section>
  )
}

/** Each worker's repos, to see them and open a lane in one. On Projects. */
export function WorkerRepos({ globalKeys = false }: { globalKeys?: boolean }) {
  const work = useClusterWork()
  const now = useNow()
  const route = useRoute()
  const rows = useMemo(() => work.workers.flatMap((w) => w.repos.map((r) => ({ w, r }))), [work.workers])
  const enter = useCallback((i: number) => {
    const r = rows[i]
    if (r) openIt({ kind: 'repo', id: r.r.repo.id, worker: r.w.info.name })
  }, [rows])
  const keys = useListKeys(rows.length, enter, globalKeys)
  if (!work.controller || shown(work.workers).length === 0) return null
  return (
    <section className="sh-worker-section" aria-labelledby="worker-repos-h" data-component="WorkerRepos">
      <div role="heading" aria-level={2}>
        <GroupHeader id="worker-repos-h" label="Repos on workers" hint="Select one to open a lane in it" />
      </div>
      <Problems workers={work.workers} />
      {rows.length === 0 && <p className="sh-worker-note">No worker has a repo yet.</p>}
      <ul className="sh-worker-list" onKeyDown={keys.onKeyDown}>
        {rows.map(({ w, r }, i) => {
          const o: Open = { kind: 'repo', id: r.repo.id, worker: w.info.name }
          const lanes = w.lanes.filter((l) => l.lane.repo_id === r.repo.id).length
          return (
            <li key={workerKey(w.info.name, r.repo.id)} data-worker={w.info.name} data-repo-id={r.repo.id}>
              <ListRow
                glyph="○"
                glyphLabel="repo"
                title={r.repo.name}
                titleAttr={r.repo.remote || r.repo.name}
                sub={[r.repo.remote || 'no remote: a lane can open, but no other worker can match it', `${lanes} open ${lanes === 1 ? 'lane' : 'lanes'}`].join(' · ')}
                badge={<WorkerChip worker={w.info.name} fresh={w.fresh} now={now} />}
                selected={isOpen(route, o) || (keys.cursor === i && !route.open)}
                onSelect={() => {
                  keys.setCursor(i)
                  openIt(o)
                }}
              />
            </li>
          )
        })}
      </ul>
    </section>
  )
}

/** Each worker's newest runs, newest first. On Runs; `lane` narrows to one worker lane. */
export function WorkerRuns({ globalKeys = false, limit = 50 }: { globalKeys?: boolean; limit?: number }) {
  const work = useClusterWork()
  const now = useNow()
  const route = useRoute()
  const rows = useMemo(
    () => work.workers.flatMap((w) => w.runs.map((r) => ({ w, run: r.run }))).sort((a, b) => b.run.started.localeCompare(a.run.started)).slice(0, limit),
    [work.workers, limit],
  )
  const enter = useCallback((i: number) => {
    const r = rows[i]
    if (r) openIt({ kind: 'run', id: r.run.id, worker: r.w.info.name })
  }, [rows])
  const keys = useListKeys(rows.length, enter, globalKeys)
  if (!work.controller || shown(work.workers).length === 0) return null
  return (
    <section className="sh-worker-section" aria-labelledby="worker-runs-h" data-component="WorkerRuns">
      <div role="heading" aria-level={2}>
        <GroupHeader id="worker-runs-h" label="Runs on workers" hint={`newest ${rows.length}`} />
      </div>
      <Problems workers={work.workers} />
      {rows.length === 0 && <p className="sh-worker-note">No run on any worker yet.</p>}
      <ul className="sh-worker-list" onKeyDown={keys.onKeyDown}>
        {rows.map(({ w, run }, i) => (
          <WorkerRunRow
            key={workerKey(w.info.name, run.id)}
            worker={w}
            run={run}
            now={now}
            selected={isOpen(route, { kind: 'run', id: run.id, worker: w.info.name }) || (keys.cursor === i && !route.open)}
            onSelect={() => {
              keys.setCursor(i)
              openIt({ kind: 'run', id: run.id, worker: w.info.name })
            }}
          />
        ))}
      </ul>
    </section>
  )
}

export function WorkerRunRow({ worker, run, now, selected, onSelect, href }: { worker: WorkerWork | { info: { name: string }; fresh: WorkerWork['fresh'] }; run: RunView; now: number; selected?: boolean; onSelect?: () => void; href?: string }) {
  const mark = runMark(run.state)
  return (
    <li data-worker={worker.info.name} data-run-id={run.id}>
      <ListRow
        glyph={mark.glyph}
        tone={mark.tone}
        glyphLabel={mark.label}
        title={`Run ${run.id} · ${run.lane}`}
        titleAttr={run.prompt}
        sub={[run.repo, run.agent, run.model ? run.model.slice(run.model.lastIndexOf('/') + 1) : '', mark.label].filter(Boolean).join(' · ')}
        badge={<WorkerChip worker={worker.info.name} fresh={worker.fresh} now={now} />}
        age={since(run.ended ?? run.started, now)}
        selected={selected}
        onSelect={onSelect}
        href={href}
      />
    </li>
  )
}
