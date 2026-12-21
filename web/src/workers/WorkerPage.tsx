// One worker (`#/workers/<name>`, and its summary in the side panel): its link and the
// controller's record of it, what runs there now, its open lanes by group, its recent runs,
// what waits on the person there (answered in place), the repos it holds, its agent CLIs and
// their sign-ins, and revoke and remove. Everything is read through the controller.
import { useCallback, useEffect, useMemo, useState } from 'react'
import { asList, groups as groupsApi } from '../api/client'
import type { AgentSignIn, GroupSummary, RunView } from '../api/types'
import { BackLink } from '../components/BackLink'
import { clockTime, since, usd } from '../format'
import { useNow } from '../hooks'
import { signInWords } from '../pages/Settings'
import { go, href, useRoute, withOpen, type Open } from '../router'
import { useAttention, useDaemonVersion } from '../state/context'
import { Button, Confirm, GroupHeader, ListRow, StatusGlyph } from '../ui'
import { cluster, type LinkEvent, type Worker } from '../cluster/api'
import { WorkerDecisionAnswer, WorkerRequestClose } from './answer'
import { runMark } from './lists'
import { useListKeys } from './parts'
import { useWorkerRead } from './useRead'
import { useWorkerWaiting } from './waiting'
import { useClusterWork, workerOf, type WorkerLane } from './work'
import { linkMark, useClusterView, workerFacts } from './WorkersPage'
import { realTime, summarise } from './summary'

/** Recent runs shown on the page. */
const RECENT_RUNS = 20
/** Link events shown in the side panel; the page shows all the controller keeps. */
const PANEL_EVENTS = 3

const bareModel = (m?: string) => (m ? m.slice(m.lastIndexOf('/') + 1) : '')
const money = (n?: number) => usd(n ?? 0) || '$0.00'

const openIt = (o: Open) => go(withOpen(window.location.hash, o))
const isOpen = (route: { open?: Open }, o: Open) => route.open?.kind === o.kind && route.open.id === o.id && route.open.worker === o.worker

/** One link event: linked (with the version) or dropped (with why), when, in 24-hour time. */
function LinkLine({ e, now }: { e: LinkEvent; now: number }) {
  const up = e.kind === 'linked'
  return (
    <li data-kind={e.kind}>
      <StatusGlyph glyph={up ? '●' : '○'} tone={up ? 'live' : 'idle'} label={up ? 'Linked' : 'Dropped'} />{' '}
      <time dateTime={e.at} title={e.at}>{clockTime(e.at, now)}</time> {up ? `linked${e.version ? `, v${e.version.replace(/^v/, '')}` : ''}` : `dropped${e.why ? `: ${e.why}` : ''}`}
    </li>
  )
}

/** The link's record: state, version against the controller's, and the links and drops kept. */
function LinkFacts({ info, controllerVersion, now, events }: { info: Worker; controllerVersion?: string; now: number; events?: number }) {
  const s = summarise(info, undefined, [], controllerVersion, now)
  const mark = linkMark(s, now)
  const history = info.history ?? []
  const shown = events === undefined ? history : history.slice(0, events)
  return (
    <>
      <dl className="sh-dl sh-worker-facts" data-component="WorkerFacts">
        <dt>Link</dt>
        <dd>
          <StatusGlyph glyph={mark.glyph} tone={mark.tone} label={mark.label} /> {mark.words}
          {info.pending_id ? ' · refused: its daemon id changed, confirm it under Settings, Workers' : ''}
        </dd>
        <dt>Version</dt>
        <dd>
          {info.version ? `v${info.version.replace(/^v/, '')}` : 'not known yet'}
          {s.behind && controllerVersion ? ` · update available: the controller runs v${controllerVersion.replace(/^v/, '')}` : ''}
        </dd>
        <dt>Owner</dt>
        <dd>{info.owner ?? 'nobody'}</dd>
        {info.tenant && (
          <>
            <dt>Tenant</dt>
            <dd>{info.tenant}</dd>
          </>
        )}
        {info.daemon_id && (
          <>
            <dt>Daemon id</dt>
            <dd>
              <code>{info.daemon_id}</code>
            </dd>
          </>
        )}
      </dl>
      <ul className="sh-worker-history" aria-label="Links and drops" data-component="LinkHistory">
        {shown.map((e) => (
          <LinkLine key={`${e.at} ${e.kind}`} e={e} now={now} />
        ))}
      </ul>
      {history.length === 0 && <p className="sh-worker-note">No link or drop since the controller started: it keeps them in memory only.</p>}
      {history.length > 0 && events === undefined && <p className="sh-worker-note">Kept in the controller’s memory since it started, the newest {history.length}.</p>}
    </>
  )
}

