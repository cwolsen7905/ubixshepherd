// Every repo whose files can be read: this daemon's own and, on a controller, those its
// online workers hold, one row per name. Loaded with Files, so it stays small: the viewer
// itself loads on its own.
import { useCallback, useEffect, useMemo, useState } from 'react'
import { go, href } from '../router'
import { EmptyState, GroupHeader, ListRow } from '../ui'
import { useListKeys } from '../workers/parts'
import { useClusterWork } from '../workers/work'
import { listRepos, type RepoRef } from './api'

interface Row {
  name: string
  workspace?: string
  where: string
}

export function RepoIndex({ globalKeys = false }: { globalKeys?: boolean }) {
  const [here, setHere] = useState<RepoRef[] | null>(null)
  const [error, setError] = useState('')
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
    return () => {
      live = false
    }
  }, [])
  const work = useClusterWork()
  const rows = useMemo(() => {
    const out: Row[] = []
    const dup = new Set((here ?? []).map((r) => r.name).filter((n, i, all) => all.indexOf(n) !== i))
    for (const r of here ?? []) out.push({ name: r.name, ...(dup.has(r.name) && r.workspace ? { workspace: r.workspace } : {}), where: `on this daemon${r.workspace ? ` · workspace ${r.workspace}` : ''}` })
    const onWorkers = new Map<string, string[]>()
    for (const w of work.workers) for (const r of w.repos) onWorkers.set(r.repo.name, [...(onWorkers.get(r.repo.name) ?? []), w.info.name])
    for (const [name, ws] of [...onWorkers].sort(([a], [b]) => a.localeCompare(b))) {
      if (out.some((r) => r.name === name)) continue
      out.push({ name, where: `on ${ws.length === 1 ? 'worker' : 'workers'} ${ws.join(', ')}` })
    }
    return out
  }, [here, work.workers])
  const to = useCallback((r: Row) => href.repoFiles({ repo: r.name, ...(r.workspace ? { workspace: r.workspace } : {}) }), [])
  const enter = useCallback((i: number) => {
    const r = rows[i]
    if (r) go(to(r))
  }, [rows, to])
  const keys = useListKeys(rows.length, enter, globalKeys)
  return (
    <section className="sh-repo-index" aria-labelledby="repo-index-h" data-component="RepoIndex">
      <div role="heading" aria-level={2}>
        <GroupHeader id="repo-index-h" label="Repos" hint="Select one to read its files, with markdown rendered" />
      </div>
      {here === null && <p className="faint">Reading the repos</p>}
      {error && <p className="faint">This daemon’s repos could not be read: {error}</p>}
      {here !== null && rows.length === 0 && <EmptyState title="No repo to read yet.">Add one with shepherd repo add, or link a worker that has one.</EmptyState>}
      <ul className="sh-repo-dir-list" onKeyDown={keys.onKeyDown}>
        {rows.map((r, i) => (
          <li key={`${r.name}#${r.workspace ?? ''}`}>
            <ListRow variant="file" glyph="▾" glyphLabel="repo" title={r.name} sub={r.where} selected={keys.cursor === i} href={to(r)} />
          </li>
        ))}
      </ul>
    </section>
  )
}
