// Answering a worker's decision and closing a worker's request: each goes to the item's
// own worker, as the person, with a key kept for retries.
import { useState } from 'react'
import type { DecisionView, RequestView } from '../api/types'
import { useKeys } from '../hooks'
import { Button, IdChip } from '../ui'
import { actOnWorker } from './api'
import { WorkerAnswer } from './parts'
import { useWorkerAction } from './useAction'
import { workerWaiting } from './waiting'

/** A worker's open decision: its question, its options (1 to 9 pick one), and the person's answer. */
export function WorkerDecisionAnswer({ worker, decision, keys = false }: { worker: string; decision: DecisionView; keys?: boolean }) {
  const [text, setText] = useState('')
  const act = useWorkerAction<unknown>()
  const options = (decision.options ?? []).filter((o) => o.trim())
  const answer = text.trim()
  const send = () => {
    if (!answer || act.busy) return
    void act.run((key) => actOnWorker(worker, `decisions/${decision.id}/answer`, { answer }, key)).then((ok) => {
      if (ok !== null) void workerWaiting.refresh()
    })
  }
  const pick = (o: string) => {
    if (o !== text) act.reset()
    setText(o)
  }
  useKeys(
    keys && !act.done
      ? Object.fromEntries(options.slice(0, 9).map((o, i) => [String(i + 1), () => pick(o)]))
      : {},
    [keys, options.join('\n'), act.done, text],
  )
  return (
    <div className="sh-worker-form" data-component="WorkerDecisionAnswer">
      <p>
        <IdChip kind="decision" id={decision.id} /> {decision.agent ? `from ${decision.agent} ` : ''}in {decision.repo}:{decision.lane}
      </p>
      <p>{decision.question}</p>
      {decision.why && <p className="sh-worker-note">Why it asks: {decision.why}</p>}
      {options.length > 0 && (
        <div className="sh-options" role="group" aria-label="Options">
          {options.map((o, i) => (
            <button
              key={o}
              type="button"
              className={`sh-option${o.trim() === decision.recommendation?.trim() ? ' is-recommended' : ''}`}
              aria-pressed={text === o}
              onClick={() => pick(o)}
            >
              {i < 9 ? `${i + 1}. ` : ''}
              {o}
              {o.trim() === decision.recommendation?.trim() ? ' (recommended)' : ''}
            </button>
          ))}
        </div>
      )}
      {act.done === null && (
        <>
          <label htmlFor={`wd-${worker}-${decision.id}`}>Your answer</label>
          <textarea
            id={`wd-${worker}-${decision.id}`}
            className="sh-input"
            rows={3}
            value={text}
            onChange={(e) => {
              if (act.error) act.reset()
              setText(e.target.value)
            }}
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                e.preventDefault()
                send()
              }
            }}
          />
          <div className="sh-actions">
            <Button variant="attention" disabled={!answer || act.busy} onClick={send}>
              Answer
            </Button>
          </div>
        </>
      )}
      <WorkerAnswer
        error={act.error}
        busy={act.busy}
        done={act.done !== null ? `Answered on ${worker}. The agent goes on with your answer.` : null}
        onRetry={() => void act.retry()}
      />
    </div>
  )
}

/** A worker's open request, and closing it as stale with an optional reason. */
export function WorkerRequestClose({ worker, request }: { worker: string; request: RequestView }) {
  const [why, setWhy] = useState('')
  const act = useWorkerAction<unknown>()
  const close = () =>
    void act.run((key) => actOnWorker(worker, `requests/${request.id}/close`, why.trim() ? { why: why.trim() } : {}, key)).then((ok) => {
      if (ok !== null) void workerWaiting.refresh()
    })
  return (
    <div className="sh-worker-form" data-component="WorkerRequestClose">
      <p>
        <IdChip kind="request" id={request.id} /> {request.kind} from {request.from_lane}
        {request.lane ? ` to ${request.lane}` : ''} · {request.state.replace(/_/g, ' ')}
      </p>
      <p>{request.message}</p>
      {request.state === 'needs_routing' && (
        <p className="sh-worker-note">No rule could route it. Routing it to a lane is not offered through the controller: close it here, or route it on {worker} itself.</p>
      )}
      {act.done === null && (
        <>
          <label htmlFor={`wr-${worker}-${request.id}`}>Why it is closed (optional)</label>
          <input
            id={`wr-${worker}-${request.id}`}
            className="sh-input"
            type="text"
            value={why}
            onChange={(e) => {
              if (act.error) act.reset()
              setWhy(e.target.value)
            }}
          />
          <div className="sh-actions">
            <Button disabled={act.busy} onClick={close}>
              Close request
            </Button>
          </div>
        </>
      )}
      <WorkerAnswer error={act.error} busy={act.busy} done={act.done !== null ? `Closed on ${worker}.` : null} onRetry={() => void act.retry()} />
    </div>
  )
}
