// A worker's lane: what it is, its runs, what waits on the person in it, and the actions a
// person takes on it there (start, continue or stop a run, ship or close the lane). Every
// action goes to the lane's own worker: a lane stays on the worker that opened it.
import { useEffect, useState } from 'react'
import type { LaneClosed, LaneShipped, RunView } from '../api/types'
import { since } from '../format'
import { useNow } from '../hooks'
import { href } from '../router'
import { Button, Confirm, GroupHeader } from '../ui'
import { actOnWorker, routeWorker, WorkerError } from './api'
import { WorkerDecisionAnswer, WorkerRequestClose } from './answer'
import { WorkerRunRow } from './lists'
import { WorkerAnswer, WorkerChip } from './parts'
import { useWorkerAction } from './useAction'
import { useWorkerRead } from './useRead'
import { useWorkerWaiting } from './waiting'
import { clusterWork, findLane, useClusterWork, workerOf, type WorkerLane } from './work'

/** How often a lane's runs are read while one runs, and while none does. */
const RUNS_POLL = { running: 5000, idle: 15_000 }

interface Started {
  id: number
  state?: string
}

export function WorkerLaneView({ worker, id, full = false }: { worker: string; id: number; full?: boolean }) {
  const work = useClusterWork()
  const waiting = useWorkerWaiting()
  const now = useNow()
  const w = workerOf(work, worker)
  const found = findLane(work, worker, id)
  const runsRead = useWorkerRead<RunView[]>(worker, `runs?lane_id=${id}&limit=50`, RUNS_POLL.idle)
  const runs = Array.isArray(runsRead.data?.body) ? runsRead.data.body : (w?.runs.filter((r) => r.run.lane_id === id).map((r) => r.run) ?? [])
  const latest = [...runs].sort((a, b) => b.id - a.id)[0]
  const running = latest?.state === 'running'
  const reload = runsRead.reload
  // While the latest run runs, its state and the next one are read more often.
  useEffect(() => {
    if (!running) return
    const t = window.setInterval(reload, RUNS_POLL.running)
    return () => window.clearInterval(t)
  }, [running, reload])

  if (!work.ready) return <p className="sh-worker-note">Reading {worker}</p>
  if (!found) {
    return (
      <div data-component="WorkerLaneView">
        <p className="sh-worker-note">
          No open lane {id} on {worker}
          {w?.problem ? `: ${w.problem}` : w ? '. It may have closed.' : ', or the worker is not linked to this controller.'}
        </p>
      </div>
    )
  }
  const { lane } = found
  const fresh = w?.fresh ?? null
  const decisions = waiting.decisions.filter((d) => d.worker === worker && d.decision.lane === lane.name && d.decision.repo === lane.repo)
  const requests = waiting.requests.filter((r) => r.worker === worker && (r.request.from_lane === lane.name || r.request.lane === lane.name) && r.request.repo === lane.repo)

  return (
    <div className={full ? 'sh-worker-page' : undefined} data-component="WorkerLaneView">
      {full ? (
        <h1>
          {lane.name} <WorkerChip worker={worker} fresh={fresh} now={now} />
        </h1>
      ) : (
        <p>
          <strong>{lane.name}</strong> <WorkerChip worker={worker} fresh={fresh} now={now} />
        </p>
      )}
      <dl className="sh-dl">
        <dt>Repo</dt>
        <dd>
          {lane.repo} · <a href={href.repoFiles({ repo: lane.repo, worker, ...(lane.state === 'open' ? { lane: lane.name } : {}) })}>Read its files</a>
        </dd>
        <dt>Branch</dt>
        <dd>
          <code>{lane.branch}</code> from <code>{lane.base}</code>
        </dd>
        <dt>Scope</dt>
        <dd>{lane.scope.length ? lane.scope.map((g) => <code key={g}>{g} </code>) : 'none'}</dd>
        <dt>Worktree</dt>
        <dd>
          <code>{lane.worktree}</code> on {worker}
        </dd>
        <dt>Opened</dt>
        <dd>{since(lane.created, now)} ago{lane.origin.via ? ` from ${lane.origin.via}` : ''}</dd>
      </dl>

      {decisions.length > 0 && (
        <section className="sh-worker-section" aria-label="Waiting on you">
          <GroupHeader label="Waiting on you" warn />
          {decisions.map((d) => (
            <WorkerDecisionAnswer key={d.decision.id} worker={worker} decision={d.decision} />
          ))}
        </section>
      )}

      <section className="sh-worker-section" aria-label="Run">
        <GroupHeader label="Run" />
        <RunActions found={found} agents={w?.info.agents ?? []} stored={(w?.info.lanes ?? []).some((l) => l.id === id)} latest={latest} onDone={runsRead.reload} />
      </section>

      <section className="sh-worker-section" aria-label="Runs">
        <GroupHeader label="Runs" hint={runs.length ? `${runs.length}` : undefined} />
        {runsRead.error && !runsRead.data && <p className="sh-worker-note">Runs not read: {runsRead.error.message}</p>}
        {runs.length === 0 && !runsRead.error && <p className="sh-worker-note">No run in this lane yet.</p>}
        <ul className="sh-worker-runs">
          {[...runs].sort((a, b) => b.id - a.id).map((r) => (
            <WorkerRunRow key={r.id} worker={{ info: { name: worker }, fresh }} run={r} now={now} href={href.workerLog(worker, r.id)} />
          ))}
        </ul>
      </section>

      <section className="sh-worker-section" aria-label="Lane">
        <GroupHeader label="Lane" />
        <LaneActions found={found} running={running} onDone={runsRead.reload} />
      </section>

      {requests.length > 0 && (
        <section className="sh-worker-section" aria-label="Requests">
          <GroupHeader label="Requests" />
          {requests.map((r) => (
            <WorkerRequestClose key={r.request.id} worker={worker} request={r.request} />
          ))}
        </section>
      )}
    </div>
  )
}

