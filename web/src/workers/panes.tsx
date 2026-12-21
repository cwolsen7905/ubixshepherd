// What the side panel shows for an item on a worker (`open=kind:id@worker`), and the pages
// of a worker's lane and run. The ids are the worker's own.
import { useEffect } from 'react'
import { BackLink } from '../components/BackLink'
import type { Open } from '../router'
import { WorkerDecisionAnswer, WorkerRequestClose } from './answer'
import { WorkerRunView } from './RunView'
import { WorkerLaneView } from './LaneView'
import { WorkerOpenLane } from './OpenLane'
import { WorkerSummaryPane } from './WorkerPage'
import { findDecision, findRequest, useWorkerWaiting } from './waiting'

function DecisionOn({ worker, id }: { worker: string; id: number }) {
  const waiting = useWorkerWaiting()
  const d = findDecision(waiting, worker, id)
  if (!waiting.ready) return <p className="sh-worker-note">Reading {worker}</p>
  if (!d) return <p className="sh-worker-note">Decision {id} on {worker} is not open, or {worker} could not be read.</p>
  return <WorkerDecisionAnswer worker={worker} decision={d.decision} keys />
}

function RequestOn({ worker, id }: { worker: string; id: number }) {
  const waiting = useWorkerWaiting()
  const r = findRequest(waiting, worker, id)
  if (!waiting.ready) return <p className="sh-worker-note">Reading {worker}</p>
  if (!r) return <p className="sh-worker-note">Request {id} on {worker} is not open, or {worker} could not be read.</p>
  return <WorkerRequestClose worker={worker} request={r.request} />
}

/** The side panel's body for an item on a worker. */
export function WorkerPane({ open }: { open: Open & { worker: string } }) {
  const { worker, id } = open
  let body
  switch (open.kind) {
    case 'lane':
    case 'mr':
      body = <WorkerLaneView key={`${worker}#${id}`} worker={worker} id={id} />
      break
    case 'run':
      body = <WorkerRunView key={`${worker}#${id}`} worker={worker} id={id} />
      break
    case 'decision':
      body = <DecisionOn key={`${worker}#${id}`} worker={worker} id={id} />
      break
    case 'request':
      body = <RequestOn key={`${worker}#${id}`} worker={worker} id={id} />
      break
    case 'worker':
      body = <WorkerSummaryPane name={worker} />
      break
    case 'repo':
      body = <WorkerOpenLane key={`${worker}#${id}`} worker={worker} repoId={id} />
      break
    default:
      body = <p className="sh-worker-note">Nothing on {worker} to show for {open.kind} {id}.</p>
  }
  return (
    <div className="inspector-body" data-component="WorkerPane" data-worker={worker}>
      {body}
    </div>
  )
}

function useTitle(t: string) {
  useEffect(() => {
    document.title = `${t} · Shepherd`
    return () => {
      document.title = 'Shepherd'
    }
  }, [t])
}

/** A worker's lane as a page: `#/workers/{name}/lanes/{id}`. */
export function WorkerLanePage({ worker, id }: { worker: string; id: number }) {
  useTitle(`Lane ${id} on ${worker}`)
  return (
    <div className="page" data-component="WorkerLanePage">
      <BackLink />
      <WorkerLaneView worker={worker} id={id} full />
    </div>
  )
}

/** A worker's run as a page: `#/workers/{name}/runs/{id}/log`. */
export function WorkerLogPage({ worker, run }: { worker: string; run: number }) {
  useTitle(`Run ${run} on ${worker}`)
  return (
    <div className="page log-page" data-component="WorkerLogPage">
      <BackLink />
      <WorkerRunView worker={worker} id={run} full />
    </div>
  )
}