/** The worker's summary in the side panel: `open=worker:1@<name>`. Its page has the rest. */
export function WorkerSummaryPane({ name }: { name: string }) {
  const { view, error } = useClusterView()
  const work = useClusterWork()
  const waiting = useAttention()
  const controllerVersion = useDaemonVersion()
  const now = useNow()
  const info = view?.workers?.find((w) => w.name === name)
  if (!view) return <p className="sh-worker-note">{error ? `Workers not read: ${error}` : 'Reading the workers'}</p>
  if (!info) return <p className="sh-worker-note">No worker {name} on this controller.</p>
  const s = summarise(info, workerOf(work, name), waiting?.items ?? [], controllerVersion, now)
  return (
    <div data-component="WorkerSummary" data-worker={name}>
      <p>
        <strong>{name}</strong> · {workerFacts(s).slice(1).join(' · ')}
      </p>
      <LinkFacts info={info} controllerVersion={controllerVersion} now={now} events={PANEL_EVENTS} />
      <p>
        <a href={href.worker(name)}>Its runs, lanes, repos and agents →</a>
      </p>
    </div>
  )
}

/** A worker's agent CLIs: each found on its PATH, and whether Shepherd keeps a sign-in for it there. */
function Agents({ name, info }: { name: string; info: Worker }) {
  const now = useNow()
  const read = useWorkerRead<{ agents?: AgentSignIn[] | null }>(name, 'agents/signin', 60_000)
  const signins = asList<AgentSignIn>(read.data?.body?.agents)
  const found = new Set(info.agents ?? [])
  const names = [...new Set([...found, ...signins.map((a) => a.agent)])].sort()
  const by = new Map<string, AgentSignIn>(signins.map((a) => [a.agent, a]))
  const reported = info.capabilities?.includes('repos') ?? false
  return (
    <section className="sh-worker-section" aria-labelledby="worker-agents-h" data-component="WorkerAgents">
      <GroupHeader id="worker-agents-h" label="Agents" />
      {!info.online && <p className="sh-worker-note">Offline: the agents it reported go with its link.</p>}
      {info.online && !reported && <p className="sh-worker-note">Not reported: this worker’s version predates the report.</p>}
      {read.error && !read.data && (
        <p className="sh-worker-note">
          Sign-ins not read: {read.error.status === 403 ? 'this worker’s version does not serve them; update it to see them' : read.error.message}
        </p>
      )}
      {names.length > 0 && (
        <ul className="sh-worker-agents">
          {names.map((a) => {
            const si = by.get(a)
            const signed = Boolean(si?.user || si?.tenant)
            return (
              <li key={a} data-agent={a}>
                <b>{a}</b>{' '}
                <span className="sh-row-sub">
                  {info.online && reported ? (found.has(a) ? 'found on its PATH' : 'not found on its PATH') : 'on its PATH: not known'}
                  {si && (
                    <>
                      {' · '}
                      <StatusGlyph glyph={signed ? '✓' : '○'} tone={signed ? 'ok' : 'idle'} label={signed ? 'Signed in' : 'Not signed in'} /> {signInWords(si, now)}
                    </>
                  )}
                </span>
              </li>
            )
          })}
        </ul>
      )}
      {info.online && reported && names.length === 0 && !read.error && <p className="sh-worker-note">No agent CLI found on it.</p>}
    </section>
  )
}