/**
 * Start a run (agent and prompt), continue the latest one, or stop the one going. Starting
 * and continuing ask the controller first whether the lane's worker still serves its repo
 * with that agent; stopping goes straight to it.
 */
function RunActions({ found, agents, stored, latest, onDone }: { found: WorkerLane; agents: string[]; stored: boolean; latest?: RunView; onDone: () => void }) {
  const { worker, lane, origin } = found
  const [agent, setAgent] = useState(agents[0] ?? '')
  const [prompt, setPrompt] = useState('')
  const [stopping, setStopping] = useState(false)
  const start = useWorkerAction<Started>()
  const stop = useWorkerAction<unknown>()
  const running = latest?.state === 'running'
  const canContinue = latest !== undefined && !running
  const chosen = agent || agents[0] || ''

  const send = (mode: 'start' | 'continue') => {
    const text = prompt.trim()
    if (!text) return
    void start
      .run(async (key) => {
        // A lane stays on its worker: the route says 409 when that worker is offline or lost the repo.
        // A lane the controller has stored is routed by its name; one it has not yet by its worker.
        if (origin) {
          const ag = mode === 'start' ? chosen : ''
          const r = stored ? await routeWorker(origin, ag, '', lane.name) : await routeWorker(origin, ag, worker)
          if (r.worker !== worker) throw new WorkerError(worker, 409, 'conflict', `the controller has lane ${lane.name} on ${r.worker}, not ${worker}`)
        }
        const body = mode === 'continue' && latest ? { continue: latest.id, prompt: text } : { lane_id: lane.id, agent: chosen, prompt: text }
        return actOnWorker<Started>(worker, 'runs', body, key)
      })
      .then((r) => {
        if (r) {
          setPrompt('')
          onDone()
          void clusterWork.refresh()
        }
      })
  }
  const edit = (f: () => void) => {
    if (start.error || start.done) start.reset()
    f()
  }

  return (
    <div data-component="WorkerRunActions">
      {running && latest && (
        <p>
          Run {latest.id} is running with {latest.agent}.{' '}
          <Button size="small" variant="danger" disabled={stop.busy} onClick={() => setStopping(true)}>
            Stop run {latest.id}
          </Button>
        </p>
      )}
      <WorkerAnswer error={stop.error} busy={stop.busy} done={stop.done !== null ? `Stopping run ${latest?.id ?? ''} on ${worker}.` : null} onRetry={() => void stop.retry()} />
      {!running && (
        <div className="sh-worker-form">
          {!canContinue && (
            <>
              <label htmlFor={`wa-${worker}-${lane.id}`}>Agent</label>
              <select id={`wa-${worker}-${lane.id}`} className="sh-input" value={chosen} onChange={(e) => edit(() => setAgent(e.target.value))}>
                {agents.length === 0 && <option value="">No agent reported</option>}
                {agents.map((a) => (
                  <option key={a} value={a}>
                    {a}
                  </option>
                ))}
              </select>
            </>
          )}
          <label htmlFor={`wp-${worker}-${lane.id}`}>{canContinue ? `Continue run ${latest.id} (${latest.agent}) with` : 'Task'}</label>
          <textarea
            id={`wp-${worker}-${lane.id}`}
            className="sh-input"
            rows={3}
            value={prompt}
            onChange={(e) => edit(() => setPrompt(e.target.value))}
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                e.preventDefault()
                send(canContinue ? 'continue' : 'start')
              }
            }}
          />
          <div className="sh-actions">
            {canContinue ? (
              <Button variant="primary" disabled={!prompt.trim() || start.busy} onClick={() => send('continue')}>
                Continue run {latest.id}
              </Button>
            ) : (
              <Button variant="primary" disabled={!prompt.trim() || !chosen || start.busy} onClick={() => send('start')}>
                Start run
              </Button>
            )}
          </div>
        </div>
      )}
      <WorkerAnswer
        error={start.error}
        busy={start.busy}
        done={start.done ? `Started run ${start.done.id} on ${worker}.` : null}
        onRetry={() => void start.retry()}
      />
      <Confirm
        open={stopping}
        title={`Stop run ${latest?.id ?? ''} on ${worker}?`}
        items={['The agent is ended where it is. Its commits and log stay.']}
        confirmLabel="Stop run"
        tone="danger"
        onCancel={() => setStopping(false)}
        onConfirm={() => {
          setStopping(false)
          const id = latest?.id
          if (id) void stop.run((key) => actOnWorker(worker, `runs/${id}/stop`, {}, key)).then((ok) => ok !== null && onDone())
        }}
      />
    </div>
  )
}

