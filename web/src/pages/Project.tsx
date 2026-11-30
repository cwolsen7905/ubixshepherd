import { BudgetMeter } from '../components/BudgetMeter'
import { mrBadge, MrBadge } from '../components/MrBadge'
import { GateBadge } from '../components/GateBadge'
import { splitQuestion } from '../components/DecisionCard'
import { inline } from '../conversation/Markdown'
import { Work } from '../components/Work'
import { age as ageOf, duration, runCost, since, usd } from '../format'
import { useKeys, useNow } from '../hooks'
import { UNASSIGNED } from '../model/projects'
import { go, href, withOpen } from '../router'
import { isOpenNow, openHref, useHashOpen } from '../components/BacklogOpen'
import { useProject } from '../state/projects'
import type { BriefView, LaneView, ProjectBrief, ProjectWorkerLane, ProjectWorkerRepo } from '../api/types'
import { WorkerChip } from '../workers/parts'
import { WorkerHeld } from './Projects'
import { Count, EmptyState, ErrorState, GroupHeader, ListRow, LoadingRows } from '../ui'
import './Projects.css'

const NS_PER_MS = 1_000_000

function Brief({ view }: { view: BriefView }) {
  const approved = view.approved
  const pending = view.pending
  return (
    <section aria-labelledby="project-brief">
      <GroupHeader variant="section" label={<span id="project-brief">Brief</span>} hint="Read-only here. Only the approved text is given to agents; a draft waits until the person approves it through the front desk." />
      {approved ? (
        <BriefText
          brief={approved}
          heading={`Approved${view.age_text ? `: ${view.age_text.replace(/^approved /, '')}` : ''}`}
          stale={view.stale ? `Older than ${ageOf(view.max_age / NS_PER_MS)}: the focus may have moved.` : ''}
        />
      ) : (
        <EmptyState title="No brief has been approved">Agents in this project are given none.</EmptyState>
      )}
      {pending && <BriefText brief={pending} heading={`Draft by ${pending.drafted_by}, not approved`} draft />}
    </section>
  )
}

function BriefText({ brief, heading, stale, draft }: { brief: ProjectBrief; heading: string; stale?: string; draft?: boolean }) {
  return (
    <div className={`sh-brief${draft ? ' is-draft' : ''}`}>
      <h3>
        {heading}
        {brief.approved_by && <span className="faint"> · by {brief.approved_by}</span>}
      </h3>
      {stale && <p className="tone-warn">{stale}</p>}
      <pre className="sh-brief-text">{brief.text}</pre>
    </div>
  )
}

const TITLE_MAX = 100

/** The short title of a decision: its heading line, or the first line when it has none. */
function questionTitle(q: string): string {
  const { head, body } = splitQuestion(q)
  const line = head || body.split('\n')[0] || q
  if (line.length <= TITLE_MAX) return line
  // No heading: the first sentence if it is short enough, else a cut at a word.
  const sentence = /^.{1,100}?[.?!](?=\s)/.exec(line)?.[0]
  if (sentence) return sentence
  return dropOpenMarkers(line.slice(0, TITLE_MAX).replace(/\s+\S*$/, '')) + '…'
}

/** A cut can leave a markdown marker unclosed: drop the last of any marker that now appears an odd number of times. */
function dropOpenMarkers(text: string): string {
  let out = text
  for (const m of ['**', '`', '*', '_']) {
    const n = out.split(m).length - 1
    if (n % 2 === 1) {
      const at = out.lastIndexOf(m)
      out = out.slice(0, at) + out.slice(at + m.length)
    }
  }
  return out
}

/** A lane row: the lane over its repo and gate, the merge request at the right. A link to
 * the inspector address, so middle-click and open-in-new-tab keep working. */
function LaneRow({ lane, now }: { lane: LaneView; now: number }) {
  const open = { kind: 'lane' as const, id: lane.id }
  const badge = mrBadge(lane)
  return (
    <ListRow
      variant="lane"
      glyph="●"
      tone="live"
      glyphLabel="open"
      title={lane.name}
      sub={
        <>
          {lane.repo}
          {lane.gate && <> · <GateBadge gate={lane.gate} now={now} /></>}
        </>
      }
      right={badge ? <MrBadge lane={lane} link={false} /> : undefined}
      rightTone={badge?.tone === 'ok' ? 'ok' : badge?.tone === 'bad' ? 'bad' : 'muted'}
      age={since(lane.created, now)}
      selected={isOpenNow(open)}
      href={openHref(open)}
    />
  )
}

/** A controller's workers' share of the project: the repos they hold and their open lanes, each with its worker. */
function OnWorkers({ repos, lanes, now }: { repos: ProjectWorkerRepo[]; lanes: ProjectWorkerLane[]; now: number }) {
  if (repos.length === 0 && lanes.length === 0) return null
  return (
    <section aria-labelledby="project-workers" data-component="ProjectOnWorkers">
      <GroupHeader
        variant="section"
        label={<span id="project-workers">On workers</span>}
        hint={<Count count={lanes.length} label="open lanes on workers" />}
      />
      <WorkerHeld repos={repos} />
      {lanes.map((l) => {
        const open = { kind: 'lane' as const, id: l.id, worker: l.worker }
        return (
          <ListRow
            key={`${l.worker}#${l.id}`}
            variant="lane"
            glyph="●"
            tone="live"
            glyphLabel="open"
            title={l.name}
            titleAttr={`${l.repo || l.origin}:${l.name} on ${l.worker}`}
            sub={l.repo || l.origin}
            badge={<WorkerChip worker={l.worker} now={now} />}
            selected={isOpenNow(open)}
            onSelect={() => go(withOpen(window.location.hash, open))}
          />
        )
      })}
    </section>
  )
}

