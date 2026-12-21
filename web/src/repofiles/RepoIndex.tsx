// Every repo whose files can be read, as a table to scan: this daemon's own and, on a
// controller, those its workers hold, one row per name, each with its group, where it is
// read, its default branch and its last commit there, and its open lanes. Loaded with
// Files, so it stays small: the viewer itself loads on its own.
import { useCallback, useEffect, useMemo, useState } from 'react'
import { go, href } from '../router'
import { useSnapshot } from '../state/context'
import { groups as groupsApi } from '../api/client'
import { EmptyState, StatusGlyph } from '../ui'
import { useListKeys } from '../workers/parts'
import { useClusterWork } from '../workers/work'
import { useNow } from '../hooks'
import { since } from '../format'
import { isUnsupported, listCommits, listRepos, type CommitInfo, type RepoRef } from './api'

/** Where a repo is read: this daemon, or the workers that hold it, each online or not. */
interface Holder {
  worker: string
  online: boolean
  repoId: number
}

interface Row {
  name: string
  workspace?: string
  remote?: string
  here?: RepoRef
  workers: Holder[]
  lanes: number
}

/** A remote as a person reads it: host and path, without the scheme, user or `.git`. */
export function remoteWords(remote?: string): string {
  if (!remote) return ''
  const r = remote.trim().replace(/\.git$/, '')
  const scp = /^[^@/]+@([^:/]+):(.+)$/.exec(r)
  if (scp) return `${scp[1]}/${scp[2]}`
  try {
    const u = new URL(r)
    return `${u.host}${u.pathname}`.replace(/\/$/, '')
  } catch {
    return r
  }
}

/** The last commit on each row's default branch, read a few at a time. */
type Last = Record<string, { ref?: string; commit?: CommitInfo | null; why?: string }>

const AT_ONCE = 4

type ReadTarget = { worker?: string; id: number }

function rowKey(r: Row): string {
  return `${r.name}#${r.workspace ?? ''}`
}

function readTarget(r: Row): ReadTarget | null {
  if (r.here) return { id: r.here.id }
  const worker = r.workers.find((w) => w.online)
  return worker ? { worker: worker.worker, id: worker.repoId } : null
}

function readTargetKey(r: Row): string {
  const target = readTarget(r)
  return target ? `${target.worker ?? 'here'}#${target.id}` : 'none'
}

