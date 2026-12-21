import type { TurnLabels } from '../api/types'
import { href } from '../router'

/** From this many groups on, the row names a count instead of each. */
export const MANY_GROUPS = 3

/** A repo's name, or the last part of its origin (gitlab.example.com/acme/game is game). */
export function repoShort(name: string): string {
  const s = name.replace(/\.git$/, '')
  const i = s.lastIndexOf('/')
  return i >= 0 && s.includes('.') ? s.slice(i + 1) : s
}

/** The labels of a reply's turn from its events: the last reply of each turn, by seq, gets its turn's labels. */
export function labelsByReply(events: readonly { seq: number; kind: string; turn?: number; labels?: TurnLabels }[]): Map<number, TurnLabels> {
  const byTurn = new Map<number, TurnLabels>()
  const last = new Map<number, number>()
  for (const e of events) {
    if (e.turn === undefined) continue
    if (e.kind === 'turn_end' && e.labels) byTurn.set(e.turn, e.labels)
    if (e.kind === 'assistant') last.set(e.turn, e.seq)
  }
  const out = new Map<number, TurnLabels>()
  for (const [turn, seq] of last) {
    const l = byTurn.get(turn)
    if (l) out.set(seq, l)
  }
  return out
}

/**
 * The chips under a desk reply naming what its turn touched: groups (three or more as a count),
 * repos, lanes and the worker, each a link to its page. Shepherd derived them from the tools
 * the desk called. Nothing when the turn touched no repo.
 */
export function TurnLabelChips({ labels }: { labels?: TurnLabels }) {
  if (!labels) return null
  const groups = labels.groups ?? []
  const repos = labels.repos ?? []
  const lanes = labels.lanes ?? []
  const workers = labels.workers ?? []
  if (groups.length + repos.length + lanes.length + workers.length === 0) return null
  return (
    <span className="sh-turn-labels" data-component="TurnLabels" aria-label="What this reply is about">
      {groups.length >= MANY_GROUPS ? (
        <a className="sh-chip sh-label" href={href.groups()} title={groups.join(', ')}>
          {groups.length} groups
        </a>
      ) : (
        groups.map((g) => (
          <a key={`g${g}`} className="sh-chip sh-label" href={href.group(g)} title={`Group ${g}`}>
            {g}
          </a>
        ))
      )}
      {repos.map((r) => (
        <a key={`r${r.worker ?? ''}${r.name}`} className="sh-chip sh-label sh-label--mono" href={href.repoFiles({ repo: r.name, worker: r.worker })} title={`Repo ${r.name}, its files`}>
          {repoShort(r.name)}
        </a>
      ))}
      {lanes.map((l) => {
        const to = l.id ? (l.worker ? href.workerLane(l.worker, l.id) : href.lane(l.id)) : undefined
        const title = `Lane ${l.name}${l.repo ? ` in ${repoShort(l.repo)}` : ''}`
        return to ? (
          <a key={`l${l.worker ?? ''}${l.id}${l.name}`} className="sh-chip sh-label sh-label--mono" href={to} title={title}>
            {l.name}
          </a>
        ) : (
          <span key={`l${l.name}${l.repo ?? ''}`} className="sh-chip sh-label sh-label--mono" title={title}>
            {l.name}
          </span>
        )
      })}
      {workers.map((w) => (
        <a key={`w${w}`} className="sh-chip sh-label" href={href.worker(w)} title={`Worker ${w}`}>
          on {w}
        </a>
      ))}
    </span>
  )
}