/** A run as a row: outcome, lane, agent and model, and what it cost. */
function RunRow({ worker, run, now, live }: { worker: string; run: RunView; now: number; live?: boolean }) {
  const mark = runMark(run.state)
  const age = live ? `for ${since(run.started, now) || 'a moment'}` : ''
  return (
    <li data-run-id={run.id}>
      <ListRow
        glyph={mark.glyph}
        tone={mark.tone}
        glyphLabel={mark.label}
        title={`Run ${run.id} · ${run.lane}`}
        titleAttr={run.prompt}
        sub={[run.repo, run.agent, bareModel(run.model), live ? `running ${age}` : mark.label, money(run.cost_usd)].filter(Boolean).join(' · ')}
        age={live ? undefined : since(run.ended ?? run.started, now)}
        href={href.workerLog(worker, run.id)}
      />
    </li>
  )
}

/** The worker's open lanes under the group each one's origin is in, then those in no group. */
function Lanes({ name, lanes, groupOf }: { name: string; lanes: WorkerLane[]; groupOf: Map<number, string> }) {
  const route = useRoute()
  const now = useNow()
  const groups = useMemo(() => {
    const m = new Map<string, WorkerLane[]>()
    for (const l of lanes) {
      const g = groupOf.get(l.lane.id) ?? ''
      m.set(g, [...(m.get(g) ?? []), l])
    }
    return [...m].sort(([a], [b]) => (a === '' ? 1 : b === '' ? -1 : a.localeCompare(b)))
  }, [lanes, groupOf])
  const flat = useMemo(() => groups.flatMap(([, ls]) => ls), [groups])
  const enter = useCallback((i: number) => {
    const l = flat[i]
    if (l) openIt({ kind: 'lane', id: l.lane.id, worker: name })
  }, [flat, name])
  const keys = useListKeys(flat.length, enter, true)
  let i = -1
  return (
    <section className="sh-worker-section" aria-labelledby="worker-lanes-h" data-component="WorkerOpenLanes">
      <GroupHeader id="worker-lanes-h" label="Open lanes" hint={`${lanes.length}`} />
      {lanes.length === 0 && <p className="sh-worker-note">No open lane on {name}.</p>}
      <div onKeyDown={keys.onKeyDown}>
        {groups.map(([g, ls]) => (
          <div key={g || ' '} data-group={g}>
            <GroupHeader variant="repo-group" label={g || 'In no group'} meta={`${ls.length} open`} />
            <ul className="sh-worker-list">
              {ls.map((l) => {
                i++
                const at = i
                const o: Open = { kind: 'lane', id: l.lane.id, worker: name }
                return (
                  <li key={l.lane.id} data-lane-id={l.lane.id}>
                    <ListRow
                      variant="lane"
                      glyph="○"
                      glyphLabel="open"
                      title={l.lane.name}
                      sub={[l.lane.repo, l.lane.branch].filter(Boolean).join(' · ')}
                      age={since(l.lane.last_activity ?? l.lane.created, now)}
                      selected={isOpen(route, o) || (keys.cursor === at && !route.open)}
                      onSelect={() => {
                        keys.setCursor(at)
                        openIt(o)
                      }}
                    />
                  </li>
                )
              })}
            </ul>
          </div>
        ))}
      </div>
    </section>
  )
}

