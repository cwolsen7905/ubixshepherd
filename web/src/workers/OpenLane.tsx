// Opening a lane in a repo a worker has. The controller says which worker serves the repo
// for the person (their own first), by its origin, and the lane opens there; a first task,
// when given, starts its run in the same action. The lane then stays on that worker.
import { useState } from 'react'
import { href } from '../router'
import { Button } from '../ui'
import { actOnWorker, normalizeOrigin, routeWorker, WorkerError } from './api'
import { WorkerAnswer } from './parts'
import { useWorkerAction } from './useAction'
import { clusterWork, readClusterWork, useClusterWork, workerOf, type ClusterWork, type WorkerRepo } from './work'

interface Opened {
  worker: string
  why: string
  laneId: number
  lane: string
  run?: number
}

/** The worker's own id for the repo at `origin`, from what was read of it. */
function repoOn(work: ClusterWork, worker: string, origin: string): number | undefined {
  const norm = normalizeOrigin(origin)
  return workerOf(work, worker)?.repos.find((r) => r.repo.remote && normalizeOrigin(r.repo.remote) === norm)?.repo.id
}

/** The agents any worker with this repo reported, in the order first seen. */
function agentsFor(work: ClusterWork, origin: string): string[] {
  const norm = normalizeOrigin(origin)
  const out: string[] = []
  for (const w of work.workers) {
    if (!w.repos.some((r) => r.repo.remote && normalizeOrigin(r.repo.remote) === norm)) continue
    for (const a of w.info.agents ?? []) if (!out.includes(a)) out.push(a)
  }
  return out
}

export function WorkerOpenLane({ worker, repoId }: { worker: string; repoId: number }) {
  const work = useClusterWork()
  const found: WorkerRepo | undefined = workerOf(work, worker)?.repos.find((r) => r.repo.id === repoId)
  if (!work.ready) return <p className="sh-worker-note">Reading {worker}</p>
  if (!found) return <p className="sh-worker-note">No repo {repoId} on {worker}, or it has not been read yet.</p>
  const anywhere = agentsFor(work, found.repo.remote ?? '')
  return (
    <>
      <p className="sh-worker-note">
        <a href={href.repoFiles({ repo: found.repo.name, worker })}>Read {found.repo.name}’s files on {worker}</a>
      </p>
      <OpenLaneForm key={`${worker}#${repoId}`} found={found} agents={anywhere.length ? anywhere : (workerOf(work, worker)?.info.agents ?? [])} />
    </>
  )
}

function OpenLaneForm({ found, agents }: { found: WorkerRepo; agents: string[] }) {
  const [name, setName] = useState('')
  const [scope, setScope] = useState('')
  const [agent, setAgent] = useState(agents[0] ?? '')
  const [task, setTask] = useState('')
  const act = useWorkerAction<Opened>()
  const origin = found.repo.remote ?? ''
  const globs = scope.split(/[\s,]+/).map((g) => g.trim()).filter(Boolean)
  const chosen = agent || agents[0] || ''
  const ready = name.trim() !== '' && globs.length > 0 && (!task.trim() || chosen !== '')

  const edit = (f: () => void) => {
    if (act.error || act.done) act.reset()
    f()
  }

  const open = () => {
    if (!ready || act.busy) return
    const lane = name.trim()
    const first = task.trim()
    void act.run(async (key): Promise<Opened> => {
      // Which worker: the controller's rule (the lane's own, then the person's own, then the first by name).
      let target = found.worker
      let why = 'the only worker with this repo has no remote to route by'
      if (origin) {
        const r = await routeWorker(origin, chosen)
        target = r.worker
        why = r.why
      }
      let repoId = origin ? repoOn(clusterWork.get(), target, origin) : found.repo.id
      if (repoId === undefined) repoId = repoOn(await readClusterWork(), target, origin)
      if (repoId === undefined) throw new WorkerError(target, 0, 'failed', `${target} serves this repo, but its repos could not be read to find its own id for it`)
      // One action, two steps: each has its own key under this one, as the CLI names them.
      const opened = await actOnWorker<{ id: number; name: string }>(target, 'lanes', { repo_id: repoId, name: lane, scope: globs, origin: { via: 'web' } }, `${key}.1`)
      let run: number | undefined
      if (first) run = (await actOnWorker<{ id: number }>(target, 'runs', { lane_id: opened.id, agent: chosen, prompt: first }, `${key}.2`)).id
      void clusterWork.refresh()
      return { worker: target, why, laneId: opened.id, lane: opened.name || lane, ...(run ? { run } : {}) }
    })
  }

  return (
    <div className="sh-worker-form" data-component="WorkerOpenLane">
      <p>
        Open a lane in <strong>{found.repo.name}</strong>
        {origin ? (
          <>
            {' '}
            (<code>{normalizeOrigin(origin)}</code>). The controller picks the worker that serves it: yours first.
          </>
        ) : (
          ' on its worker. It has no remote, so no other worker can match it.'
        )}
      </p>
      {act.done === null && (
        <>
          <label htmlFor="wol-name">Lane name</label>
          <input id="wol-name" className="sh-input" type="text" value={name} placeholder="fix-login" onChange={(e) => edit(() => setName(e.target.value))} />
          <label htmlFor="wol-scope">Scope: the paths its work stays inside, as globs</label>
          <input id="wol-scope" className="sh-input" type="text" value={scope} placeholder="internal/auth/**, docs/auth.md" onChange={(e) => edit(() => setScope(e.target.value))} />
          <label htmlFor="wol-agent">Agent</label>
          <select id="wol-agent" className="sh-input" value={chosen} onChange={(e) => edit(() => setAgent(e.target.value))}>
            {agents.length === 0 && <option value="">No agent reported</option>}
            {agents.map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
          <label htmlFor="wol-task">First task (optional: starts a run at once)</label>
          <textarea id="wol-task" className="sh-input" rows={3} value={task} onChange={(e) => edit(() => setTask(e.target.value))} />
          <div className="sh-actions">
            <Button variant="primary" disabled={!ready || act.busy} onClick={open}>
              Open lane
            </Button>
          </div>
        </>
      )}
      <WorkerAnswer
        error={act.error}
        busy={act.busy}
        done={
          act.done
            ? `Opened lane ${act.done.lane} on ${act.done.worker} (${act.done.why})${act.done.run ? `, and started run ${act.done.run}` : ''}.`
            : null
        }
        onRetry={() => void act.retry()}
      />
      {act.done && (
        <p>
          <a className="sh-link" href={href.workerLane(act.done.worker, act.done.laneId)}>
            Open lane {act.done.lane}
          </a>
        </p>
      )}
    </div>
  )
}
