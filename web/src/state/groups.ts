import { useEffect, useState } from 'react'
import { groups } from '../api/client'
import type { GroupDetail, GroupList, GroupWork } from '../api/types'
import { useSnapshot } from './context'
import type { Loaded } from './history'

/** How often a group view reloads when the feed is quiet: spend moves without an event. */
const REFRESH_MS = 30_000

/**
 * Loads a group view, again whenever the feed moves (a lane, run or decision changed)
 * and every half minute. The last answer stays on show while the next loads, and after a
 * failure.
 */
function useGroupLoad<T>(key: string, load: () => Promise<T>): Loaded<T> {
  const snap = useSnapshot()
  const feedLast = snap.feed.at(-1)?.id ?? 0
  const [tick, setTick] = useState(0)
  const [state, setState] = useState<Loaded<T> & { key: string }>({ data: null, error: null, loading: true, key })

  useEffect(() => {
    const id = window.setInterval(() => setTick((n) => n + 1), REFRESH_MS)
    return () => window.clearInterval(id)
  }, [])

  useEffect(() => {
    let current = true
    load().then(
      (data) => current && setState({ data, error: null, loading: false, key }),
      (e: unknown) => current && setState((s) => ({ ...s, error: e instanceof Error ? e.message : String(e), loading: false, key })),
    )
    return () => {
      current = false
    }
    // load closes over what key names.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, feedLast, tick])

  const reload = () => setTick((n) => n + 1)
  if (state.key !== key) return { data: null, error: null, loading: true, reload }
  return { ...state, reload }
}

export const useGroupList = (): Loaded<GroupList> => useGroupLoad('list', groups.list)

/** One group's detail; name null is the Ungrouped group. */
export const useGroup = (name: string | null): Loaded<GroupDetail> =>
  useGroupLoad(name === null ? 'unassigned' : `group:${name}`, () => (name === null ? groups.unassigned() : groups.one(name)))

/** One group's work matrices and drift; name null is the Ungrouped group. */
export const useGroupWork = (name: string | null): Loaded<GroupWork> =>
  useGroupLoad(name === null ? 'work:unassigned' : `work:${name}`, () => groups.work(name))
