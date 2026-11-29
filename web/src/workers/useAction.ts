import { useCallback, useRef, useState } from 'react'
import { newKey, WorkerError } from './api'

export interface ActionState<T> {
  busy: boolean
  error: WorkerError | null
  done: T | null
}

/**
 * One action a person takes on a worker. Its idempotency key is made when they first try it
 * and kept for every retry, so a retry after a timeout gets the worker's first answer and
 * never does it twice. Once it succeeds, or the person changes what they ask (`reset`), the
 * next try is a new action with a new key.
 */
export function useWorkerAction<T>(make: () => string = newKey) {
  const key = useRef<string | null>(null)
  const last = useRef<((key: string) => Promise<T>) | null>(null)
  const [state, setState] = useState<ActionState<T>>({ busy: false, error: null, done: null })

  const go = useCallback(async (fn: (key: string) => Promise<T>): Promise<T | null> => {
    key.current ??= make()
    last.current = fn
    const k = key.current
    setState({ busy: true, error: null, done: null })
    try {
      const v = await fn(k)
      key.current = null
      setState({ busy: false, error: null, done: v })
      return v
    } catch (e) {
      const err = e instanceof WorkerError ? e : new WorkerError('', 0, 'failed', e instanceof Error ? e.message : String(e))
      setState({ busy: false, error: err, done: null })
      return null
    }
  }, [make])

  /** The same action again, with the same key. */
  const retry = useCallback(() => (last.current ? go(last.current) : Promise.resolve(null)), [go])

  /** Forget the key and the answer: what comes next is a new action. */
  const reset = useCallback(() => {
    key.current = null
    last.current = null
    setState({ busy: false, error: null, done: null })
  }, [])

  return { ...state, run: go, retry, reset, key: () => key.current }
}
