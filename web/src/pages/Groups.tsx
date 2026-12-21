import { useEffect, useState } from 'react'
import { config as configApi } from '../api/client'
import type { ConfigDoc, GroupSummary, GroupWorkerRepo } from '../api/types'
import { go, href } from '../router'
import { useKeys } from '../hooks'
import { getAt } from '../model/settings'
import { UNGROUPED } from '../model/repoGroups'
import { NEW_GROUP } from '../model/settings'
import { useGroupList } from '../state/groups'
import { BudgetMeter } from '../components/BudgetMeter'
import { EmptyState, ErrorState, LoadingRows } from '../ui'
import { WorkerRepos } from '../workers/lists'
import { WorkerChip } from '../workers/parts'
import './Groups.css'

export const groupHref = (p: Pick<GroupSummary, 'name' | 'unassigned'>) => (p.unassigned ? href.unassigned() : href.group(p.name))

/** A repo's merge rule in words: who merges its lanes' merge requests. */
export function mergeRule(doc: ConfigDoc | null, repo: string): string {
  const rule = getAt(doc?.repos?.[repo]?.effective ?? {}, ['autonomy', 'merge']) ?? getAt(doc?.defaults?.effective ?? {}, ['autonomy', 'merge'])
  return rule === 'agent' ? 'Rule: agent merges' : 'By a person'
}

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`

/** Open lanes: the daemon's own and, on a controller, those on its workers. */
export const openLanes = (p: GroupSummary) => p.lanes + (p.worker_lanes?.length ?? 0)

/** The header summary: groups, distinct repos (a repo on workers once, by origin) and open lanes. */
function summary(list: GroupSummary[]): string {
  const repos = new Set(list.flatMap((p) => p.repos)).size + new Set(list.flatMap((p) => (p.worker_repos ?? []).map((r) => r.origin))).size
  return `${plural(list.length, 'group')} · ${plural(repos, 'repo')} · ${list.reduce((n, p) => n + openLanes(p), 0)} open lanes`
}

/** The repos workers hold for a group, each with the worker that holds it. */
export function WorkerHeld({ repos }: { repos: GroupWorkerRepo[] }) {
  if (repos.length === 0) return null
  return (
    <ul className="sh-group-repos" aria-label="Repos on workers" data-component="WorkerHeld">
      {repos.map((r) => (
        <li key={`${r.worker}#${r.origin}#${r.name}`} title={r.origin}>
          <a href={href.repoFiles({ repo: r.name, worker: r.worker })} title={`Read ${r.name}’s files on ${r.worker}`}><code>{r.name}</code></a> <WorkerChip worker={r.worker} now={0} />
        </li>
      ))}
    </ul>
  )
}

/** Every group: its repos, merge rule per repo, open lanes, spend and needs-you count. */
export function GroupsPage() {
  const { data, error, loading, reload } = useGroupList()
  const [doc, setDoc] = useState<ConfigDoc | null>(null)
  const [cursor, setCursor] = useState(0)
  useEffect(() => {
    let live = true
    configApi.get().then(
      (d) => live && setDoc(d),
      () => live && setDoc(null),
    )
    return () => {
      live = false
    }
  }, [])
  const list = data?.groups ?? []
  useKeys(
    {
      j: () => setCursor((c) => Math.min(list.length - 1, c + 1)),
      k: () => setCursor((c) => Math.max(0, c - 1)),
      Enter: () => {
        const p = list[cursor]
        if (p) go(groupHref(p))
      },
    },
    [list, cursor],
  )
  return (
    <div className="page sh-groups-page">
      <header className="page-head">
        <h1>Groups</h1>
        <div className="page-actions">
          {data && list.length > 0 && <span className="sh-group-summary">{summary(list)}</span>}
          <a
            className="sh-btn sh-btn--primary ui-btn ui-btn-primary"
            href={href.settings(NEW_GROUP)}
            onClick={(e) => {
              e.preventDefault()
              go(href.settings(NEW_GROUP))
            }}
          >
            New group
          </a>
        </div>
      </header>
      {error && <ErrorState what="Groups" error={error} onRetry={reload} />}
      {loading && !data && !error && <LoadingRows />}
      {data && list.length === 0 && (
        <EmptyState title="No groups yet">
          No groups are configured and no repo is known. Add a <code>groups:</code> section in Settings or in the
          configuration file.
        </EmptyState>
      )}
      {list.length > 0 && (
        <div className="sh-groups-scroll">
        <table className="sh-groups-table" data-component="GroupsTable">
          <thead>
            <tr>
              <th>Group</th>
              <th>Repos and merge rule</th>
              <th className="num">Open lanes</th>
              <th>Spend today</th>
              <th>Needs you</th>
            </tr>
          </thead>
          <tbody>
            {list.map((p, i) => (
              <tr key={p.unassigned ? ' ' : p.name} aria-label={p.unassigned ? UNGROUPED : p.name} className={i === cursor ? 'is-cursor' : undefined}>
                <td>
                  <a
                    href={groupHref(p)}
                    className="sh-group-name"
                    tabIndex={i === cursor ? 0 : -1}
                    onClick={(e) => {
                      e.preventDefault()
                      setCursor(i)
                      go(groupHref(p))
                    }}
                    onFocus={() => setCursor(i)}
                  >
                    {p.unassigned ? UNGROUPED : p.name}
                  </a>
                </td>
                <td>
                  {p.repos.length === 0 && (p.worker_repos?.length ?? 0) === 0 && <span className="sh-faint">no repos</span>}
                  {p.repos.length > 0 && (
                    <ul className="sh-group-repos" aria-label="Repos">
                      {p.repos.map((r) => (
                        <li key={r}>
                          <a href={href.repoFiles({ repo: r })} title={`Read ${r}’s files`}><code>{r}</code></a> <span className="sh-group-rule">{mergeRule(doc, r)}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                  <WorkerHeld repos={p.worker_repos ?? []} />
                </td>
                <td className="num">{openLanes(p)}</td>
                <td className="sh-group-spend">
                  <BudgetMeter budget={p.budget} today={p.spend_today} />
                </td>
                <td>
                  {p.waiting > 0 ? <span className="sh-group-needs">{p.waiting} waiting</span> : <span className="sh-faint">Nothing</span>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        </div>
      )}
      <WorkerRepos globalKeys={list.length === 0} />
      <p className="sh-group-note">Repos grouped as the configuration groups them; a repo on a worker joins its group by its origin. Repos in no group are listed as {UNGROUPED}. A group need not match a group on the forge.</p>
    </div>
  )
}