/** Revoke (its credential stops working) and remove (it is forgotten), each after a confirm. */
function Manage({ info, onDone }: { info: Worker; onDone: (act: 'revoke' | 'remove') => void }) {
  const [asking, setAsking] = useState<'revoke' | 'remove' | null>(null)
  const [failure, setFailure] = useState('')
  return (
    <section className="sh-worker-section" aria-labelledby="worker-manage-h" data-component="WorkerManage">
      <GroupHeader id="worker-manage-h" label="Enrolment" />
      {failure && (
        <p className="sh-worker-answer is-bad" role="alert">
          <StatusGlyph glyph="✗" tone="bad" label="Failed" /> {failure}
        </p>
      )}
      <p className="sh-actions">
        {info.enrolled && (
          <Button variant="danger" onClick={() => setAsking('revoke')}>
            Revoke…
          </Button>
        )}
        <Button variant="danger" onClick={() => setAsking('remove')}>
          Remove…
        </Button>
      </p>
      <Confirm
        open={asking !== null}
        title={`${asking === 'remove' ? 'Remove' : 'Revoke'} ${info.name}?`}
        items={asking === 'remove' ? ['Its link closes and the worker is forgotten, with its link history.'] : ['Its link closes and its credential stops working. Add it again for a new code.']}
        confirmLabel={asking === 'remove' ? 'Remove' : 'Revoke'}
        tone="danger"
        onCancel={() => setAsking(null)}
        onConfirm={() => {
          const act = asking
          setAsking(null)
          if (!act) return
          ;(act === 'remove' ? cluster.remove : cluster.revoke)(info.name).then(
            () => onDone(act),
            (e: unknown) => setFailure(e instanceof Error ? e.message : String(e)),
          )
        }}
      />
    </section>
  )
}

/** The controller's groups, read again every half minute; empty until read or when the read fails. */
function useGroups(): GroupSummary[] {
  const [list, setList] = useState<GroupSummary[]>([])
  useEffect(() => {
    let live = true
    const read = () => groupsApi.list().then((g) => live && setList(g.groups), () => {})
    void read()
    const t = window.setInterval(() => void read(), 30_000)
    return () => {
      live = false
      window.clearInterval(t)
    }
  }, [])
  return list
}

