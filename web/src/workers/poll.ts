// A value read again on a timer while anything on the page uses it: the first subscriber
// starts the reads, the last one to leave stops them. The reads of a worker go through the
// controller's link, so nothing polls when no view shows them.
import { useSyncExternalStore } from 'react'

export interface Polled<T> {
  subscribe: (fn: () => void) => () => void
  get: () => T
  /** Reads now, and resolves when the new value is in. */
  refresh: () => Promise<void>
  /** Back to the empty value: for tests, and for a signed-out session. */
  reset: () => void
}

export function polled<T>(read: () => Promise<T>, empty: T, everyMs: number): Polled<T> {
  let value = empty
  const subs = new Set<() => void>()
  let timer: ReturnType<typeof setInterval> | undefined
  let running: Promise<void> | null = null
  let generation = 0

  const emit = () => subs.forEach((fn) => fn())
  const once = (): Promise<void> => {
    if (running) return running
    const gen = generation
    running = read().then(
      (v) => {
        if (gen !== generation) return
        value = v
        emit()
      },
      () => {},
    ).finally(() => {
      running = null
    })
    return running
  }
  const tick = () => {
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    void once()
  }
  return {
    subscribe(fn) {
      subs.add(fn)
      if (subs.size === 1) {
        void once()
        timer = setInterval(tick, everyMs)
      }
      return () => {
        subs.delete(fn)
        if (subs.size === 0 && timer !== undefined) {
          clearInterval(timer)
          timer = undefined
        }
      }
    },
    get: () => value,
    refresh: once,
    reset() {
      generation++
      running = null
      value = empty
      emit()
    },
  }
}

export function usePolled<T>(p: Polled<T>): T {
  return useSyncExternalStore(p.subscribe, p.get)
}