/**
 * Ship the lane (the worker runs the repo's gate, pushes and opens or updates the merge
 * request) or close it (its worktree goes, after a confirm that can force a close of work
 * not yet merged). Both go straight to the lane's own worker. Shipping is the person's
 * commit action; closing is destructive.
 */
function LaneActions({ found, running, onDone }: { found: WorkerLane; running: boolean; onDone: () => void }) {
  const { worker, lane } = found
  const [closing, setClosing] = useState(false)
  const [force, setForce] = useState(false)
  const ship = useWorkerAction<LaneShipped>()
  const close = useWorkerAction<LaneClosed>()
  const busy = ship.busy || close.busy

  return (
    <div className="sh-worker-lane-actions" data-component="WorkerLaneActions">
      <div className="sh-actions">
        <Button
          variant="attention"
          disabled={busy || running}
          title={running ? 'Ship when the run ends' : `Runs the repo's gate on ${worker}, then pushes and opens or updates the merge request`}
          onClick={() => {
            if (ship.done || (ship.error && !ship.error.retryable)) ship.reset()
            void ship.run((key) => actOnWorker<LaneShipped>(worker, `lanes/${lane.id}/ship`, {}, key)).then((r) => {
              if (r) {
                onDone()
                void clusterWork.refresh()
              }
            })
          }}
        >
          Ship lane
        </Button>
        <Button variant="danger" disabled={busy} onClick={() => setClosing(true)}>
          Close lane
        </Button>
      </div>
      <WorkerAnswer error={ship.error} busy={ship.busy} done={ship.done ? ship.done.message || `Shipped lane ${lane.name} on ${worker}.` : null} onRetry={() => void ship.retry()} />
      <WorkerAnswer error={close.error} busy={close.busy} done={close.done ? `Closed lane ${close.done.lane.name} on ${worker}.` : null} onRetry={() => void close.retry()} />
      <Confirm
        open={closing}
        title={`Close lane ${lane.name} on ${worker}?`}
        items={[`Its worktree on ${worker} is removed.`, 'Its branch is deleted only when it is merged into its base.']}
        confirmLabel="Close lane"
        tone="danger"
        onCancel={() => setClosing(false)}
        onConfirm={() => {
          setClosing(false)
          if (close.error && !close.error.retryable) close.reset()
          void close.run((key) => actOnWorker<LaneClosed>(worker, `lanes/${lane.id}/close`, { force }, key)).then((r) => {
            if (r) void clusterWork.refresh()
          })
        }}
      >
        <label className="sh-worker-force">
          <input type="checkbox" checked={force} onChange={(e) => setForce(e.target.checked)} /> Close although neither git nor the forge shows it merged, discarding uncommitted changes
        </label>
      </Confirm>
    </div>
  )
}