/** A worker's own page. */
export function WorkerPage({ name }: { name: string }) {
  const { view, error, reload } = useClusterView()
  const work = useClusterWork()
  const waiting = useWorkerWaiting()
  const attention = useAttention()
  const controllerVersion = useDaemonVersion()
  const groups = useGroups()
  const now = useNow()
  const info = view?.workers?.find((w) => w.name === name)
  const w = workerOf(work, name)
  // Each of its lanes and repos under the group its origin is in, as the controller's groups say.
  const { laneGroup, repoGroup } = useMemo(() => {
    const laneGroup = new Map<number, string>()
    const repoGroup = new Map<string, string>()
    for (const g of groups) {
      if (g.unassigned) continue
      for (const l of g.worker_lanes ?? []) if (l.worker === name) laneGroup.set(l.id, g.name)
      for (const r of g.worker_repos ?? []) if (r.worker === name) repoGroup.set(r.origin, g.name)
    }
    return { laneGroup, repoGroup }
  }, [groups, name])

  const runs = useMemo(() => [...(w?.runs ?? [])].map((r) => r.run).sort((a, b) => b.id - a.id), [w])
  const running = runs.filter((r) => r.state === 'running')
  const recent = runs.filter((r) => r.state !== 'running').slice(0, RECENT_RUNS)
  const decisions = waiting.decisions.filter((d) => d.worker === name)
  const requests = waiting.requests.filter((r) => r.worker === name)

  if (!view) {
    return (
      <div className="page sh-worker-page" data-component="WorkerPage">
        <BackLink fallback={href.workers()} />
        <p className="sh-worker-note">{error ? `Workers not read: ${error}` : `Reading ${name}`}</p>
      </div>
    )
  }
  if (!info) {
    return (
      <div className="page sh-worker-page" data-component="WorkerPage">
        <BackLink fallback={href.workers()} />
        <p className="sh-worker-note">
          No worker {name} on this controller. <a href={href.workers()}>See the workers</a>.
        </p>
      </div>
    )
  }
  const s = summarise(info, w, attention?.items ?? [], controllerVersion, now)
  const seen = realTime(info.since)
  return (
    <div className="page sh-worker-page" data-component="WorkerPage" data-worker={name}>
      <BackLink fallback={href.workers()} />
      <header className="page-head">
        <h1>{name}</h1>
        <p className="page-sub sh-worker-note">{workerFacts(s).join(' · ')}</p>
      </header>
      {w?.problem && <p className="sh-worker-note">Its work was not read: {w.problem}</p>}
      {(info.lanes_truncated ?? 0) > 0 && <p className="sh-worker-note">{info.lanes_truncated} more open {info.lanes_truncated === 1 ? 'lane' : 'lanes'} on {name} not listed by the controller: its last report was cut to fit the link.</p>}
      {(info.waiting_truncated ?? 0) > 0 && <p className="sh-worker-note">{info.waiting_truncated} more {info.waiting_truncated === 1 ? 'item' : 'items'} waiting on you on {name} not in the Inbox: its last report was cut to fit the link. They show below once read.</p>}

      <section className="sh-worker-section" aria-labelledby="worker-link-h">
        <GroupHeader id="worker-link-h" label="Link" hint={seen ? (info.online ? `since ${clockTime(seen, now)}` : `last seen ${clockTime(seen, now)}`) : undefined} />
        <LinkFacts info={info} controllerVersion={controllerVersion} now={now} />
      </section>

      {(decisions.length > 0 || requests.length > 0) && (
        <section className="sh-worker-section" aria-labelledby="worker-waiting-h" data-component="WorkerWaiting">
          <GroupHeader id="worker-waiting-h" label="Waiting on you" warn hint={`${decisions.length + requests.length}`} />
          {decisions.map((d) => (
            <WorkerDecisionAnswer key={`d${d.decision.id}`} worker={name} decision={d.decision} />
          ))}
          {requests.map((r) => (
            <WorkerRequestClose key={`r${r.request.id}`} worker={name} request={r.request} />
          ))}
        </section>
      )}

      <section className="sh-worker-section" aria-labelledby="worker-running-h" data-component="WorkerRunning">
        <GroupHeader id="worker-running-h" label="Running now" hint={`${running.length}`} />
        {running.length === 0 && <p className="sh-worker-note">Nothing running on {name}{info.online ? '' : ' that the controller last read'}.</p>}
        <ul className="sh-worker-list">
          {running.map((r) => (
            <RunRow key={r.id} worker={name} run={r} now={now} live />
          ))}
        </ul>
      </section>

      <Lanes name={name} lanes={w?.lanes ?? []} groupOf={laneGroup} />

      <section className="sh-worker-section" aria-labelledby="worker-runs-h" data-component="WorkerRecentRuns">
        <GroupHeader id="worker-runs-h" label="Recent runs" hint={recent.length ? `newest ${recent.length}` : undefined} />
        {recent.length === 0 && <p className="sh-worker-note">No finished run read from {name}.</p>}
        <ul className="sh-worker-list">
          {recent.map((r) => (
            <RunRow key={r.id} worker={name} run={r} now={now} />
          ))}
        </ul>
      </section>

      <section className="sh-worker-section" aria-labelledby="worker-repos-h" data-component="WorkerHeldRepos">
        <GroupHeader id="worker-repos-h" label="Repos" hint={info.repos?.length ? `${info.repos.length}` : undefined} />
        {!info.online && <p className="sh-worker-note">Offline: the repos it reported go with its link.</p>}
        {info.online && (info.repos?.length ?? 0) === 0 && <p className="sh-worker-note">No repo with an origin reported.</p>}
        <ul className="sh-worker-agents">
          {(info.repos ?? []).map((r) => (
            <li key={`${r.origin} ${r.name}`}>
              <b>{r.name}</b>{' '}
              {info.online && (
                <>
                  <a href={href.repoFiles({ repo: r.name, worker: name })}>Read its files</a>{' '}
                </>
              )}
              <span className="sh-row-sub">
                <code>{r.origin}</code> · {repoGroup.has(r.origin) ? `in ${repoGroup.get(r.origin)}` : 'in no group'}
              </span>
            </li>
          ))}
        </ul>
        {(info.repos_truncated ?? 0) > 0 && <p className="sh-worker-note">And {info.repos_truncated} more left out of its report to fit the link.</p>}
      </section>

      <Agents name={name} info={info} />

      <Manage
        info={info}
        onDone={(act) => {
          if (act === 'remove') go(href.workers())
          else reload()
        }}
      />
    </div>
  )
}