/** One project (or the Unassigned group, name null): brief, budget, repos and lanes. */
export function ProjectPage({ name }: { name: string | null }) {
  const { data, error, loading, reload } = useProject(name)
  const now = useNow()
  useHashOpen()
  const title = name ?? UNASSIGNED
  useKeys(
    {
      // Each press moves to the next waiting row after the focused one, wrapping round.
      ']': () => {
        const rows = [...document.querySelectorAll<HTMLElement>('[data-waiting] [data-component="ListRow"]')]
        if (rows.length === 0) return
        const at = rows.findIndex((el) => el === document.activeElement || el.contains(document.activeElement))
        rows[(at + 1) % rows.length]?.focus()
      },
    },
    [data],
  )
  if (!data) {
    return (
      <div className="page sh-project-page">
        <header className="page-head">
          <h1>{title}</h1>
        </header>
        {error ? (
          <ErrorState what={name === null ? 'The unassigned repos' : `Project ${name}`} error={error} onRetry={reload} back={{ href: href.projects(), label: 'All projects' }} />
        ) : (
          loading && <LoadingRows />
        )}
      </div>
    )
  }
  const waiting = data.pending_decisions.length + data.pending_requests.length
  return (
    <div className="page sh-project-page">
      <header className="page-head">
        <h1>{title}</h1>
        <span className="page-head-repos">{data.repos.length === 0 ? 'no repos' : data.repos.join(', ')}</span>
        <div className="page-actions">
          <span className="project-spend">
            <BudgetMeter budget={data.budget} today={data.spend_today} /> · <a href={href.usage()}>Usage detail</a>
          </span>
          <a href={href.projects()}>All projects</a>
          {name !== null && (
            <a
              className="sh-btn sh-btn--sm ui-btn ui-btn-sm"
              href={href.settings(`project:${name}`)}
              onClick={(e) => {
                e.preventDefault()
                go(href.settings(`project:${name}`))
              }}
            >
              Edit
            </a>
          )}
        </div>
      </header>
      {error && <p className="tone-bad">Could not refresh: {error}. Showing what was last loaded.</p>}

      <section aria-labelledby="project-wait" data-waiting={waiting > 0 ? true : undefined}>
        <GroupHeader
          variant="section"
          warn={waiting > 0}
          label={<span id="project-wait">Waiting on you</span>}
          hint={<Count count={waiting} tone="attention" label="waiting on you" />}
        />
        {waiting === 0 && <EmptyState title="Nothing waits on you here." />}
        {data.pending_decisions.map((d) => {
          const open = { kind: 'decision' as const, id: d.id }
          return (
            <ListRow
              key={`d${d.id}`}
              glyph="?"
              tone="warn"
              glyphLabel="decision"
              title={inline(questionTitle(d.question))}
              titleAttr={d.question}
              sub={`${d.lane} · ${d.agent}`}
              age={since(d.created, now)}
              selected={isOpenNow(open)}
              href={openHref(open)}
            />
          )
        })}
        {data.pending_requests.map((q) => (
          <ListRow
            key={`q${q.id}`}
            glyph="!"
            tone="warn"
            glyphLabel="request"
            title={q.state === 'needs_routing' ? 'needs routing' : q.state}
            sub={`${q.from_lane} · ${q.message}`}
            age={since(q.created, now)}
            href={href.decisions()}
          />
        ))}
      </section>

      <section aria-labelledby="project-lanes">
        <GroupHeader
          variant="section"
          label={<span id="project-lanes">Open lanes</span>}
          hint={<Count count={data.open_lanes.length} label="open lanes" />}
        />
        {data.open_lanes.length === 0 && <EmptyState title="No lane is open." />}
        {data.open_lanes.map((l) => (
          <LaneRow key={l.id} lane={l} now={now} />
        ))}
      </section>

      <OnWorkers repos={data.worker_repos ?? []} lanes={data.worker_lanes ?? []} now={now} />

      <section aria-labelledby="project-runs">
        <GroupHeader
          variant="section"
          label={<span id="project-runs">Recent runs</span>}
          hint={<Count count={data.runs.length} label="recent runs" />}
        />
        {data.runs.length === 0 && <EmptyState title="No run yet." />}
        {data.runs.map((r) => {
          const open = { kind: 'run' as const, id: r.id }
          const failed = r.state === 'failed' || r.state === 'stopped' || r.state === 'interrupted'
          const model = r.model ? r.model.replace(/^.*\//, '') : ''
          return (
            <ListRow
              key={r.id}
              glyph={r.state === 'running' ? '●' : r.state === 'succeeded' ? '✓' : failed ? '✗' : '○'}
              tone={r.state === 'running' ? 'live' : r.state === 'succeeded' ? 'ok' : failed ? 'bad' : 'idle'}
              glyphLabel={r.state}
              title={r.lane}
              sub={
                <>
                  {r.agent}
                  {model && <> <span title={r.model}>{model}</span></>} · {r.state} · {duration(r.started, r.ended, now)} · {runCost(r) || usd(0)}
                </>
              }
              age={since(r.started, now)}
              selected={isOpenNow(open)}
              href={openHref(open)}
            />
          )
        })}
      </section>

      <Work name={name} />

      {data.brief && <Brief view={data.brief} />}
    </div>
  )
}
