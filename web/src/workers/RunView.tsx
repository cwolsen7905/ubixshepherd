// A worker's run: what it is, its log (redacted on the worker, as always), and stopping it.
import { useCallback, useState } from 'react'
import type { RunLog as RunLogChunk, RunView } from '../api/types'
import { since } from '../format'
import { useNow } from '../hooks'
import { href } from '../router'
import { Button, Confirm } from '../ui'
import { RunLog } from '../ui/RunLog'
import { actOnWorker, readWorker } from './api'
import { runMark } from './lists'
import { WorkerAnswer, WorkerChip } from './parts'
import { useWorkerAction } from './useAction'
import { useWorkerRead } from './useRead'
import { StatusGlyph } from '../ui'

export function WorkerRunView({ worker, id, full = false }: { worker: string; id: number; full?: boolean }) {
  const now = useNow()
  const read = useWorkerRead<RunView>(worker, `runs/${id}`, 5000)
  const run = read.data?.body
  const stop = useWorkerAction<unknown>()
  const [stopping, setStopping] = useState(false)
  const log = useCallback(async (runId: number, offset: number): Promise<RunLogChunk> => {
    const r = await readWorker<RunLogChunk>(worker, `runs/${runId}/log?offset=${offset}`)
    return r.body ?? { data: '', offset, done: true }
  }, [worker])

  if (read.error && !run) return <p className="sh-worker-note" role="alert">Run {id} on {worker} not read: {read.error.message}</p>
  if (!run) return <p className="sh-worker-note">Reading run {id} on {worker}</p>
  const mark = runMark(run.state)
  const Title = full ? 'h1' : 'p'
  return (
    <div className={full ? 'sh-worker-page' : undefined} data-component="WorkerRunView">
      <Title>
        <StatusGlyph glyph={mark.glyph} tone={mark.tone} label={mark.label} /> Run {run.id} {mark.label} <WorkerChip worker={worker} fresh={read.data} now={now} />
      </Title>
      <dl className="sh-dl">
        <dt>Lane</dt>
        <dd>
          <a className="sh-link" href={href.workerLane(worker, run.lane_id)}>
            {run.repo}:{run.lane}
          </a>
        </dd>
        <dt>Agent</dt>
        <dd title={run.model || undefined}>
          {run.agent}
          {run.model ? ` · ${run.model.slice(run.model.lastIndexOf('/') + 1)}` : ''}
        </dd>
        <dt>Started</dt>
        <dd>{since(run.started, now)} ago</dd>
        {run.ended && (
          <>
            <dt>Ended</dt>
            <dd>{since(run.ended, now)} ago</dd>
          </>
        )}
        <dt>Commits</dt>
        <dd>{run.commits}</dd>
        {run.error && (
          <>
            <dt>Error</dt>
            <dd>{run.error}</dd>
          </>
        )}
        <dt>Task</dt>
        <dd>{run.prompt}</dd>
      </dl>
      {run.state === 'running' && (
        <p>
          <Button size="small" variant="danger" disabled={stop.busy} onClick={() => setStopping(true)}>
            Stop run {run.id}
          </Button>
        </p>
      )}
      <WorkerAnswer error={stop.error} busy={stop.busy} done={stop.done !== null ? `Stopping run ${run.id} on ${worker}.` : null} onRetry={() => void stop.retry()} />
      {!full && (
        <p>
          <a className="sh-link" href={href.workerLog(worker, run.id)}>
            Read the whole log
          </a>
        </p>
      )}
      <div className={full ? undefined : 'sh-worker-log'}>
        <RunLog id={run.id} state={run.state} variant={run.state === 'running' ? 'live' : 'finished'} read={log} />
      </div>
      <Confirm
        open={stopping}
        title={`Stop run ${run.id} on ${worker}?`}
        items={['The agent is ended where it is. Its commits and log stay.']}
        confirmLabel="Stop run"
        tone="danger"
        onCancel={() => setStopping(false)}
        onConfirm={() => {
          setStopping(false)
          void stop.run((key) => actOnWorker(worker, `runs/${run.id}/stop`, {}, key)).then((ok) => ok !== null && read.reload())
        }}
      />
    </div>
  )
}