function useLastCommits(rows: Row[]): Last {
  const [last, setLast] = useState<Last>({})
  const keys = rows.map((r) => `${rowKey(r)}#${readTargetKey(r)}`).join('\n')
  useEffect(() => {
    let live = true
    const todo = rows.slice()
    const one = async () => {
      for (let r = todo.shift(); r && live; r = todo.shift()) {
        const key = rowKey(r)
        const on = readTarget(r)
        if (!on) {
          setLast((l) => ({ ...l, [key]: { why: 'no online worker holds it' } }))
          continue
        }
        try {
          const h = await listCommits(on.worker, on.id, '', {}, 1)
          if (live) setLast((l) => ({ ...l, [key]: { ref: h.ref, commit: h.commits[0] ?? null } }))
        } catch (e) {
          if (live) setLast((l) => ({ ...l, [key]: { why: isUnsupported(e) ? 'its version does not report commits' : e instanceof Error ? e.message : String(e) } }))
        }
      }
    }
    for (let i = 0; i < AT_ONCE; i++) void one()
    return () => {
      live = false
    }
    // The keys name every row read and the target used to read it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keys])
  return last
}

export function RepoIndex({ globalKeys = false }: { globalKeys?: boolean }) {
  const now = useNow()
  const snap = useSnapshot()
  const [here, setHere] = useState<RepoRef[] | null>(null)
  const [error, setError] = useState('')
  const [groupOf, setGroupOf] = useState<Record<string, string>>({})
  const [find, setFind] = useState('')
  useEffect(() => {
    let live = true
    listRepos().then(
      (rs) => live && setHere(rs),
      (e: unknown) => {
        if (!live) return
        setHere([])
        setError(e instanceof Error ? e.message : String(e))
      },
    )
    groupsApi.list().then(
      (g) => {
        if (!live) return
        const m: Record<string, string> = {}
        for (const gr of g.groups) {
          if (gr.unassigned) continue
          for (const r of gr.repos ?? []) m[r] = gr.name
          for (const r of gr.worker_repos ?? []) m[r.name] ??= gr.name
        }
        setGroupOf(m)
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [])
  const work = useClusterWork()
  const rows = useMemo(() => {
    const out: Row[] = []
    const all = here ?? []
    const dup = new Set(all.map((r) => r.name).filter((n, i, names) => names.indexOf(n) !== i))
    const openHere = (id: number) => snap.lanes.filter((l) => l.repo_id === id && l.state === 'open').length
    for (const r of all) {
      out.push({ name: r.name, ...(dup.has(r.name) && r.workspace ? { workspace: r.workspace } : {}), remote: r.remote, here: r, workers: [], lanes: r.open_lanes ?? openHere(r.id) })
    }
    const onWorkers = new Map<string, { holders: Holder[]; remote?: string; lanes: number }>()
    for (const w of work.workers) {
      for (const r of w.repos) {
        const cur = onWorkers.get(r.repo.name) ?? { holders: [], remote: r.repo.remote, lanes: 0 }
        cur.holders.push({ worker: w.info.name, online: w.info.online, repoId: r.repo.id })
        cur.lanes += w.lanes.filter((l) => l.lane.repo_id === r.repo.id && l.lane.state === 'open').length
        onWorkers.set(r.repo.name, cur)
      }
    }
    for (const [name, v] of [...onWorkers].sort(([a], [b]) => a.localeCompare(b))) {
      const mine = out.find((r) => r.name === name)
      if (mine) {
        mine.workers = v.holders
        continue
      }
      out.push({ name, remote: v.remote, workers: v.holders, lanes: v.lanes })
    }
    return out
  }, [here, work.workers, snap.lanes])
  const want = find.trim().toLowerCase()
  const shown = useMemo(
    () => (want ? rows.filter((r) => [r.name, r.workspace, groupOf[r.name], remoteWords(r.remote), ...r.workers.map((w) => w.worker)].some((s) => s?.toLowerCase().includes(want))) : rows),
    [rows, want, groupOf],
  )
  const last = useLastCommits(rows)
  const to = useCallback((r: Row) => href.repoFiles({ repo: r.name, ...(r.workspace ? { workspace: r.workspace } : {}) }), [])
  const enter = useCallback((i: number) => {
    const r = shown[i]
    if (r) go(to(r))
  }, [shown, to])
  const keys = useListKeys(shown.length, enter, globalKeys)
  return (
    <section className="sh-repo-index" aria-label="Repos" data-component="RepoIndex">
      <div className="sh-repo-index-bar">
        <input
          className="sh-input"
          type="search"
          value={find}
          onChange={(e) => setFind(e.target.value)}
          placeholder="Filter by name, group, remote or worker"
          aria-label="Filter repos"
        />
        <span className="faint">
          {shown.length === rows.length ? `${rows.length} ${rows.length === 1 ? 'repo' : 'repos'}` : `${shown.length} of ${rows.length} repos`}
        </span>
      </div>
      {here === null && <p className="faint">Reading the repos</p>}
      {error && <p className="faint">This daemon’s repos could not be read: {error}</p>}
      {here !== null && rows.length === 0 && <EmptyState title="No repo to read yet.">Add one with shepherd repo add, or link a worker that has one.</EmptyState>}
      {rows.length > 0 && shown.length === 0 && <EmptyState title={`No repo matches ${find.trim()}.`} />}
      {shown.length > 0 && (
        <div className="sh-repo-table" onKeyDown={keys.onKeyDown}>
          <table>
            <thead>
              <tr>
                <th scope="col">Repo</th>
                <th scope="col">Group</th>
                <th scope="col">Read from</th>
                <th scope="col">Last commit</th>
                <th scope="col" className="num">Lanes</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r, i) => {
                const key = `${r.name}#${r.workspace ?? ''}`
                const l = last[key]
                const branch = l?.ref?.replace(/^origin\//, '')
                return (
                  <tr key={key} className={`sh-repo-table-row${keys.cursor === i ? ' is-selected' : ''}`} aria-selected={keys.cursor === i || undefined}>
                    <td className="sh-repo-cell-name">
                      <a href={to(r)}>
                        <span className="sh-repo-glyph" aria-hidden="true">▾</span>
                        <span className="sh-repo-name">{r.name}</span>
                      </a>
                      <span className="sh-repo-index-sub">
                        {[r.workspace ? `workspace ${r.workspace}` : r.here?.workspace ? `workspace ${r.here.workspace}` : '', remoteWords(r.remote)].filter(Boolean).join(' · ')}
                      </span>
                    </td>
                    <td>{groupOf[r.name] ? <a href={href.group(groupOf[r.name] as string)}>{groupOf[r.name]}</a> : <span className="faint">none</span>}</td>
                    <td className="sh-repo-cell-where">
                      {r.here && <span className="sh-repo-where">this daemon</span>}
                      {r.workers.map((w) => (
                        <span key={w.worker} className="sh-repo-where" title={w.online ? `${w.worker} is online` : `${w.worker} is offline`}>
                          <StatusGlyph glyph={w.online ? '●' : '○'} tone={w.online ? 'live' : 'idle'} label={w.online ? 'online' : 'offline'} /> {w.worker}
                          {!w.online && <span className="faint">offline</span>}
                        </span>
                      ))}
                    </td>
                    <td className="sh-repo-cell-last">
                      {!l ? (
                        <span className="faint">Reading</span>
                      ) : l.why ? (
                        <span className="faint" title={l.why}>Not read: {l.why}</span>
                      ) : l.commit ? (
                        <>
                          <span className="sh-repo-index-branch" title={l.ref}>{branch}</span>
                          <span className="sh-repo-index-subject" title={l.commit.subject}>{l.commit.subject}</span>
                          <span className="sh-repo-index-by">
                            {l.commit.author} · <time dateTime={l.commit.date} title={l.commit.date}>{since(l.commit.date, now) || 'just now'} ago</time>
                          </span>
                        </>
                      ) : (
                        <span className="faint">No commit</span>
                      )}
                    </td>
                    <td className={`num${r.lanes === 0 ? ' faint' : ''}`}>{r.lanes}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
