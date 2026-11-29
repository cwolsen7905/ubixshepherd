import { useCallback, useEffect, useState } from 'react'
import { since } from '../format'
import { Button, Confirm } from '../ui'
import { StatusGlyph } from '../ui/StatusGlyph'
import { cluster as api, type Worker, type WorkerCode } from './api'

type Ops = {
  list: () => Promise<Worker[]>
  add: (name: string, owner: string) => Promise<WorkerCode>
  revoke: (name: string) => Promise<unknown>
  remove: (name: string) => Promise<unknown>
  confirm: (name: string) => Promise<unknown>
}

const live: Ops = {
  list: () => api.get().then((c) => c.workers ?? []),
  add: (name, owner) => api.add(name, owner),
  revoke: api.revoke,
  remove: api.remove,
  confirm: api.confirm,
}

/** How often the list reloads, so a laptop coming online shows without a refresh. */
const REFRESH_MS = 10_000

type Pending = { worker: Worker; act: 'revoke' | 'remove' }

/**
 * The machines linked to this controller: each with whether it is connected, since when,
 * its version and daemon id, and the runs going and items waiting there. Adding one shows
 * its one-time enrolment code, once. It belongs in Settings of a controller.
 */
export function WorkerList({ ops = live, now = () => Date.now(), controller = defaultController }: { ops?: Ops; now?: () => number; controller?: string }) {
  const [rows, setRows] = useState<Worker[] | null>(null)
  const [failure, setFailure] = useState('')
  const [name, setName] = useState('')
  const [owner, setOwner] = useState('')
  const [code, setCode] = useState<WorkerCode | null>(null)
  const [pending, setPending] = useState<Pending | null>(null)

  const load = useCallback(() => {
    ops.list().then(
      (m) => {
        setRows(m)
        setFailure('')
      },
      (e: unknown) => setFailure(e instanceof Error ? e.message : String(e)),
    )
  }, [ops])
  useEffect(() => {
    load()
    const t = setInterval(load, REFRESH_MS)
    return () => clearInterval(t)
  }, [load])

  const fail = (e: unknown) => setFailure(e instanceof Error ? e.message : String(e))

  return (
    <section className="sh-card" data-component="WorkerList" aria-labelledby="worker-list-h">
      <h2 id="worker-list-h">Workers</h2>
      <p>Machines that link to this controller. Each dials out to it, so none needs to be reachable from here.</p>
      {failure && (
        <div className="sh-banner sh-banner--bad" role="alert">
          <span aria-hidden="true">✗ </span>
          {failure}
        </div>
      )}
      {rows === null && !failure && <p>Loading workers</p>}
      {rows?.length === 0 && <p>No worker yet. Add one, then run shepherd cluster join on that machine with the code.</p>}
      {rows && rows.length > 0 && (
        <ul>
          {rows.map((m) => (
            <li key={m.name}>
              <strong>{m.name}</strong> <WorkerState m={m} now={now()} />
              {m.online && (
                <span>
                  {' '}· {m.version ? `v${m.version.replace(/^v/, '')} · ` : ''}api {m.api_level} · {m.runs_going} running, {m.waiting} waiting
                </span>
              )}
              {m.tenant && <span> · tenant {m.tenant}</span>}
              <span title="A new lane in a repo goes to its owner's own worker first"> · {m.owner ? `owner ${m.owner}` : 'no owner'}</span>
              {m.daemon_id && <span title="The worker's daemon id"> · id <code>{m.daemon_id}</code></span>}{' '}
              {m.pending_id && (
                <Button size="small" onClick={() => ops.confirm(m.name).then(load, fail)}>
                  Confirm new id
                </Button>
              )}{' '}
              {m.enrolled && (
                <Button size="small" variant="danger" onClick={() => setPending({ worker: m, act: 'revoke' })}>
                  Revoke
                </Button>
              )}{' '}
              <Button size="small" variant="danger" onClick={() => setPending({ worker: m, act: 'remove' })}>
                Remove
              </Button>
              {m.online && <WorkerReport m={m} />}
              {((m.lanes?.length ?? 0) > 0 || (m.lanes_truncated ?? 0) > 0) && (
                <div className="sh-row-sub">
                  Lanes{m.online ? '' : ', as last known'}: {m.lanes?.map((l) => l.name).join(', ')}
                  {(m.lanes_truncated ?? 0) > 0 && `, and ${m.lanes_truncated} more not shown: the list was cut to fit the link`}
                </div>
              )}
              {(m.waiting_truncated ?? 0) > 0 && (
                <div className="sh-row-sub">
                  {m.waiting_truncated} more {m.waiting_truncated === 1 ? 'item' : 'items'} waiting on you on {m.name} not shown: the list was cut to fit the link. Open the worker&apos;s lanes to see them.
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
      <form
        onSubmit={(e) => {
          e.preventDefault()
          const n = name.trim()
          if (!n) return
          ops.add(n, owner.trim()).then(
            (c) => {
              setCode(c)
              setName('')
              setOwner('')
              load()
            },
            fail,
          )
        }}
      >
        <label htmlFor="worker-name">Worker name</label>{' '}
        <input id="worker-name" type="text" value={name} placeholder="work" onChange={(e) => setName(e.target.value)} />{' '}
        <label htmlFor="worker-owner">Owner</label>{' '}
        <input id="worker-owner" type="text" value={owner} placeholder="you" title="The user whose own worker it is: their new lanes go to it first. Empty is you." onChange={(e) => setOwner(e.target.value)} />{' '}
        <Button type="submit" disabled={name.trim() === ''}>
          Add worker
        </Button>
      </form>
      {code && <EnrolmentCode code={code} controller={controller} now={now()} onHide={() => setCode(null)} />}
      <Confirm
        open={pending !== null}
        title={`${pending?.act === 'remove' ? 'Remove' : 'Revoke'} ${pending?.worker.name ?? ''}?`}
        items={
          pending?.act === 'remove'
            ? ['Its link closes and the worker is forgotten.']
            : ['Its link closes and its credential stops working. Add it again for a new code.']
        }
        confirmLabel={pending?.act === 'remove' ? 'Remove' : 'Revoke'}
        tone="danger"
        onCancel={() => setPending(null)}
        onConfirm={() => {
          const p = pending
          setPending(null)
          if (p) (p.act === 'remove' ? ops.remove : ops.revoke)(p.worker.name).then(load, fail)
        }}
      />
    </section>
  )
}

/** This controller's address, as the browser reached it: what a worker joins. */
const defaultController = typeof window === 'undefined' ? '' : window.location.origin

/**
 * The one-time code, set apart, with the whole command to run on the laptop: shown once, so
 * it is copied from here or not at all.
 */
function EnrolmentCode({ code, controller, now, onHide }: { code: WorkerCode; controller: string; now: number; onHide: () => void }) {
  const [copied, setCopied] = useState('')
  const command = `shepherd cluster join ${controller || '<this controller\'s https address>'} ${code.code}`
  const until = new Date(code.expires)
  const mins = Math.max(0, Math.round((until.getTime() - now) / 60_000))
  const copy = (text: string, what: string) => {
    void navigator.clipboard?.writeText(text).then(
      () => setCopied(what),
      () => setCopied(''),
    )
  }
  return (
    <div className="sh-worker-code" role="status" data-component="EnrolmentCode">
      <p>
        Enrolment code for <strong>{code.name}</strong>, shown once. It works once, until {until.toLocaleTimeString([], { hour12: false, hour: '2-digit', minute: '2-digit' })}
        {mins > 0 ? ` (in ${mins} ${mins === 1 ? 'minute' : 'minutes'})` : ''}.
      </p>
      <code aria-label="Enrolment code">{code.code}</code>
      <p>On that laptop, with its Shepherd daemon running, run:</p>
      <pre aria-label="Join command">{command}</pre>
      <p className="sh-actions">
        <Button size="small" onClick={() => copy(command, 'command')}>
          {copied === 'command' ? 'Copied the command' : 'Copy the command'}
        </Button>
        <Button size="small" onClick={() => copy(code.code, 'code')}>
          {copied === 'code' ? 'Copied the code' : 'Copy the code'}
        </Button>
        <Button size="small" variant="ghost" onClick={onHide}>
          Hide the code
        </Button>
      </p>
    </div>
  )
}

/** What an online worker reported over its link: the agent CLIs it has, and its repos by
 * origin with its own name for each. */
function WorkerReport({ m }: { m: Worker }) {
  if (!m.capabilities?.includes('repos')) {
    return <div className="sh-row-sub">Repos and agents not reported: this worker&apos;s version predates the report.</div>
  }
  const repos = m.repos ?? []
  const more = m.repos_truncated ?? 0
  return (
    <>
      <div className="sh-row-sub">Agents: {m.agents?.length ? m.agents.join(', ') : 'none found'}</div>
      <div className="sh-row-sub">
        {repos.length === 0 && more === 0 ? (
          'Repos: none with an origin'
        ) : (
          <>
            Repos:{' '}
            {repos.map((r, i) => (
              <span key={`${r.origin} ${r.name}`} title={r.origin}>
                {i > 0 && ', '}
                {r.name} <code>{r.origin}</code>
              </span>
            ))}
            {more > 0 && `, and ${more} more left out of the report to keep it under the link's size limit`}
          </>
        )}
      </div>
    </>
  )
}

function WorkerState({ m: raw, now }: { m: Worker; now: number }) {
  // The daemon sends the zero time for a worker that never linked, and for a code that is spent or ended.
  const zero = (t?: string) => (t?.startsWith('0001-') ? undefined : t)
  const m = { ...raw, since: zero(raw.since), code_expires: zero(raw.code_expires) }
  if (m.pending_id) return <span><StatusGlyph glyph="✗" tone="bad" /> refused: its daemon id changed</span>
  if (m.online) return <span><StatusGlyph glyph="●" tone="live" /> online{m.since ? ` since ${since(m.since, now)} ago` : ''}</span>
  if (!m.enrolled) return <span><StatusGlyph glyph="○" /> {m.code_expires ? 'waiting to enrol' : 'not enrolled'}</span>
  return <span><StatusGlyph glyph="○" /> offline{m.since ? `, last seen ${since(m.since, now)} ago` : ', never linked'}</span>
}
