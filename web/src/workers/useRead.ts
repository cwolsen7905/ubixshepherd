import { useCallback, useEffect, useState } from 'react'
import { readWorker, type Answered, type WorkerError } from './api'

export interface Read<T> {
  data: Answered<T> | null
  error: WorkerError | null
  reload: () => void
}

/**
 * One read of a worker's own API, `path` with its query, again every `everyMs` while the
 * view is mounted. The last answer stays on show while the next loads, and after a failure.
 */
export function useWorkerRead<T>(worker: string, path: string, everyMs: number): Read<T> {
  const [state, setState] = useState<{ key: string; data: Answered<T> | null; error: WorkerError | null }>({ key: '', data: null, error: null })
  const [tick, setTick] = useState(0)
  const key = `${worker} ${path}`
  useEffect(() => {
    let live = true
    readWorker<T>(worker, path).then(
      (data) => live && setState({ key, data, error: null }),
      (error: WorkerError) => live && setState((s) => ({ key, data: s.key === key ? s.data : null, error })),
    )
    return () => {
      live = false
    }
  }, [worker, path, key, tick])
  useEffect(() => {
    if (everyMs <= 0) return
    const t = window.setInterval(() => {
      if (document.visibilityState !== 'hidden') setTick((n) => n + 1)
    }, everyMs)
    return () => window.clearInterval(t)
  }, [everyMs])
  const reload = useCallback(() => setTick((n) => n + 1), [])
  if (state.key !== key) return { data: null, error: null, reload }
  return { data: state.data, error: state.error, reload }
}
